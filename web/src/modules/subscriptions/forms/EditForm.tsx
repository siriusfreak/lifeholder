import type { MessageInitShape } from '@bufbuild/protobuf'
import { useMutation } from '@connectrpc/connect-query'
import { useEffect } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { applyViolations } from '../../../api/violations.ts'
import {
  type Cadence,
  type Category,
  type Subscription,
  SubscriptionOrigin,
  TaxKind,
  TaxMark,
  UpdateSubscriptionRequestSchema,
} from '../../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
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
  displayName,
  isShared,
  SubscriptionService,
  useInvalidateSubs,
} from '../queries.ts'
import { amountOf, amountText, ruleText } from './common.ts'

type TaxChoice = 'none' | 'vorsorge' | 'werbungskosten'

interface Values {
  name: string
  amount: string
  cadence: Cadence
  category: Category
  notes: string
  shared: boolean
  taxKind: TaxChoice
  // Per cent, as typed.
  workShare: string
}

function taxChoice(k: TaxKind | undefined): TaxChoice {
  return k === TaxKind.VORSORGE
    ? 'vorsorge'
    : k === TaxKind.WERBUNGSKOSTEN
      ? 'werbungskosten'
      : 'none'
}

const TAX_MARK: Record<TaxChoice, TaxMark> = {
  none: TaxMark.NONE,
  vorsorge: TaxMark.VORSORGE,
  werbungskosten: TaxMark.WERBUNGSKOSTEN,
}

// «Изменить»: name, amount and period, category, notes, who sees it and the tax mark in one
// FormDrawer (react-hook-form, checked by UpdateSubscriptionRequest's own rules). Only what
// changed is sent: the name starts from the one the title shows («Patreon · Musterkanal»), and a
// kept name sends nothing, so the server's own naming stays.
export function EditForm({
  open,
  s: x,
  onClose,
}: {
  open: boolean
  s: Subscription
  onClose: () => void
}) {
  const t = useT(messages)
  const { locale } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateSubs()
  const update = useMutation(SubscriptionService.method.updateSubscription)
  const shown = displayName(x)
  const initial = (): Values => ({
    name: shown,
    amount: amountText(x.amount?.amount, locale),
    cadence: x.cadence,
    category: x.category,
    notes: x.notes,
    shared: isShared(x),
    taxKind: taxChoice(x.taxKind),
    workShare: x.workShare ? String(Math.round(Number(x.workShare) * 100)) : '',
  })
  const toRequest = (v: Values): MessageInitShape<typeof UpdateSubscriptionRequestSchema> => {
    const req: MessageInitShape<typeof UpdateSubscriptionRequestSchema> = { id: x.id }
    if (v.name.trim() !== shown) req.name = v.name.trim()
    const amount = amountOf(v.amount)
    if (Number(amount) !== Number(x.amount?.amount ?? 0) || Number.isNaN(Number(amount)))
      req.amount = amount
    if (v.cadence !== x.cadence) req.cadence = v.cadence
    if (v.category !== x.category) req.category = v.category
    if (v.notes !== x.notes) req.notes = v.notes
    if (v.shared !== isShared(x)) req.shared = v.shared
    if (v.taxKind !== taxChoice(x.taxKind)) req.taxKind = TAX_MARK[v.taxKind]
    if (v.taxKind === 'werbungskosten') {
      const pct = Math.min(100, Math.max(0, Number(v.workShare.replace(',', '.')) || 0))
      const share = (pct / 100).toFixed(2)
      if (Number(share) !== Number(x.workShare ?? -1)) req.workShare = share
    }
    return req
  }
  const form = useForm<Values>({
    defaultValues: initial(),
    resolver: protoResolver(UpdateSubscriptionRequestSchema, toRequest),
  })
  // biome-ignore lint/correctness/useExhaustiveDependencies: a fresh form each time it opens.
  useEffect(() => {
    if (open) form.reset(initial())
  }, [open, x.id, x.updatedAt])
  const { errors, isSubmitting } = form.formState
  const save = form.handleSubmit(async (v) => {
    const req = toRequest(v)
    try {
      if (Object.keys(req).length > 1) await update.mutateAsync(req)
      onClose()
    } catch (err) {
      if (!applyViolations(err, (name, e) => form.setError(name as keyof Values, e)))
        form.setError('root', { type: 'server', message: errorText(err) })
    } finally {
      void invalidate()
    }
  })
  const taxKind = form.watch('taxKind')
  const canShare = x.origin === SubscriptionOrigin.MANUAL && x.isMine
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('dr.kind')}
      icon="repeat"
      title={t('edit.title', { name: shown })}
      onSubmit={() => save()}
      submitting={isSubmitting}
      error={errors.root?.message && t('act.failed', { reason: errors.root.message })}
      testId="subs-edit"
    >
      <Controller
        control={form.control}
        name="name"
        render={({ field }) => (
          <TextField
            label={t('edit.name')}
            value={field.value}
            onChange={field.onChange}
            maxLength={120}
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
              label={t('edit.amount')}
              value={field.value}
              onChange={field.onChange}
              currency={x.currency || 'EUR'}
              errorMessage={ruleText(t, errors.amount?.type)}
            />
          )}
        />
        <Controller
          control={form.control}
          name="cadence"
          render={({ field }) => (
            <Select
              label={t('edit.cadence')}
              value={field.value}
              onChange={(v) => v !== null && field.onChange(v)}
              options={CADENCES.map((c) => ({ id: c, label: t(`cadence.${cadenceName(c)}`) }))}
            />
          )}
        />
      </FormRow>
      <Controller
        control={form.control}
        name="category"
        render={({ field }) => (
          <Select
            label={t('edit.category')}
            value={field.value}
            onChange={(v) => v !== null && field.onChange(v)}
            options={CATEGORIES.map((c) => ({ id: c, label: t(`cat.${categoryName(c)}`) }))}
          />
        )}
      />
      <Controller
        control={form.control}
        name="notes"
        render={({ field }) => (
          <TextField
            label={t('edit.notes')}
            optional
            multiline
            rows={2}
            maxLength={2000}
            value={field.value}
            onChange={field.onChange}
            errorMessage={ruleText(t, errors.notes?.type)}
          />
        )}
      />
      {canShare && (
        <Controller
          control={form.control}
          name="shared"
          render={({ field }) => (
            <Checkbox isSelected={field.value} onChange={field.onChange}>
              {t('edit.shared')}
            </Checkbox>
          )}
        />
      )}
      <FormRow>
        <Controller
          control={form.control}
          name="taxKind"
          render={({ field }) => (
            <Select
              label={t('tax.kind')}
              value={field.value}
              onChange={(v) => v !== null && field.onChange(v)}
              options={(['none', 'vorsorge', 'werbungskosten'] as const).map((k) => ({
                id: k,
                label: t(`tax.${k}`),
              }))}
            />
          )}
        />
        {taxKind === 'werbungskosten' && (
          <Controller
            control={form.control}
            name="workShare"
            render={({ field }) => (
              <TextField
                label={t('tax.share')}
                inputMode="numeric"
                value={field.value}
                onChange={(v) => field.onChange(v.replace(/\D/g, '').slice(0, 3))}
                errorMessage={ruleText(t, errors.workShare?.type)}
              />
            )}
          />
        )}
      </FormRow>
      <p className="muted small">{t('tax.note')}</p>
    </FormDrawer>
  )
}
