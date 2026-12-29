import { protoCamelCase } from '@bufbuild/protobuf/reflect'
import {
  type FieldPath,
  ViolationsSchema,
} from '@bufbuild/protovalidate/gen/buf/validate/validate_pb.js'
import { ConnectError } from '@connectrpc/connect'

// Field errors of an RPC (ARCH-V2 §2.6): the validate interceptor and the use cases' own checks
// (apperr.Field) both answer InvalidArgument with a buf.validate.Violations detail. This file
// imports the protovalidate descriptors, so only forms import it (they load lazily).

export interface FieldViolation {
  // Form field path in protobuf-es names, as react-hook-form spells it: "title", "items.0.amount",
  // "labels.home". Empty for a rule on the whole message.
  field: string
  // The same path in proto names (the server's and the REST API's): "items.0.amount".
  protoField: string
  // The rule that failed ("string.max_len", "lifeholder.iso_date", "required"); forms translate it.
  ruleId: string
  // The server's English text, for logs only.
  message: string
}

function joinPath(path: FieldPath | undefined, name: (s: string) => string): string {
  if (!path) return ''
  const parts: string[] = []
  for (const el of path.elements) {
    parts.push(name(el.fieldName))
    if (el.subscript.case !== undefined) parts.push(String(el.subscript.value))
  }
  return parts.join('.')
}

// fieldViolations lists the violations an error carries; empty for any other error.
export function fieldViolations(err: unknown): FieldViolation[] {
  if (!(err instanceof ConnectError)) return []
  return err.findDetails(ViolationsSchema).flatMap((d) =>
    d.violations.map((v) => ({
      field: joinPath(v.field, protoCamelCase),
      protoField: joinPath(v.field, (s) => s),
      ruleId: v.ruleId,
      message: v.message,
    })),
  )
}

export type SetFieldError = (field: string, error: { type: string; message?: string }) => void

// applyViolations puts every field violation of err on its form field (react-hook-form's setError
// fits), with the rule id as the error type; the form renders the message for that rule. A
// translate function gives the message; without one it is left out, never the server's English.
// Returns whether any field error was set, so the caller shows a general error otherwise.
export function applyViolations(
  err: unknown,
  setError: SetFieldError,
  translate?: (v: FieldViolation) => string | undefined,
): boolean {
  let applied = false
  for (const v of fieldViolations(err)) {
    if (!v.field) continue
    const message = translate?.(v)
    setError(v.field, message === undefined ? { type: v.ruleId } : { type: v.ruleId, message })
    applied = true
  }
  return applied
}
