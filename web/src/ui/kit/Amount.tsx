import { MONEY_MASK } from '../../i18n/format.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { typographicMinus } from './money.ts'
import './Amount.css'
import { kitMessages } from './messages.ts'

export interface AmountProps {
  // The API's exact decimal string («-12.34»), or a number.
  value: string | number
  currency?: string
  // auto: «−12,34 €» for money out, plain for money in; always: «+12,34 €» for money in too.
  sign?: 'auto' | 'always'
  // in: money in is green (ds.css .amt--in); muted for secondary figures.
  tone?: 'auto' | 'none' | 'muted'
  size?: 'md' | 'lg' | 'xl'
}

const isNegative = (v: string | number) =>
  typeof v === 'number' ? v < 0 : v.trim().startsWith('-')
const isZero = (v: string | number) => Number(v) === 0

// An amount of money in the UI language: mono, tabular, U+2212 for minus, never wrapped; masked
// (with a spoken «сумма скрыта») in privacy mode.
export function Amount({
  value,
  currency = 'EUR',
  sign = 'auto',
  tone = 'auto',
  size = 'md',
}: AmountProps) {
  const { fmt } = useLocale()
  const t = useT(kitMessages)
  const text = fmt.money(value, currency)
  const masked = text.includes(MONEY_MASK)
  const negative = isNegative(value) && !isZero(value)
  const positive = !negative && !isZero(value)
  let shown = typographicMinus(text)
  if (sign === 'always' && positive && !masked) shown = `+${shown}`
  const dataTone = masked
    ? undefined
    : tone === 'muted'
      ? 'muted'
      : tone === 'auto' && positive && sign === 'always'
        ? 'in'
        : undefined
  return (
    <span
      className="kit-amount"
      data-tone={dataTone}
      data-size={size}
      data-masked={masked ? '' : undefined}
      {...(masked ? { role: 'img', 'aria-label': t('kit.amount.hidden') } : {})}
    >
      {shown}
    </span>
  )
}
