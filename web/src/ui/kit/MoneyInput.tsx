import { useMemo, useState } from 'react'
import {
  TextField as AriaTextField,
  type TextFieldProps as AriaTextFieldProps,
  Group,
  Input,
  ToggleButton,
  ToggleButtonGroup,
} from 'react-aria-components'
import { INTL_LOCALE } from '../../i18n/format.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import './Field.css'
import { FieldFoot, FieldLabel, type FieldTextProps } from './Field.tsx'
import { kitMessages } from './messages.ts'
import { type ParseDecimalOptions, parseMoneyInput } from './money.ts'
import { defined } from './props.ts'

export type MoneyInputProps = Omit<
  AriaTextFieldProps,
  'className' | 'style' | 'children' | 'value' | 'defaultValue' | 'onChange' | 'type'
> &
  FieldTextProps & {
    // What the person typed («-12,50»); parse it with parseMoneyInput when submitting.
    value: string
    onChange: (value: string) => void
    currency?: string
    // A «− / +» switch before the amount (an expense or an income); the sign is part of value.
    signed?: boolean
    placeholder?: string
    maxFractionDigits?: number
  }

const SIGN = /^[-−–]/
const MINUS = /[-\u2212\u2013]/
const MINUS_ANYWHERE = /[-\u2212\u2013]/g

function currencySymbol(locale: string, currency: string): string {
  try {
    const parts = new Intl.NumberFormat(locale, {
      style: 'currency',
      currency,
      currencyDisplay: 'narrowSymbol',
    }).formatToParts(0)
    return parts.find((p) => p.type === 'currency')?.value ?? currency
  } catch {
    return currency
  }
}

// An amount field (ds.css .money): sign · amount · currency, mono and right-aligned, a decimal
// keyboard on phones. Takes «12,50», «12.5», «1 234,56», «1.234,56»; after the field is left, an
// input parseMoneyInput cannot read is marked invalid with a hint.
export function MoneyInput({
  label,
  optional,
  description,
  errorMessage,
  value,
  onChange,
  currency = 'EUR',
  signed,
  placeholder = '0,00',
  maxFractionDigits = 2,
  onBlur,
  ...rest
}: MoneyInputProps) {
  const t = useT(kitMessages)
  const { locale } = useLocale()
  const [touched, setTouched] = useState(false)
  const symbol = useMemo(() => currencySymbol(INTL_LOCALE[locale], currency), [locale, currency])
  const shown = signed ? value.trim().replace(SIGN, '') : value
  // The sign chosen before any digit is typed has nowhere to live in value yet.
  const [emptySign, setEmptySign] = useState(false)
  const negative = signed === true && (shown === '' ? emptySign : SIGN.test(value.trim()))
  // Only a field with a sign switch takes a minus: an unsigned one (cash, settle, warranty) is
  // parsed without negatives, so «-12» there is marked unreadable instead of failing on submit.
  const opts: ParseDecimalOptions = { maxFractionDigits, allowNegative: signed === true }
  const unreadable = touched && value.trim() !== '' && parseMoneyInput(value, opts) === null
  const error = errorMessage ?? (unreadable ? t('kit.notAmount') : undefined)

  const emit = (text: string, neg: boolean) => {
    if (!signed) return onChange(text)
    // A text that starts with a minus (pasted «-80», autofill, a minus typed before the digits)
    // makes the amount negative, whatever the switch showed. A minus typed elsewhere into the
    // amount flips the switch instead of staying in the text.
    const trimmed = text.trim()
    const body = trimmed.replace(MINUS_ANYWHERE, '')
    const next = SIGN.test(trimmed) ? true : MINUS.test(trimmed) ? !neg : neg
    setEmptySign(next)
    onChange(next && body !== '' ? `-${body}` : body)
  }

  return (
    <AriaTextField
      {...rest}
      value={shown}
      onChange={(text) => emit(text, negative)}
      onBlur={(e) => {
        setTouched(true)
        onBlur?.(e)
      }}
      inputMode="decimal"
      autoComplete="off"
      isInvalid={rest.isInvalid || error !== undefined}
      className="kit-field"
    >
      {label && <FieldLabel optional={optional}>{label}</FieldLabel>}
      <Group className={`kit-field-box kit-field-money`}>
        {signed && (
          <ToggleButtonGroup
            aria-label={t('kit.sign')}
            selectionMode="single"
            disallowEmptySelection
            selectedKeys={[negative ? 'minus' : 'plus']}
            onSelectionChange={(keys) => {
              const neg = keys.has('minus')
              const body = shown.trim()
              setEmptySign(neg)
              onChange(neg && body !== '' ? `-${body}` : body)
            }}
            className="kit-field-sign"
          >
            <ToggleButton id="minus" aria-label={t('kit.minus')} className="kit-field-sign-button">
              −
            </ToggleButton>
            <ToggleButton id="plus" aria-label={t('kit.plus')} className="kit-field-sign-button">
              +
            </ToggleButton>
          </ToggleButtonGroup>
        )}
        <Input className={`kit-field-inner kit-field-amount`} {...defined({ placeholder })} />
        <span className="kit-field-currency" aria-hidden="true">
          {symbol}
        </span>
      </Group>
      <FieldFoot description={description} errorMessage={error} />
    </AriaTextField>
  )
}
