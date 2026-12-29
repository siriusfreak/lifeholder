import { Code, ConnectError } from '@connectrpc/connect'
import { useCallback } from 'react'
import { ApiError } from '../api/client.ts'
import { errorDetail, errorReason, isServerFault, isUnreachable } from '../api/rpcErrors.ts'
import { useLocale } from './I18nProvider.tsx'
import {
  defineMessages,
  interpolate,
  LOCALES,
  type Locale,
  type Messages,
  translate,
  type Vars,
} from './messages.ts'

// Problem codes the backend sends (problem.code, RFC 9457 extension) and their text in the UI
// language (§9.8). The server's English `detail` is shown only for codes nobody translated yet,
// so a Russian user never reads "only the owner may change this document" mid-sentence.
export const errorMessages = defineMessages({
  en: {
    'error.unauthenticated': 'your session expired, please sign in again',
    'error.forbidden': 'access denied',
    'error.not_a_member': 'this account is not a household member',
    'error.not_found': 'not found (it may have been deleted or is not shared)',
    'error.not_owner': 'only the owner may change this',
    'error.too_large': 'the file is too large',
    'error.unsupported_type':
      'this file type is not supported (PDF, JPEG, PNG, GIF, WebP, text, CSV, XML)',
    'error.empty_file': 'the file is empty',
    'error.bad_request': 'invalid request',
    'error.invalid': 'please check your input',
    'error.csrf': 'request blocked by forgery protection, reload the page',
    'error.unsupported_media_type': 'unsupported request format',
    'error.method_not_allowed': 'action not available',
    'error.conflict': 'something changed meanwhile, reload the page',
    'error.internal': 'server error, please try again later',
    'error.bad_tracking_number': 'this does not look like a tracking number',
    'error.unknown_carrier': 'the carrier could not be detected, please choose it',
    'error.shared_by_other_member': 'another household member already shares this account',
    'error.shared_by_spouse': 'another household member already shares this account',
    'error.other_members_entries': 'other household members have entries in this wallet',
    'error.spouse_entries': 'other household members have entries in this wallet',
    'error.settle_needs_two_adults': 'settling up is only for a household of exactly two adults',
    'error.network': 'cannot reach the server',
    'error.unknown': 'unknown error ({status})',
  },
  // Every locale in the main bundle: the shell shows these before any page loads.
  eager: import.meta.glob('./errors.[a-z][a-z].ts', { eager: true, import: 'default' }),
})

type ErrorKey = keyof (typeof errorMessages)['ru']

// A pack's or plugin's own error (ADR 0002 §4): the server answers with APP_ERROR_EXTENSION and
// the reason "<unit>.<code>" (a core reason has no dot). The unit's web module registers the texts
// of its reasons, keys error.<unit>.<code>, so every page shows them, not only those that pass
// the unit's dictionary as extra.
const UNIT_ID = /^[a-z][a-z0-9]*$/
const EXTENSION_REASON = /^([a-z][a-z0-9]*)\.[a-z][a-z0-9_]{0,62}$/
const unitMessages = new Map<string, Messages>()

// registerErrorMessages adds the texts of a unit's reasons (every key error.<unit>.<code>, in
// both locales). It throws on another unit's or a malformed key and on a second registration of
// the unit, as the module registry does on duplicates; the returned function takes them back.
export function registerErrorMessages(unit: string, messages: Messages): () => void {
  if (!UNIT_ID.test(unit)) throw new Error(`error messages: "${unit}" is not a unit id`)
  if (unitMessages.has(unit)) throw new Error(`error messages of unit "${unit}" registered twice`)
  for (const locale of LOCALES) {
    for (const key of Object.keys(messages[locale])) {
      const reason = key.startsWith('error.') ? key.slice('error.'.length) : ''
      if (EXTENSION_REASON.exec(reason)?.[1] !== unit)
        throw new Error(`error messages of unit "${unit}": "${key}" is not error.${unit}.<code>`)
    }
  }
  unitMessages.set(unit, messages)
  return () => {
    if (unitMessages.get(unit) === messages) unitMessages.delete(unit)
  }
}

// reasonText is the text of a catalogue or unit reason in locale, with the error's params: the
// caller's own (extra) first, then the shared catalogue's, then the registered texts of the unit
// whose reason it is. Undefined when nobody translated it.
function reasonText(
  reason: string,
  locale: Locale,
  extra?: Messages,
  params?: Vars,
): string | undefined {
  const key = `error.${reason}`
  const own = extra?.[locale][key]
  if (own !== undefined) return interpolate(own, params)
  if (key in errorMessages[locale]) {
    return translate(errorMessages, locale, key as ErrorKey, params)
  }
  const unit = EXTENSION_REASON.exec(reason)?.[1]
  const text = unit === undefined ? undefined : unitMessages.get(unit)?.[locale][key]
  return text === undefined ? undefined : interpolate(text, params)
}

// describeError turns anything a query or mutation threw into a sentence in locale. extra lets a
// module translate its own codes (keys `error.<code>`) before the shared ones.
export function describeError(err: unknown, locale: Locale, extra?: Messages): string {
  if (err instanceof ApiError) {
    const code = err.problem.code
    if (code) {
      const text = reasonText(code, locale, extra)
      if (text !== undefined) return text
    }
    if (err.status >= 500) return translate(errorMessages, locale, 'error.internal')
    // An untranslated code: the server's own words beat saying nothing.
    return err.problem.detail ?? err.problem.title
  }
  if (err instanceof ConnectError) return describeConnectError(err, locale, extra)
  if (err instanceof TypeError) return translate(errorMessages, locale, 'error.network')
  return translate(errorMessages, locale, 'error.unknown', { status: '?' })
}

// An RPC error by its catalogue or unit reason (rpcErrors.ts), with the detail's params in the
// message. Unlike problem+json, the server's English message is never the fallback: an
// untranslated reason reads as the generic text of its code.
function describeConnectError(err: ConnectError, locale: Locale, extra?: Messages): string {
  if (isUnreachable(err)) return translate(errorMessages, locale, 'error.network')
  const reason = errorReason(err)
  if (reason) {
    const text = reasonText(reason, locale, extra, errorDetail(err)?.params ?? {})
    if (text !== undefined) return text
  }
  if (isServerFault(err)) return translate(errorMessages, locale, 'error.internal')
  return translate(errorMessages, locale, 'error.unknown', { status: Code[err.code] ?? '?' })
}

// useDescribeError binds describeError to the current UI language.
export function useDescribeError(extra?: Messages): (err: unknown) => string {
  const { locale } = useLocale()
  return useCallback((err: unknown) => describeError(err, locale, extra), [locale, extra])
}
