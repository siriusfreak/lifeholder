import { useMemo } from 'react'
import { useDescribeError } from '../../i18n/errors.ts'
import { type TFunction, useLocale } from '../../i18n/I18nProvider.tsx'
import type { MessageKey, Messages } from '../../i18n/messages.ts'
import { consentTone, daysUntil, type TaxTag } from './financeApi.ts'
import type { messages } from './i18n.ts'

export type Key = MessageKey<typeof messages>
export type T = TFunction<Key>

// Problem codes of the finance API translated by the module (error.<code>).
function moduleErrors(t: T): Messages {
  const keys = [
    'unknown_format',
    'need_account',
    'shared_by_spouse',
    'bank_not_configured',
    'not_linked',
    'consent_expired',
    'rate_limited',
    'bank_error',
    'bank_not_whitelisted',
    'wrong_credentials',
    'bank_unknown',
    'already_linked',
    'rejected_by_other',
    'locked',
  ] as const
  const dict: Record<string, string> = {}
  for (const k of keys) dict[`error.${k}`] = t(`error.${k}`)
  return { ru: dict, en: dict, de: dict }
}

// describeError with the module's own codes on top of the shared ones.
export function useErrorText(t: T): (err: unknown) => string {
  const extra = useMemo(() => moduleErrors(t), [t])
  return useDescribeError(extra)
}

// One category of the tree as the pickers need it (the REST Category and the RPC one both fit).
export interface CategoryEntry {
  key: string
  parent?: string | null | undefined
  name_de: string
  tax_tag?: TaxTag | undefined
}

export interface Categories {
  list: readonly CategoryEntry[]
  // "Wohnen · Reparatur" in the UI language; "" for no key.
  name(key: string | null | undefined): string
  // German name, shown as a tooltip (the bank and tax documents speak German).
  german(key: string | null | undefined): string
  // The tax tag a booking of the category gets unless one is set by hand.
  defaultTag?(key: string | null | undefined): TaxTag | undefined
  // Expense, income or transfer (finance.v1 CategoryKind); undefined when unknown.
  kind?(key: string): number | undefined
}

// The category tree in the UI language (CategoryService.ListCategories, cached for the session).
export { useCats as useCategories } from './queries.ts'

// Category picker grouped by top-level category.
export function CategorySelect({
  cats,
  value,
  onChange,
  placeholder,
  testId,
  disabled,
  id,
}: {
  cats: Categories
  value: string
  onChange: (key: string) => void
  placeholder: string
  testId?: string
  disabled?: boolean
  // id for an external <label htmlFor>; without one the placeholder names the select.
  id?: string
}) {
  const parents = cats.list.filter((c) => !c.parent)
  return (
    <select
      className="fld"
      id={id}
      aria-label={id ? undefined : placeholder}
      value={value}
      data-testid={testId}
      disabled={disabled}
      onChange={(e) => onChange(e.target.value)}
    >
      <option value="">{placeholder}</option>
      {parents.map((p) => (
        <optgroup key={p.key} label={cats.name(p.key)}>
          <option value={p.key}>{cats.name(p.key)}</option>
          {cats.list
            .filter((c) => c.parent === p.key)
            .map((c) => (
              <option key={c.key} value={c.key}>
                {cats.name(c.key)}
              </option>
            ))}
        </optgroup>
      ))}
    </select>
  )
}

// The keyboard target of a list row by transaction id. The id comes from the URL (?tx=), so it is
// escaped: a quote must not break the selector (querySelector would throw).
export function rowSelector(id: string): string {
  const esc =
    typeof CSS !== 'undefined' && typeof CSS.escape === 'function'
      ? CSS.escape(id)
      : id.replace(/["\\]/g, '\\$&').replace(/\n/g, '\\a ')
  return `button[data-id="${esc}"]`
}

// Short account label for dense places (table, chips): «…3000» from the IBAN, else the name.
export function accountShort(a: { iban?: string | null | undefined; name: string }): string {
  const iban = a.iban?.replace(/\s+/g, '')
  return iban && iban.length > 4 ? `…${iban.slice(-4)}` : a.name
}

export function TagChip({ tag, t }: { tag: TaxTag | undefined; t: T }) {
  if (!tag) return null
  const amber = tag === 'handwerker_35a' || tag === 'haushaltsnah_35a'
  return <span className={`chip ${amber ? 'amber' : 'teal'}`}>{t(`tag.${tag}`)}</span>
}

// Money in the UI locale, coloured like the artboard: income green, spending plain, transfers muted.
export function Amount({
  amount,
  currency,
  transfer,
}: {
  amount: string
  currency: string
  transfer?: boolean
}) {
  const { fmt } = useLocale()
  const positive = !amount.startsWith('-') && Number(amount) !== 0
  const cls = transfer ? 'muted' : positive ? 'pos' : ''
  const text = fmt.money(amount, currency)
  return <span className={`num ${cls}`}>{positive && !transfer ? `+${text}` : text}</span>
}

// Consent state of a bank connection (Settings.dc.html chip).
export function ConsentChip({
  validUntil,
  status,
  t,
  now,
}: {
  validUntil: string
  status: string
  t: T
  now?: Date
}) {
  const { fmt } = useLocale()
  const days = daysUntil(validUntil, now)
  const tone = consentTone(days, status)
  let text: string
  if (status === 'revoked') text = t('consent.revoked')
  else if (tone === 'red') text = t('consent.expired')
  else if (tone === 'amber') text = t('consent.days', { n: Math.max(days, 0) })
  else text = t('consent.until', { date: fmt.date(validUntil) })
  return (
    <span className={`chip ${tone}`} data-testid="consent-chip">
      {text}
    </span>
  )
}
