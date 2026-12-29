import type { MessageInitShape } from '@bufbuild/protobuf'
import { useMutation } from '@connectrpc/connect-query'
import { useEffect } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { applyViolations } from '../../api/violations.ts'
import {
  CreateDunningRequestSchema,
  type Letter,
  LetterSource,
  Stage,
} from '../../gen/lifeholder/dunning/v1/dunning_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { localizeDecimal } from '../../i18n/format.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { DatePicker } from '../../ui/kit/DatePicker.tsx'
import { FormDrawer, FormRow } from '../../ui/kit/FormDrawer.tsx'
import { parseMoneyInput } from '../../ui/kit/money.ts'
import { protoResolver } from '../../ui/kit/protoForm.ts'
import { Select } from '../../ui/kit/Select.tsx'
import { TextField } from '../../ui/kit/TextField.tsx'
import { Checkbox } from '../../ui/kit/Toggle.tsx'
import { messages } from './i18n.ts'
import type { T } from './parts.tsx'
import { DunningService, STAGES, stageName, useInvalidateDunning } from './queries.ts'

type AmountKey =
  | 'principal'
  | 'dunningFees'
  | 'collectionFees'
  | 'interest'
  | 'interestRate'
  | 'otherFees'
  | 'total'
type DateKey = 'letterDate' | 'receivedOn' | 'claimDate' | 'dueDate' | 'payBy'
type TextKey =
  | 'title'
  | 'creditor'
  | 'collector'
  | 'reference'
  | 'invoiceRefs'
  | 'customerRefs'
  | 'iban'
  | 'note'

type Values = { stage: Stage; level: string; flatFee40: boolean; publicLaw: boolean } & Record<
  AmountKey | DateKey | TextKey,
  string
>

const AMOUNTS: readonly AmountKey[] = [
  'principal',
  'dunningFees',
  'collectionFees',
  'interest',
  'interestRate',
  'otherFees',
  'total',
]
const DATES: readonly DateKey[] = ['letterDate', 'receivedOn', 'claimDate', 'dueDate', 'payBy']

function ruleText(t: T, type: string | undefined): string | undefined {
  if (!type || type === 'server') return undefined
  if (type.endsWith('max_len') || type.endsWith('max_items')) return t('form.tooLong')
  return t('form.invalid')
}

const refs = (s: string) =>
  s
    .split(/[,;]/)
    .map((x) => x.trim())
    .filter(Boolean)

function valuesOf(l: Letter | null, locale: string): Values {
  const text = (m: { amount: string } | undefined) => (m ? localizeDecimal(m.amount, locale) : '')
  return {
    stage: l?.stage || Stage.MAHNUNG,
    level: l?.level ? String(l.level) : '',
    title: l?.title ?? '',
    creditor: l?.creditor ?? '',
    collector: l?.collector ?? '',
    reference: l?.reference ?? '',
    invoiceRefs: (l?.invoiceRefs ?? []).join(', '),
    customerRefs: (l?.customerRefs ?? []).join(', '),
    iban: l?.iban ?? '',
    letterDate: l?.letterDate ?? '',
    receivedOn: l?.receivedOn ?? '',
    claimDate: l?.claimDate ?? '',
    dueDate: l?.dueDate ?? '',
    payBy: l?.payBy ?? '',
    principal: text(l?.principal),
    dunningFees: text(l?.dunningFees),
    collectionFees: text(l?.collectionFees),
    interest: text(l?.interest),
    interestRate: l?.interestRate ?? '',
    otherFees: text(l?.otherFees),
    total: text(l?.total),
    flatFee40: l?.flatFee40 ?? false,
    publicLaw: l?.publicLaw ?? false,
    note: l?.note ?? '',
  }
}

function toRequest(v: Values): MessageInitShape<typeof CreateDunningRequestSchema> {
  const out: Record<string, unknown> = {
    stage: v.stage,
    level: Number.parseInt(v.level, 10) || 0,
    title: v.title.trim(),
    creditor: v.creditor.trim(),
    collector: v.collector.trim(),
    reference: v.reference.trim(),
    invoiceRefs: refs(v.invoiceRefs),
    customerRefs: refs(v.customerRefs),
    iban: v.iban.replace(/\s+/g, '').toUpperCase(),
    flatFee40: v.flatFee40,
    publicLaw: v.publicLaw,
    note: v.note.trim(),
  }
  for (const k of DATES) if (v[k]) out[k] = v[k]
  for (const k of AMOUNTS) {
    const raw = v[k].trim()
    // Unreadable is marked for the pattern rule: «1.200» must not reach the server as 1,20 €.
    if (raw) out[k] = parseMoneyInput(raw) ?? `?${raw}`
  }
  return out as MessageInitShape<typeof CreateDunningRequestSchema>
}

// A letter entered by hand, or the facts of one read from a document or mail corrected (after
// that the automatic reading leaves them alone): one FormDrawer, checked by CreateDunningRequest's
// rules (the update takes the same fields).
export function LetterForm({
  open,
  initial,
  onClose,
}: {
  open: boolean
  initial: Letter | null
  onClose: () => void
}) {
  const t = useT(messages)
  const { locale } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateDunning()
  const create = useMutation(DunningService.method.createDunning)
  const update = useMutation(DunningService.method.updateDunning)
  const form = useForm<Values>({
    defaultValues: valuesOf(initial, locale),
    resolver: protoResolver(CreateDunningRequestSchema, toRequest),
  })
  // biome-ignore lint/correctness/useExhaustiveDependencies: a fresh form each time it opens.
  useEffect(() => {
    if (open) form.reset(valuesOf(initial, locale))
  }, [open, initial?.id])
  const { errors, isSubmitting } = form.formState
  const stage = form.watch('stage')
  const save = form.handleSubmit(async (v) => {
    try {
      const req = toRequest(v)
      if (initial) {
        const { $typeName: _, ...fields } = req as typeof req & { $typeName?: string }
        await update.mutateAsync({ ...fields, id: initial.id })
      } else await create.mutateAsync(req)
      onClose()
    } catch (err) {
      if (!applyViolations(err, (name, e) => form.setError(name as keyof Values, e)))
        form.setError('root', { type: 'server', message: errorText(err) })
    } finally {
      void invalidate()
    }
  })
  const text = (name: TextKey, label: string, multiline = false) => (
    <Controller
      control={form.control}
      name={name}
      render={({ field }) => (
        <TextField
          label={label}
          value={field.value}
          onChange={field.onChange}
          {...(multiline ? { multiline: true, rows: 2 } : {})}
          errorMessage={ruleText(t, errors[name]?.type)}
        />
      )}
    />
  )
  const amount = (name: AmountKey, label: string) => (
    <Controller
      control={form.control}
      name={name}
      render={({ field }) => (
        <TextField
          label={label}
          inputMode="decimal"
          mono
          value={field.value}
          onChange={field.onChange}
          errorMessage={ruleText(t, errors[name]?.type)}
        />
      )}
    />
  )
  const date = (name: DateKey, label: string) => (
    <Controller
      control={form.control}
      name={name}
      render={({ field }) => (
        <DatePicker
          label={label}
          optional
          value={field.value}
          onChange={field.onChange}
          errorMessage={ruleText(t, errors[name]?.type)}
        />
      )}
    />
  )
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('dr.kind')}
      icon="file"
      title={initial ? t('form.titleEdit') : t('form.titleNew')}
      onSubmit={() => save()}
      submitLabel={t('action.save')}
      submitting={isSubmitting}
      error={errors.root?.message && t('failed', { reason: errors.root.message })}
      testId="dun-form"
    >
      <FormRow>
        <Controller
          control={form.control}
          name="stage"
          render={({ field }) => (
            <Select
              label={t('form.stage')}
              value={field.value}
              onChange={(v) => v !== null && field.onChange(v)}
              options={STAGES.map((s) => ({ id: s, label: t(`stage.${stageName(s)}`) }))}
            />
          )}
        />
        {stage === Stage.MAHNUNG && (
          <Controller
            control={form.control}
            name="level"
            render={({ field }) => (
              <TextField
                label={t('form.level')}
                inputMode="numeric"
                value={field.value}
                onChange={(v) => field.onChange(v.replace(/\D/g, '').slice(0, 1))}
                errorMessage={ruleText(t, errors.level?.type)}
              />
            )}
          />
        )}
      </FormRow>
      <FormRow>
        {text('creditor', t('form.creditor'))}
        {text('collector', t('form.collector'))}
      </FormRow>
      <FormRow>
        {text('reference', t('form.reference'))}
        {text('iban', t('form.iban'))}
      </FormRow>
      <FormRow>
        {text('invoiceRefs', t('form.invoiceRefs'))}
        {text('customerRefs', t('form.customerRefs'))}
      </FormRow>
      <FormRow>
        {date('letterDate', t('form.letterDate'))}
        {date('receivedOn', t('form.receivedOn'))}
      </FormRow>
      <FormRow>
        {date('claimDate', t('form.claimDate'))}
        {date('dueDate', t('form.dueDate'))}
      </FormRow>
      {date('payBy', t('form.payBy'))}
      <FormRow>
        {amount('principal', t('form.principal'))}
        {amount('dunningFees', t('form.dunningFees'))}
      </FormRow>
      <FormRow>
        {amount('collectionFees', t('form.collectionFees'))}
        {amount('otherFees', t('form.otherFees'))}
      </FormRow>
      <FormRow>
        {amount('interest', t('form.interest'))}
        {amount('interestRate', t('form.interestRate'))}
      </FormRow>
      {amount('total', t('form.total'))}
      {text('title', t('form.title'))}
      <Controller
        control={form.control}
        name="flatFee40"
        render={({ field }) => (
          <Checkbox isSelected={field.value} onChange={field.onChange}>
            {t('form.flatFee40')}
          </Checkbox>
        )}
      />
      <Controller
        control={form.control}
        name="publicLaw"
        render={({ field }) => (
          <Checkbox isSelected={field.value} onChange={field.onChange}>
            {t('form.publicLaw')}
          </Checkbox>
        )}
      />
      {text('note', t('form.note'), true)}
      {initial && initial.source !== LetterSource.MANUAL && (
        <p className="muted small">{t('form.hint')}</p>
      )}
    </FormDrawer>
  )
}
