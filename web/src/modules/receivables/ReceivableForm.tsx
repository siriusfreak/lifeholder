import type { MessageInitShape } from '@bufbuild/protobuf'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useEffect } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { applyViolations } from '../../api/violations.ts'
import {
  CreateReceivableRequestSchema,
  LinkRole,
  type Receivable,
  ReceivableKind,
} from '../../gen/lifeholder/receivables/v1/receivables_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { localizeDecimal } from '../../i18n/format.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { DatePicker } from '../../ui/kit/DatePicker.tsx'
import { FormDrawer, FormRow } from '../../ui/kit/FormDrawer.tsx'
import { MoneyInput } from '../../ui/kit/MoneyInput.tsx'
import { parseMoneyInput } from '../../ui/kit/money.ts'
import { protoResolver } from '../../ui/kit/protoForm.ts'
import { Select } from '../../ui/kit/Select.tsx'
import { TextField } from '../../ui/kit/TextField.tsx'
import { Checkbox } from '../../ui/kit/Toggle.tsx'
import { messages } from './i18n.ts'
import { KINDS, kindName, ReceivableService, useInvalidateReceivables } from './queries.ts'

type T = ReturnType<typeof useT<MessageKey<typeof messages>>>

interface Values {
  kind: ReceivableKind
  title: string
  counterparty: string
  counterpartyIban: string
  reference: string
  amount: string
  originTxId: string
  originOn: string
  eventOn: string
  expectedBy: string
  claimDeadline: string
  note: string
  isShared: boolean
}

const HINTS: Partial<Record<ReceivableKind, MessageKey<typeof messages>>> = {
  [ReceivableKind.DEPOSIT]: 'hint.deposit',
  [ReceivableKind.RAIL_COMP]: 'hint.rail_comp',
  [ReceivableKind.FLIGHT_COMP]: 'hint.flight_comp',
  [ReceivableKind.LOAN_TO_PERSON]: 'hint.loan_to_person',
}

function ruleText(t: T, type: string | undefined): string | undefined {
  if (!type || type === 'server') return undefined
  if (type.endsWith('max_len')) return t('form.tooLong')
  return t('form.invalid')
}

function valuesOf(r: Receivable | null, locale: string): Values {
  const amount = r?.amount?.amount ?? ''
  return {
    kind: r?.kind || ReceivableKind.LOAN_TO_PERSON,
    title: r?.title ?? '',
    counterparty: r?.counterparty ?? '',
    counterpartyIban: r?.counterpartyIban ?? '',
    reference: r?.reference ?? '',
    amount: localizeDecimal(amount, locale),
    originTxId: r?.links.find((l) => l.role === LinkRole.ORIGIN)?.transactionId ?? '',
    originOn: r?.originOn ?? '',
    eventOn: r?.eventOn ?? '',
    expectedBy: r?.expectedBy ?? '',
    // The stored deadline goes back as it is (a hand-set one must survive an edit of the note);
    // emptied, the server puts the legal default for the kind.
    claimDeadline: r?.claimDeadline ?? '',
    note: r?.note ?? '',
    isShared: r?.isShared ?? false,
  }
}

const opt = (v: string) => (v.trim() === '' ? {} : null)

function toRequest(v: Values): MessageInitShape<typeof CreateReceivableRequestSchema> {
  // What cannot be read as money is marked so the pattern rule names the field: a German «1.200»
  // would otherwise pass it and be saved as 1,20 €.
  const amount =
    v.amount.trim() === '' ? undefined : (parseMoneyInput(v.amount) ?? `?${v.amount.trim()}`)
  return {
    kind: v.kind,
    title: v.title.trim(),
    counterparty: v.counterparty.trim(),
    counterpartyIban: v.counterpartyIban.replace(/\s+/g, '').toUpperCase(),
    reference: v.reference.trim(),
    note: v.note.trim(),
    isShared: v.isShared,
    ...(amount ? { amount } : {}),
    ...(opt(v.originTxId) ?? { originTxId: v.originTxId }),
    ...(opt(v.originOn) ?? { originOn: v.originOn }),
    ...(opt(v.eventOn) ?? { eventOn: v.eventOn }),
    ...(opt(v.expectedBy) ?? { expectedBy: v.expectedBy }),
    ...(opt(v.claimDeadline) ?? { claimDeadline: v.claimDeadline }),
  }
}

// A debt added or changed by hand, in a FormDrawer (react-hook-form, checked by
// CreateReceivableRequest's own rules; the update takes the same fields).
export function ReceivableForm({
  open,
  initial,
  onClose,
}: {
  open: boolean
  initial: Receivable | null
  onClose: () => void
}) {
  const t = useT(messages)
  const { fmt, locale } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateReceivables()
  const origins = useQuery(ReceivableService.method.listReceivableOrigins, {}, { enabled: open })
  const create = useMutation(ReceivableService.method.createReceivable)
  const update = useMutation(ReceivableService.method.updateReceivable)
  const form = useForm<Values>({
    defaultValues: valuesOf(initial, locale),
    resolver: protoResolver(CreateReceivableRequestSchema, toRequest),
  })
  // biome-ignore lint/correctness/useExhaustiveDependencies: a fresh form each time it opens.
  useEffect(() => {
    if (open) form.reset(valuesOf(initial, locale))
  }, [open, initial?.id])
  const { errors, isSubmitting } = form.formState
  const kind = form.watch('kind')
  const save = form.handleSubmit(async (v) => {
    try {
      const req = toRequest(v)
      if (initial) {
        // The update takes the create's fields and the id.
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
  const text = (
    name: 'title' | 'counterparty' | 'counterpartyIban' | 'reference',
    label: string,
    optional = false,
  ) => (
    <Controller
      control={form.control}
      name={name}
      render={({ field }) => (
        <TextField
          label={label}
          optional={optional}
          value={field.value}
          onChange={field.onChange}
          errorMessage={ruleText(t, errors[name]?.type)}
        />
      )}
    />
  )
  const date = (
    name: 'originOn' | 'eventOn' | 'expectedBy' | 'claimDeadline',
    label: string,
    description?: string,
  ) => (
    <Controller
      control={form.control}
      name={name}
      render={({ field }) => (
        <DatePicker
          label={label}
          optional
          value={field.value}
          onChange={field.onChange}
          {...(description ? { description } : {})}
          errorMessage={ruleText(t, errors[name]?.type)}
        />
      )}
    />
  )
  const current = initial?.claimDeadline
    ? fmt.date(initial.claimDeadline)
    : t('form.claimDeadlineAuto')
  const hint = HINTS[kind]
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('dr.kind')}
      icon="receipt"
      title={initial ? t('form.titleEdit') : t('form.titleNew')}
      onSubmit={() => save()}
      submitLabel={t('action.save')}
      submitting={isSubmitting}
      error={errors.root?.message && t('failed', { reason: errors.root.message })}
      testId="rcv-form"
    >
      <Controller
        control={form.control}
        name="kind"
        render={({ field }) => (
          <Select
            label={t('form.kind')}
            value={field.value}
            onChange={(v) => v !== null && field.onChange(v)}
            options={KINDS.map((k) => ({ id: k, label: t(`kind.${kindName(k)}`) }))}
          />
        )}
      />
      {hint && <p className="muted small">{t(hint)}</p>}
      <FormRow>
        {text('title', t('form.title'))}
        {text('counterparty', t('form.counterparty'))}
      </FormRow>
      <Controller
        control={form.control}
        name="amount"
        render={({ field }) => (
          <MoneyInput
            label={t('form.amount')}
            description={t('form.amountHint')}
            value={field.value}
            onChange={field.onChange}
            errorMessage={ruleText(t, errors.amount?.type)}
          />
        )}
      />
      <Controller
        control={form.control}
        name="originTxId"
        render={({ field }) => (
          <Select
            label={t('form.origin')}
            value={field.value || 'none'}
            onChange={(v) => field.onChange(v === 'none' || v === null ? '' : v)}
            options={[
              { id: 'none', label: t('form.originNone') },
              ...(origins.data?.items ?? []).map((b) => ({
                id: b.id,
                label: `${fmt.date(b.date)} · ${fmt.money(b.amount?.amount ?? '0', b.currency)} · ${b.name}`,
              })),
            ]}
          />
        )}
      />
      <FormRow>
        {date('originOn', t('form.originOn'))}
        {kind === ReceivableKind.DEPOSIT && date('eventOn', t('form.eventOn'))}
      </FormRow>
      <FormRow>
        {date('expectedBy', t('form.expectedBy'))}
        {date('claimDeadline', t('form.claimDeadline'), t('form.claimDeadlineHint', { current }))}
      </FormRow>
      <FormRow>
        {text('counterpartyIban', t('form.iban'))}
        {text('reference', t('form.reference'))}
      </FormRow>
      <Controller
        control={form.control}
        name="note"
        render={({ field }) => (
          <TextField
            label={t('form.note')}
            optional
            multiline
            rows={2}
            value={field.value}
            onChange={field.onChange}
            errorMessage={ruleText(t, errors.note?.type)}
          />
        )}
      />
      <Controller
        control={form.control}
        name="isShared"
        render={({ field }) => (
          <Checkbox isSelected={field.value} onChange={field.onChange}>
            {t('form.shared')}
          </Checkbox>
        )}
      />
    </FormDrawer>
  )
}
