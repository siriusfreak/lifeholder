import { localizeDecimal } from '../../../i18n/format.ts'
import type { T } from '../parts.tsx'

// The words of a protovalidate rule a field broke (ui/kit/protoForm.ts gives the rule id as the
// error's type), the same for every form of the module.
export function ruleText(t: T, type: string | undefined): string | undefined {
  if (!type) return undefined
  if (type === 'server') return undefined
  if (type.endsWith('max_len') || type.endsWith('max_items')) return t('form.tooLong')
  if (type === 'required' || type.endsWith('min_len')) return t('form.required')
  return t('form.invalid')
}

// An amount as the request takes it («12,50» → "12.50") and the same left empty: what cannot be
// read as money is marked so the request's pattern rule names the field (a German «1.200» would
// otherwise pass the decimal pattern and be saved as 1,20 €).
export { amountOf, optionalAmount } from '../../../components/obligations/form.tsx'

// A date the person may leave empty.
export const optionalDate = (v: string): string | undefined => (v === '' ? undefined : v)

// The text of a decimal the server sent («13.99»), as the person edits it («13,99» in ru).
export function amountText(v: string | undefined, locale: string): string {
  if (!v) return ''
  return localizeDecimal(v, locale)
}
