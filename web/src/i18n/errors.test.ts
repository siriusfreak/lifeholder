import { Code, createClient } from '@connectrpc/connect'
import { afterEach, describe, expect, it } from 'vitest'
import { ApiError } from '../api/client.ts'
import { AppError } from '../gen/lifeholder/common/v1/errors_pb.ts'
import { EchoService } from '../test/echoService.ts'
import { createTestTransport, rpcError } from '../test/transport.ts'
import { describeError, registerErrorMessages } from './errors.ts'
import { defineMessages } from './messages.ts'

const problem = (status: number, code?: string, detail?: string) =>
  new ApiError({
    type: 'about:blank',
    title: 'T',
    status,
    ...(code ? { code } : {}),
    ...(detail ? { detail } : {}),
  })

describe('describeError', () => {
  it('translates known codes and never shows the English detail for them', () => {
    const err = problem(403, 'not_owner', 'only the owner may change this document')
    expect(describeError(err, 'ru')).toBe('изменять может только владелец')
    expect(describeError(err, 'en')).toBe('only the owner may change this')
  })

  it('prefers a module translation of its own code', () => {
    const extra = defineMessages({
      ru: { 'error.not_owner': 'чужая посылка' },
      en: { 'error.not_owner': 'not yours' },
    })
    expect(describeError(problem(403, 'not_owner'), 'ru', extra)).toBe('чужая посылка')
  })

  it('falls back to the detail for unknown codes and hides server internals', () => {
    expect(describeError(problem(400, 'brand_new', 'field x is odd'), 'ru')).toBe('field x is odd')
    expect(describeError(problem(500, undefined, 'pq: relation missing'), 'ru')).toBe(
      'ошибка сервера, попробуйте позже',
    )
    expect(describeError(new TypeError('Failed to fetch'), 'en')).toBe('cannot reach the server')
    expect(describeError('weird', 'en')).toBe('unknown error (?)')
  })

  it('translates a renamed reason and its two-member name alike', () => {
    for (const [now, before] of [
      ['shared_by_other_member', 'shared_by_spouse'],
      ['other_members_entries', 'spouse_entries'],
    ]) {
      for (const locale of ['ru', 'en'] as const) {
        const text = describeError(problem(409, now), locale)
        expect(text).toBe(describeError(problem(409, before), locale))
        expect(text).not.toBe(describeError(problem(409, 'brand_new', 'x'), locale))
      }
    }
    expect(describeError(problem(409, 'settle_needs_two_adults'), 'en')).toBe(
      'settling up is only for a household of exactly two adults',
    )
  })
})

// The error as the browser sees it: thrown by a fake handler, sent through the in-memory server
// and caught by the client (details are encoded and decoded on the way).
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

// A pack's error as the server sends it: APP_ERROR_EXTENSION with the unit's own reason.
const toeslagen = defineMessages({
  ru: { 'error.nltoeslagen.no_partner': 'для заявки нужен доход партнёра за {year}' },
  en: { 'error.nltoeslagen.no_partner': "the claim needs the partner's income for {year}" },
})

describe('describeError for a unit reason (APP_ERROR_EXTENSION)', () => {
  const cleanups: (() => void)[] = []
  afterEach(() => {
    for (const c of cleanups.splice(0)) c()
  })
  const noPartner = () =>
    caught(
      rpcError(AppError.EXTENSION, 'nltoeslagen.no_partner', {
        code: Code.FailedPrecondition,
        params: { year: '2026' },
      }),
    )

  it('shows the registered text of the unit on every page, with the params', async () => {
    const err = await noPartner()
    expect(describeError(err, 'en')).toBe('unknown error (FailedPrecondition)')
    cleanups.push(registerErrorMessages('nltoeslagen', toeslagen))
    expect(describeError(err, 'ru')).toBe('для заявки нужен доход партнёра за 2026')
    expect(describeError(err, 'en')).toBe("the claim needs the partner's income for 2026")
    // The page's own dictionary still wins, and gets the params too.
    const extra = defineMessages({
      ru: { 'error.nltoeslagen.no_partner': 'нет партнёра ({year})' },
      en: { 'error.nltoeslagen.no_partner': 'no partner ({year})' },
    })
    expect(describeError(err, 'en', extra)).toBe('no partner (2026)')
    // A problem+json answer with the same code reads the same (no params there).
    expect(
      describeError(
        new ApiError({
          type: 'about:blank',
          title: 'T',
          status: 409,
          code: 'nltoeslagen.no_partner',
        }),
        'en',
      ),
    ).toBe("the claim needs the partner's income for {year}")
  })

  it('reads an untranslated unit reason as the generic text of its code', async () => {
    cleanups.push(registerErrorMessages('nltoeslagen', toeslagen))
    const other = await caught(
      rpcError(AppError.EXTENSION, 'nltoeslagen.portal_busy', { code: Code.Unavailable }),
    )
    expect(describeError(other, 'en')).toBe('unknown error (Unavailable)')
    const broken = await caught(
      rpcError(AppError.EXTENSION, 'nlbelasting.x', { code: Code.Internal }),
    )
    expect(describeError(broken, 'ru')).toBe('ошибка сервера, попробуйте позже')
    // A unit's text never answers for a reason of another unit or a catalogue reason.
    expect(describeError(problem(400, 'no_partner', 'raw'), 'en')).toBe('raw')
  })

  it("takes back a registration, and refuses keys that are not the unit's reasons", async () => {
    const off = registerErrorMessages('nltoeslagen', toeslagen)
    expect(() => registerErrorMessages('nltoeslagen', toeslagen)).toThrow(/twice/)
    off()
    expect(describeError(await noPartner(), 'en')).toBe('unknown error (FailedPrecondition)')
    for (const [unit, key] of [
      ['nltoeslagen', 'error.nlbelasting.no_partner'],
      ['nltoeslagen', 'error.no_partner'],
      ['nltoeslagen', 'nltoeslagen.no_partner'],
      ['nltoeslagen', 'error.nltoeslagen.NoPartner'],
      ['nl_toeslagen', 'error.nl_toeslagen.x'],
    ] as const) {
      const messages = defineMessages({ ru: { [key]: 'x' }, en: { [key]: 'x' } })
      expect(() => registerErrorMessages(unit, messages), `${unit} ${key}`).toThrow()
    }
  })
})
