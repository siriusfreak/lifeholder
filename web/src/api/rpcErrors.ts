import { Code, ConnectError } from '@connectrpc/connect'
import { type ErrorDetail, ErrorDetailSchema } from '../gen/lifeholder/common/v1/errors_pb.ts'
import { ApiError } from './client.ts'

// Errors of the RPC API by catalogue reason (ARCH-V2 §2.6). The server answers an RPC with a
// Connect code plus a lifeholder.common.v1.ErrorDetail whose reason is the same frozen string the
// REST API puts in problem+json `code` ("not_owner", "stale_plan", ...), so the web app translates
// both through error.<reason> (i18n/errors.ts). The English message of a Connect error is for
// logs and agents; it is never shown to a person.

// The ErrorDetail the server attached, if any. Answers from before the Connect handler (401 auth,
// 403/415 CSRF, a proxy) carry none: connect-web maps their HTTP status to a code.
export function errorDetail(err: unknown): ErrorDetail | undefined {
  if (!(err instanceof ConnectError)) return undefined
  return err.findDetails(ErrorDetailSchema)[0]
}

// The catalogue reason a code stands for when no detail says more: what rpcerr and the middleware
// answer with those codes. Codes without an entry have no single reason.
const codeReasons: Partial<Record<Code, string>> = {
  [Code.Unauthenticated]: 'unauthenticated',
  [Code.PermissionDenied]: 'forbidden',
  [Code.NotFound]: 'not_found',
  [Code.InvalidArgument]: 'invalid',
  [Code.AlreadyExists]: 'conflict',
  [Code.Aborted]: 'conflict',
  [Code.ResourceExhausted]: 'rate_limited',
  [Code.Unimplemented]: 'not_implemented',
  [Code.Internal]: 'internal',
  [Code.Unknown]: 'internal',
  [Code.DataLoss]: 'internal',
}

// errorReason is the catalogue reason of a REST or RPC error: the ErrorDetail's reason, else the
// reason its code stands for; for REST the problem's code. Undefined for anything else (network
// failures, bugs) and for codes with no single reason.
export function errorReason(err: unknown): string | undefined {
  if (err instanceof ConnectError) return errorDetail(err)?.reason || codeReasons[err.code]
  if (err instanceof ApiError) return err.problem.code ?? undefined
  return undefined
}

// isErrorReason narrows a caught error to one catalogue entry: `if (isErrorReason(e, 'stale_plan'))`.
export function isErrorReason(err: unknown, reason: string): boolean {
  return errorReason(err) === reason
}

// The server did not answer (network down, the request timed out or was cut): connect-web reports
// a failed fetch as Unavailable or Unknown with the TypeError as cause, a deadline as
// DeadlineExceeded.
export function isUnreachable(err: unknown): boolean {
  if (!(err instanceof ConnectError) || errorDetail(err)) return false
  if (err.cause instanceof TypeError) return true
  return err.code === Code.Unavailable || err.code === Code.DeadlineExceeded
}

const serverFaults = new Set([Code.Internal, Code.Unknown, Code.DataLoss, Code.Unimplemented])

// isServerFault: the server failed, the caller did nothing wrong (5xx for REST).
export function isServerFault(err: unknown): boolean {
  if (err instanceof ConnectError) return serverFaults.has(err.code) && !isUnreachable(err)
  if (err instanceof ApiError) return err.status >= 500
  return false
}

// isFinalError: asking again cannot help, so queries do not retry. That is every error the caller
// caused (4xx for REST; for RPC every code that is neither a server fault nor unreachable) unless
// the catalogue marks the reason retryable (already_running, busy, rate limits).
export function isFinalError(err: unknown): boolean {
  if (err instanceof ApiError) return err.status < 500
  if (!(err instanceof ConnectError)) return false
  if (errorDetail(err)?.retryable) return false
  return !isServerFault(err) && !isUnreachable(err)
}
