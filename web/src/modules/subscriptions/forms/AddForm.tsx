import type { MessageInitShape } from '@bufbuild/protobuf'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useEffect } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { applyViolations } from '../../../api/violations.ts'
import {
  Cadence,
  type Category,
  CreateSubscriptionRequestSchema,
} from '../../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { DatePicker } from '../../../ui/kit/DatePicker.tsx'
import { FormDrawer, FormRow } from '../../../ui/kit/FormDrawer.tsx'
import { MoneyInput } from '../../../ui/kit/MoneyInput.tsx'
import { protoResolver } from '../../../ui/kit/protoForm.ts'
import { Select } from '../../../ui/kit/Select.tsx'
import { TextField } from '../../../ui/kit/TextField.tsx'
import { Checkbox } from '../../../ui/kit/Toggle.tsx'
import { messages } from '../i18n.ts'
import {
  CADENCES,
  CATEGORIES,
  cadenceName,
  categoryName,
  SubscriptionService,
  useInvalidateSubs,
} from '../queries.ts'
import { amountOf, amountText, optionalDate, ruleText } from './common.ts'

interface Values {
  name: string
  amount: string
  cadence: Cadence
  category: Category | 0
  nextCharge: string
  shared: boolean
}

// Adds a subscription by hand, perhaps from a mail signal (its sender, amount and date fill the
// form); from «Договоры» it is a contract, kept in the register before terms or documents.
export function AddForm({
  open,
  signalId,
  contract = false,
  onClose,
  onCreated,
}: {
  open: boolean
  signalId: string
  contract?: boolean
  onClose: () => void
  onCreated: (id: string) => void
}) {
  const t = useT(messages)
  const { locale } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateSubs()
  const signals = useQuery(
    SubscriptionService.method.listSubscriptionSignals,
    {},
    { enabled: open && signalId !== '' },
  )
  const signal = signals.data?.items.find((g) => g.id === signalId)
  const create = useMutation(SubscriptionService.method.createSubscription)
  const toRequest = (v: Values): MessageInitShape<typeof CreateSubscriptionRequestSchema> => ({
    name: v.name.trim(),
    amount: amountOf(v.amount),
    cadence: v.cadence,
    ...(v.category ? { category: v.category } : {}),
    ...(optionalDate(v.nextCharge) ? { nextCharge: v.nextCharge } : {}),
    shared: v.shared,
    ...(signalId ? { signalId } : {}),
    contract,
  })
  const initial = (): Values => ({
    name: signal?.sender ?? '',
    amount: amountText(signal?.amount, locale),
    cadence: Cadence.MONTHLY,
    category: 0,
    nextCharge: signal?.effectiveOn ?? '',
    shared: false,
  })
  const form = useForm<Values>({
    defaultValues: initial(),
    resolver: protoResolver(CreateSubscriptionRequestSchema, toRequest),
  })
  // biome-ignore lint/correctness/useExhaustiveDependencies: a fresh form each time it opens (and once the signal loads).
  useEffect(() => {
    if (open) form.reset(initial())
  }, [open, signal?.id])
  const { errors, isSubmitting } = form.formState
  const save = form.handleSubmit(async (v) => {
    try {
      const res = await create.mutateAsync(toRequest(v))
      void invalidate()
      if (res.subscription) onCreated(res.subscription.id)
      else onClose()
    } catch (err) {
      if (!applyViolations(err, (name, e) => form.setError(name as keyof Values, e)))
        form.setError('root', { type: 'server', message: errorText(err) })
    }
  })
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t(contract ? 'contracts.kind' : 'dr.kind')}
      icon="repeat"
      title={t(contract ? 'contracts.addTitle' : 'add.title')}
      onSubmit={() => save()}
      submitLabel={t('add.save')}
      submitting={isSubmitting}
      error={errors.root?.message && t('act.failed', { reason: errors.root.message })}
      testId="subs-add"
    >
      <Controller
        control={form.control}
        name="name"
        render={({ field }) => (
          <TextField
            label={t('add.name')}
            value={field.value}
            onChange={field.onChange}
            maxLength={120}
            autoFocus
            errorMessage={ruleText(t, errors.name?.type)}
          />
        )}
      />
      <FormRow>
        <Controller
          control={form.control}
          name="amount"
          render={({ field }) => (
            <MoneyInput
              label={t('add.amount')}
              value={field.value}
              onChange={field.onChange}
              errorMessage={ruleText(t, errors.amount?.type)}
            />
          )}
        />
        <Controller
          control={form.control}
          name="cadence"
          render={({ field }) => (
            <Select
              label={t('add.cadence')}
              value={field.value}
              onChange={(v) => v !== null && field.onChange(v)}
              options={CADENCES.map((c) => ({ id: c, label: t(`cadence.${cadenceName(c)}`) }))}
            />
          )}
        />
      </FormRow>
      <FormRow>
        <Controller
          control={form.control}
          name="category"
          render={({ field }) => (
            <Select
              label={t('add.category')}
              optional
              value={field.value === 0 ? null : field.value}
              onChange={(v) => field.onChange(v ?? 0)}
              options={CATEGORIES.map((c) => ({ id: c, label: t(`cat.${categoryName(c)}`) }))}
            />
          )}
        />
        <Controller
          control={form.control}
          name="nextCharge"
          render={({ field }) => (
            <DatePicker
              label={t('add.next')}
              optional
              value={field.value}
              onChange={field.onChange}
              errorMessage={ruleText(t, errors.nextCharge?.type)}
            />
          )}
        />
      </FormRow>
      <Controller
        control={form.control}
        name="shared"
        render={({ field }) => (
          <Checkbox isSelected={field.value} onChange={field.onChange}>
            {t('add.shared')}
          </Checkbox>
        )}
      />
    </FormDrawer>
  )
}
