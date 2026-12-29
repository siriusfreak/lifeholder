import { useMutation } from '@connectrpc/connect-query'
import { useEffect } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { applyViolations } from '../../../api/violations.ts'
import {
  AddSubscriptionPoolPaymentRequestSchema,
  type Pool,
  PoolDirection,
  PoolPaymentKind,
} from '../../../gen/lifeholder/subscriptions/v1/pools_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { DatePicker } from '../../../ui/kit/DatePicker.tsx'
import { FormDrawer, FormRow } from '../../../ui/kit/FormDrawer.tsx'
import { MoneyInput } from '../../../ui/kit/MoneyInput.tsx'
import { protoResolver } from '../../../ui/kit/protoForm.ts'
import { Select } from '../../../ui/kit/Select.tsx'
import { TextField } from '../../../ui/kit/TextField.tsx'
import { messages } from '../i18n.ts'
import { num, PoolService, todayIso, useInvalidateSubs } from '../queries.ts'
import { amountOf, amountText, ruleText } from './common.ts'

type PayKind = 'cash_in' | 'cash_out' | 'provider'

interface Values {
  memberId: string
  kind: PayKind
  amount: string
  paidOn: string
  note: string
}

// A payment outside the bank: cash a participant gave (or the owner gave back), or a participant
// paying the provider directly for a period.
export function PoolPaymentForm({
  open,
  pool,
  onClose,
}: {
  open: boolean
  pool: Pool
  onClose: () => void
}) {
  const t = useT(messages)
  const { locale } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateSubs()
  const add = useMutation(PoolService.method.addSubscriptionPoolPayment)
  const others = pool.members.filter((m) => !m.isOwner && m.id)
  const start = (): Values => {
    const first = others[0]
    return {
      memberId: first?.id ?? '',
      kind: 'cash_in',
      amount: first && num(first.owes) > 0 ? amountText(first.owes?.amount, locale) : '',
      paidOn: todayIso(),
      note: '',
    }
  }
  const toRequest = (v: Values) => ({
    id: pool.subscriptionId,
    memberId: v.memberId,
    kind: v.kind === 'provider' ? PoolPaymentKind.PROVIDER : PoolPaymentKind.CASH,
    ...(v.kind === 'provider'
      ? {}
      : { direction: v.kind === 'cash_out' ? PoolDirection.OUT : PoolDirection.IN }),
    amount: amountOf(v.amount),
    paidOn: v.paidOn,
    ...(v.note.trim() ? { note: v.note.trim() } : {}),
  })
  const form = useForm<Values>({
    defaultValues: start(),
    resolver: protoResolver(AddSubscriptionPoolPaymentRequestSchema, toRequest),
  })
  // biome-ignore lint/correctness/useExhaustiveDependencies: a fresh form each time it opens.
  useEffect(() => {
    if (open) form.reset(start())
  }, [open, pool.subscriptionId])
  const { errors, isSubmitting } = form.formState
  const save = form.handleSubmit(async (v) => {
    try {
      await add.mutateAsync(toRequest(v))
      onClose()
    } catch (err) {
      if (!applyViolations(err, (name, e) => form.setError(name as keyof Values, e)))
        form.setError('root', { type: 'server', message: errorText(err) })
    } finally {
      void invalidate()
    }
  })
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('pool.title')}
      icon="cash"
      title={t('pool.pay')}
      onSubmit={() => save()}
      submitLabel={t('pool.f.save')}
      submitting={isSubmitting}
      error={errors.root?.message && t('act.failed', { reason: errors.root.message })}
      testId="subs-pool-pay-form"
    >
      <FormRow>
        <Controller
          control={form.control}
          name="memberId"
          render={({ field }) => (
            <Select
              label={t('pool.p.member')}
              value={field.value || null}
              onChange={(v) => field.onChange(v ?? '')}
              options={others.map((m) => ({ id: m.id ?? '', label: m.name }))}
              errorMessage={ruleText(t, errors.memberId?.type)}
            />
          )}
        />
        <Controller
          control={form.control}
          name="kind"
          render={({ field }) => (
            <Select
              label={t('pool.p.kind')}
              value={field.value}
              onChange={(v) => v !== null && field.onChange(v)}
              options={(['cash_in', 'cash_out', 'provider'] as const).map((k) => ({
                id: k,
                label: t(`pool.p.kind.${k}`),
              }))}
            />
          )}
        />
      </FormRow>
      <FormRow>
        <Controller
          control={form.control}
          name="amount"
          render={({ field }) => (
            <MoneyInput
              label={t('pool.p.amount')}
              value={field.value}
              onChange={field.onChange}
              currency={pool.currency || 'EUR'}
              errorMessage={ruleText(t, errors.amount?.type)}
            />
          )}
        />
        <Controller
          control={form.control}
          name="paidOn"
          render={({ field }) => (
            <DatePicker
              label={t('pool.p.date')}
              value={field.value}
              onChange={field.onChange}
              errorMessage={ruleText(t, errors.paidOn?.type)}
            />
          )}
        />
      </FormRow>
      <Controller
        control={form.control}
        name="note"
        render={({ field }) => (
          <TextField
            label={t('pool.p.note')}
            optional
            maxLength={200}
            value={field.value}
            onChange={field.onChange}
          />
        )}
      />
    </FormDrawer>
  )
}
