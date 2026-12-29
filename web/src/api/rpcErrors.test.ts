import { Code, ConnectError, createClient } from '@connectrpc/connect'
import { describe, expect, it, vi } from 'vitest'
import { AppError } from '../gen/lifeholder/common/v1/errors_pb.ts'
import { describeError } from '../i18n/errors.ts'
import { defineMessages } from '../i18n/messages.ts'
import { EchoService } from '../test/echoService.ts'
import { createTestTransport, rpcError } from '../test/transport.ts'
import { ApiError } from './client.ts'
import {
  errorDetail,
  errorReason,
  isErrorReason,
  isFinalError,
  isServerFault,
  isUnreachable,
} from './rpcErrors.ts'
import { applyViolations, fieldViolations } from './violations.ts'

// The error as the browser sees it: thrown by a fake handler, sent through the in-memory server
// (details are encoded and decoded on the way) and caught by the client.
async function caught(err: unknown): Promise<unknown> {
  const transport = createTestTransport((router) =>
    router.service(EchoService, {
      getEcho: () => {
        throw err
      },
    }),
  )
  return createClient(EchoService, transport)
    .getEcho({})
    .catch((e: unknown) => e)
}

describe('errorReason', () => {
  it('reads the catalogue reason of the ErrorDetail', async () => {
    const err = await caught(
      rpcError(AppError.NOT_OWNER, 'not_owner', { code: Code.PermissionDenied }),
    )
    expect(err).toBeInstanceOf(ConnectError)
    expect(errorDetail(err)?.code).toBe(AppError.NOT_OWNER)
    expect(errorReason(err)).toBe('not_owner')
    expect(isErrorReason(err, 'not_owner')).toBe(true)
    expect(isErrorReason(err, 'forbidden')).toBe(false)
  })

  it('falls back to the reason of the code without a detail', async () => {
    const err = await caught(new ConnectError('nope', Code.Unauthenticated))
    expect(errorDetail(err)).toBeUndefined()
    expect(errorReason(err)).toBe('unauthenticated')
    expect(errorReason(await caught(new ConnectError('?', Code.FailedPrecondition)))).toBe(
      undefined,
    )
  })

  it('reads problem codes of the REST API the same way', () => {
    const err = new ApiError({ type: 'about:blank', title: 'T', status: 409, code: 'stale' })
    expect(errorReason(err)).toBe('stale')
    expect(errorReason(new TypeError('x'))).toBeUndefined()
  })
})

describe('retry classes', () => {
  it('keeps caller errors final and retries server faults and the unreachable', async () => {
    const notFound = await caught(
      rpcError(AppError.NOT_FOUND, 'not_found', { code: Code.NotFound }),
    )
    expect(isFinalError(notFound)).toBe(true)
    expect(isServerFault(notFound)).toBe(false)

    const busy = await caught(
      rpcError(AppError.ALREADY_RUNNING, 'already_running', {
        code: Code.FailedPrecondition,
        retryable: true,
      }),
    )
    expect(isFinalError(busy)).toBe(false)

    const internal = await caught(new Error('pq: relation missing'))
    expect(isServerFault(internal)).toBe(true)
    expect(isFinalError(internal)).toBe(false)

    const down = new ConnectError('fetch failed', Code.Unavailable)
    expect(isUnreachable(down)).toBe(true)
    expect(isServerFault(down)).toBe(false)
    expect(isFinalError(down)).toBe(false)

    expect(isFinalError(new ApiError({ type: 'about:blank', title: 'T', status: 404 }))).toBe(true)
    expect(isFinalError(new ApiError({ type: 'about:blank', title: 'T', status: 502 }))).toBe(false)
    expect(isFinalError(new TypeError('Failed to fetch'))).toBe(false)
  })
})

describe('describeError for RPC errors', () => {
  it('translates the reason and never shows the server message', async () => {
    const err = await caught(
      rpcError(AppError.NOT_OWNER, 'not_owner', { code: Code.PermissionDenied }),
    )
    expect(describeError(err, 'ru')).toBe('изменять может только владелец')
    expect(describeError(err, 'en')).toBe('only the owner may change this')
    const extra = defineMessages({
      ru: { 'error.not_owner': 'чужая посылка' },
      en: { 'error.not_owner': 'not yours' },
    })
    expect(describeError(err, 'ru', extra)).toBe('чужая посылка')
  })

  it('uses the code when the reason has no text, and hides internals', async () => {
    const odd = await caught(
      rpcError(AppError.UNSPECIFIED, 'brand_new', { code: Code.FailedPrecondition }),
    )
    expect(describeError(odd, 'en')).toBe('unknown error (FailedPrecondition)')
    const internal = await caught(new Error('pq: relation missing'))
    expect(describeError(internal, 'ru')).toBe('ошибка сервера, попробуйте позже')
    expect(describeError(new ConnectError('x', Code.Unavailable), 'en')).toBe(
      'cannot reach the server',
    )
    const plain = await caught(new ConnectError('only the owner', Code.PermissionDenied))
    expect(describeError(plain, 'en')).toBe('access denied')
  })
})

describe('violations', () => {
  it('lists field errors in form and proto names', async () => {
    const err = await caught(
      rpcError(AppError.INVALID_ARGUMENT, 'invalid_argument', {
        violations: { title: 'string.max_len', 'line_items.0.unit_price': 'lifeholder.money' },
      }),
    )
    expect(fieldViolations(err)).toEqual([
      expect.objectContaining({ field: 'title', protoField: 'title', ruleId: 'string.max_len' }),
      expect.objectContaining({
        field: 'lineItems.0.unitPrice',
        protoField: 'line_items.0.unit_price',
        ruleId: 'lifeholder.money',
      }),
    ])
    expect(fieldViolations(new Error('x'))).toEqual([])
  })

  it('puts them on the form fields with the rule as type', async () => {
    const err = await caught(
      rpcError(AppError.INVALID_ARGUMENT, 'invalid_argument', {
        violations: { title: 'string.max_len', due_on: 'lifeholder.iso_date' },
      }),
    )
    const setError = vi.fn()
    const applied = applyViolations(err, setError, (v) =>
      v.ruleId === 'string.max_len' ? 'too long' : undefined,
    )
    expect(applied).toBe(true)
    expect(setError).toHaveBeenCalledWith('title', { type: 'string.max_len', message: 'too long' })
    expect(setError).toHaveBeenCalledWith('dueOn', { type: 'lifeholder.iso_date' })
    expect(applyViolations(new Error('x'), setError)).toBe(false)
  })
})
