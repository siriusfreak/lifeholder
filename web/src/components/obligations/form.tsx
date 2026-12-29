import type { DescMessage, MessageInitShape } from '@bufbuild/protobuf'
import { useEffect } from 'react'
import type { Key } from 'react-aria-components'
import {
  type Control,
  Controller,
  type FieldErrors,
  type FieldPath,
  type FieldValues,
  type UseFormReturn,
  useForm,
} from 'react-hook-form'
import { applyViolations } from '../../api/violations.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { localizeDecimal } from '../../i18n/format.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { defineMessages, type Messages } from '../../i18n/messages.ts'
import { DateField } from '../../ui/kit/DatePicker.tsx'
import type { Option } from '../../ui/kit/ListBox.tsx'
import { MoneyInput } from '../../ui/kit/MoneyInput.tsx'
import { parseMoneyInput } from '../../ui/kit/money.ts'
import { protoResolver } from '../../ui/kit/protoForm.ts'
import { Select } from '../../ui/kit/Select.tsx'
import { TextField } from '../../ui/kit/TextField.tsx'
import { Checkbox } from '../../ui/kit/Toggle.tsx'

// The FormDrawers of the obligations pages (stage 4, part 2): react-hook-form values checked by the
// request's own protovalidate rules (ARCH-V2 §5.4), the server's field violations on their fields,
// and one line of fields per control so a form reads as its list of fields. Imported by form code
// only, which loads with the page.

export const messages = defineMessages({
  en: {
    required: 'Fill this in',
    invalid: 'Check the value',
    number: 'Enter a number',
    money: 'Enter an amount, e.g. 12.50',
    date: 'Pick a date',
    tooLong: 'Too long',
    failed: 'That did not work: {reason}',
  },
  lazy: import.meta.glob('./form.[a-z][a-z].ts', { import: 'default' }),
})

// What the person typed as a money amount, as the request takes it: «1.234,50» → "1234.50".
// What cannot be read as money is marked so the request's pattern rule names the field: a German
// «1.200» would otherwise pass the decimal pattern and reach the server as 1.20 €.
export function amountOf(text: string): string {
  return parseMoneyInput(text, { allowNegative: false }) ?? `?${text.trim()}`
}

// An amount the person may leave empty.
export function optionalAmount(text: string): string | undefined {
  return text.trim() === '' ? undefined : amountOf(text)
}

// A signed amount (a Nachzahlung or a Guthaben) the person may leave empty.
export function optionalSigned(text: string): string | undefined {
  if (text.trim() === '') return undefined
  return parseMoneyInput(text) ?? `?${text.trim()}`
}

// A decimal that is not money (m², €/m², an index, a meter reading): «62,5» → "62.5"; empty
// stays undefined and what cannot be read goes as typed for the rule to name.
export function optionalDecimal(text: string): string | undefined {
  const v = text.trim().replace(/\s/g, '')
  if (v === '') return undefined
  const lastComma = v.lastIndexOf(',')
  const lastDot = v.lastIndexOf('.')
  // «1.234,5»: dots group thousands; «1,234.5»: commas do.
  const out = lastComma > lastDot ? v.replace(/\./g, '').replace(',', '.') : v.replace(/,/g, '')
  return /^-?\d+(\.\d+)?$/.test(out) ? out : v
}

// A date the person may leave empty.
export const optionalDate = (v: string): string | undefined => (v === '' ? undefined : v)

// A decimal the server sent («13.50») as the person edits it («13,50» in ru).
export function decimalText(v: string | undefined, locale: string): string {
  if (!v) return ''
  return localizeDecimal(v, locale)
}

export interface ObligationForm<V extends FieldValues> {
  form: UseFormReturn<V>
  errors: FieldErrors<V>
  submitting: boolean
  // The form's submit: checks the values, sends them, and closes on success. The promise settles
  // when it is done (FormDrawer drops a second submit until then).
  save: () => Promise<void>
  // The error under the form (a failure that is no field's).
  error: string | undefined
}

// useObligationForm: a form that starts from initial() each time it opens, is checked by the rules
// of the request toRequest builds, and on submit runs send (the mutation) and then onDone. Field
// violations of the request's nested message (lease.title) land on the form's field of that
// name (title) when strip names the prefix.
export function useObligationForm<V extends FieldValues, D extends DescMessage>(opts: {
  open: boolean
  // What resets the form while it is open (the record's id and version).
  deps?: readonly unknown[]
  initial: () => V
  schema: D
  toRequest: (v: V) => MessageInitShape<D>
  send: (req: MessageInitShape<D>) => Promise<unknown>
  onDone: () => void
  strip?: string
  // The form's field of a request field it names otherwise (workShare → share), for the rules'
  // violations and the server's alike; also a word the server names a field by in its message.
  fields?: Readonly<Record<string, string>>
  // Checks the request's rules cannot say (a range, an order of dates, a field the server
  // requires): the form field → the words, empty when fine. Run with the rules, before sending.
  check?: (v: V) => Readonly<Record<string, string | undefined>>
  // The module's messages for its own error codes (error.<code>).
  errors?: Messages
}): ObligationForm<V> {
  const t = useT(messages)
  const errorText = useDescribeError(opts.errors)
  const strip = opts.strip ? `${opts.strip}.` : ''
  const field = (path: string, values: V) => {
    const p = strip && path.startsWith(strip) ? path.slice(strip.length) : path
    const [head = '', ...rest] = p.split('.')
    const name = opts.fields?.[head] ?? head
    return name in values ? [name, ...rest].join('.') : undefined
  }
  const rules = protoResolver(opts.schema, opts.toRequest, { field })
  const form = useForm<V>({
    defaultValues: opts.initial() as never,
    resolver: async (values, ctx, o) => {
      const res = await rules(values, ctx, o)
      // A check's words are the more precise ones: they replace a rule's on the same field.
      const checked = Object.entries(opts.check?.(values) ?? {}).filter(
        (e): e is [string, string] => !!e[1],
      )
      if (checked.length === 0) return res
      const errors: Record<string, unknown> = { ...res.errors }
      for (const [name, message] of checked) errors[name] = { type: 'check', message }
      return { values: {}, errors: errors as FieldErrors<V> }
    },
  })
  // biome-ignore lint/correctness/useExhaustiveDependencies: a fresh form each time it opens.
  useEffect(() => {
    if (opts.open) form.reset(opts.initial())
  }, [opts.open, ...(opts.deps ?? [])])
  const { errors, isSubmitting } = form.formState
  const save = form.handleSubmit(async (v) => {
    try {
      await opts.send(opts.toRequest(v))
      opts.onDone()
    } catch (err) {
      // A violation (or a field the refusal names) on a field the form shows lands on it; anything
      // else, or nothing, is said under the form.
      let landed = false
      const set = (name: string, e: { type: string; message?: string }) => {
        const f = field(name, form.getValues())
        if (f) {
          form.setError(f as FieldPath<V>, e)
          landed = true
        }
      }
      applyViolations(err, set)
      if (!landed) namedFields(err, set)
      if (!landed) form.setError('root', { type: 'server', message: errorText(err) })
    }
  })
  const root = errors.root?.message
  return {
    form,
    errors,
    submitting: isSubmitting,
    save: () => save(),
    error: root ? t('failed', { reason: root }) : undefined,
  }
}

// namedFields is the fallback for a refusal without field violations whose message ends in the
// fields it refused («invalid input: car_km», «…: name, insurer and type»): each word is offered to
// set as a field (snake_case as the server writes it, camelCased), which keeps those the form has.
function namedFields(err: unknown, set: (name: string, e: { type: string }) => void) {
  const msg = err instanceof Error ? err.message : ''
  const tail = msg.slice(msg.lastIndexOf(':') + 1)
  for (const word of tail.split(/,|\band\b|\bor\b/)) {
    const w = word.trim()
    if (/^[a-z][a-z0-9_]*$/.test(w))
      set(
        w.replace(/_([a-z0-9])/g, (_, c: string) => c.toUpperCase()),
        { type: 'invalid' },
      )
  }
}

// What the field holds, for the words of its error.
export interface RuleContext {
  // Nothing typed: the rule it broke is that it is needed.
  empty?: boolean
  kind?: 'number' | 'money' | 'date'
}

// The words of the rule a field broke.
export function useRuleText(): (type: string | undefined, ctx?: RuleContext) => string | undefined {
  const t = useT(messages)
  return (type, ctx = {}) => {
    if (!type || type === 'server') return undefined
    if (type.endsWith('max_len') || type.endsWith('max_items')) return t('tooLong')
    if (ctx.empty || type === 'required' || type.endsWith('min_len') || type.endsWith('min_items'))
      return t('required')
    if (ctx.kind) return t(ctx.kind)
    return t('invalid')
  }
}

interface FieldProps<V extends FieldValues> {
  control: Control<V>
  name: FieldPath<V>
  label: string
  errors: FieldErrors<V>
  optional?: boolean
  description?: string
  testId?: string
}

function errorOf<V extends FieldValues>(errors: FieldErrors<V>, name: string) {
  let at: unknown = errors
  for (const part of name.split('.')) at = (at as Record<string, unknown> | undefined)?.[part]
  return at as { type?: string; message?: string } | undefined
}

// The words under a field: the form's own (a check's), else those of the rule it broke.
function fieldError<V extends FieldValues>(
  rule: ReturnType<typeof useRuleText>,
  errors: FieldErrors<V>,
  name: string,
  value: unknown,
  kind?: RuleContext['kind'],
): string | undefined {
  const e = errorOf(errors, name)
  if (!e) return undefined
  if (e.message) return e.message
  const empty = typeof value === 'string' && value.trim() === ''
  return rule(e.type, { empty, ...(kind ? { kind } : {}) })
}

export function TextCtl<V extends FieldValues>({
  control,
  name,
  label,
  errors,
  optional,
  description,
  testId,
  multiline,
  maxLength,
  mono,
  inputMode,
}: FieldProps<V> & {
  multiline?: boolean
  maxLength?: number
  mono?: boolean
  inputMode?: 'decimal' | 'numeric' | 'text'
}) {
  const rule = useRuleText()
  return (
    <Controller
      control={control}
      name={name}
      render={({ field }) => (
        <TextField
          label={label}
          {...(optional ? { optional } : {})}
          {...(description ? { description } : {})}
          {...(multiline ? { multiline, rows: 3 } : {})}
          {...(maxLength ? { maxLength } : {})}
          {...(mono ? { mono } : {})}
          {...(inputMode ? { inputMode } : {})}
          value={field.value as string}
          onChange={field.onChange}
          errorMessage={fieldError(
            rule,
            errors,
            name,
            field.value,
            inputMode === 'decimal' || inputMode === 'numeric' ? 'number' : undefined,
          )}
          {...(testId ? { 'data-testid': testId } : {})}
        />
      )}
    />
  )
}

export function MoneyCtl<V extends FieldValues>({
  control,
  name,
  label,
  errors,
  optional,
  description,
  signed,
}: FieldProps<V> & { signed?: boolean }) {
  const rule = useRuleText()
  return (
    <Controller
      control={control}
      name={name}
      render={({ field }) => (
        <MoneyInput
          label={label}
          {...(optional ? { optional } : {})}
          {...(description ? { description } : {})}
          {...(signed ? { signed } : {})}
          value={field.value as string}
          onChange={field.onChange}
          errorMessage={fieldError(rule, errors, name, field.value, 'money')}
        />
      )}
    />
  )
}

export function DateCtl<V extends FieldValues>({
  control,
  name,
  label,
  errors,
  optional,
  description,
  min,
  max,
}: FieldProps<V> & { min?: string; max?: string }) {
  const rule = useRuleText()
  return (
    <Controller
      control={control}
      name={name}
      render={({ field }) => (
        <DateField
          label={label}
          {...(optional ? { optional } : {})}
          {...(description ? { description } : {})}
          {...(min ? { min } : {})}
          {...(max ? { max } : {})}
          value={field.value as string}
          onChange={field.onChange}
          errorMessage={fieldError(rule, errors, name, field.value, 'date')}
        />
      )}
    />
  )
}

export function SelectCtl<V extends FieldValues, K extends Key>({
  control,
  name,
  label,
  errors,
  optional,
  description,
  options,
}: FieldProps<V> & { options: readonly Option<K>[] }) {
  const rule = useRuleText()
  return (
    <Controller
      control={control}
      name={name}
      render={({ field }) => (
        <Select<K>
          label={label}
          {...(optional ? { optional } : {})}
          {...(description ? { description } : {})}
          value={field.value as K}
          onChange={(v) => v !== null && field.onChange(v)}
          options={options}
          errorMessage={fieldError(rule, errors, name, field.value, undefined)}
        />
      )}
    />
  )
}

export function CheckCtl<V extends FieldValues>({
  control,
  name,
  label,
}: Pick<FieldProps<V>, 'control' | 'name' | 'label'>) {
  return (
    <Controller
      control={control}
      name={name}
      render={({ field }) => (
        <Checkbox isSelected={field.value as boolean} onChange={field.onChange}>
          {label}
        </Checkbox>
      )}
    />
  )
}
