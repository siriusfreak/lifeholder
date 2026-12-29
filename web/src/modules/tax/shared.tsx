import { pluralCategory } from '../../i18n/format.ts'
import type { TFunction } from '../../i18n/I18nProvider.tsx'
import type { Locale, MessageKey } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// What the tax pages share that is no record type: the dictionary's t, an evidence kind's name, a
// counted noun, and the labels of the purchase register's reasons (the categories and
// subcategories are the catalogue's).

export type Key = MessageKey<typeof messages>
export type T = TFunction<Key>

const EVIDENCE_KINDS = [
  'document',
  'transaction',
  'payslip',
  'broker_event',
  'receipt',
  'mail_extraction',
  'subscription',
] as const
export function evidenceLabel(t: T, kind: string): string {
  return (EVIDENCE_KINDS as readonly string[]).includes(kind)
    ? t(`evidence.${kind as (typeof EVIDENCE_KINDS)[number]}`)
    : t('evidence.other')
}

// isDeductibleLine: a line category that goes into the return (agb.krankheit counts above the
// zumutbare Belastung and stays private; none and unclassified are nothing yet).
export function isDeductibleLine(c: string): boolean {
  return c.startsWith('wk.') || c.startsWith('35a.') || c === 'sa.spende' || c === 'agb.krankheit'
}

// A counted noun in the UI language: the key's .one/.few/.many form (Russian has three).
export function plural<K extends string>(
  t: (key: K, vars?: Record<string, string | number>) => string,
  locale: Locale,
  base: string,
  n: number,
  vars: Record<string, string | number> = {},
): string {
  const rule = pluralCategory(locale, n)
  const form = rule === 'one' ? 'one' : rule === 'few' ? 'few' : 'many'
  return t(`${base}.${form}` as K, { ...vars, n })
}

// Chips shown before «ещё N»: a policy paid monthly has a dozen payment chips, which would
// stretch its row; documents, receipts and the like come first, payments after.
export const EVIDENCE_SHOWN = 4

const REASONS = [
  'it_equipment',
  'office_furniture',
  'specialist_book',
  'work_software',
  'course',
  'typical_workwear',
  'craftsman_service',
  'household_service',
  'donation',
  'groceries',
  'consumer_goods',
  'entertainment',
  'clothing_private',
  'travel_private',
  'medical',
  'unclear',
] as const

export function reasonLabel(t: T, r: string): string {
  return (REASONS as readonly string[]).includes(r)
    ? t(`reason.${r as (typeof REASONS)[number]}`)
    : r
}
