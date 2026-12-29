import { useMutation } from '@connectrpc/connect-query'
import { useEffect } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { applyViolations } from '../../../api/violations.ts'
import { Visibility } from '../../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  SetSubscriptionPromoRequestSchema,
  type Subscription,
  type SubscriptionPromo,
} from '../../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { DatePicker } from '../../../ui/kit/DatePicker.tsx'
import { FormDrawer, FormRow } from '../../../ui/kit/FormDrawer.tsx'
import { MoneyInput } from '../../../ui/kit/MoneyInput.tsx'
import { protoResolver } from '../../../ui/kit/protoForm.ts'
import { Checkbox } from '../../../ui/kit/Toggle.tsx'
import { messages } from '../i18n.ts'
import { displayName, isShared, SubscriptionService, useInvalidateSubs } from '../queries.ts'
import { amountText, optionalAmount, optionalDate, ruleText } from './common.ts'

interface Values {
  promoUntil: string
  promoPrice: string
  regularPrice: string
  bonusAmount: string
  bonusExpectedOn: string
  private: boolean
}

// The caller's own promo, entered by hand: an introductory price until a day and the price after
// it, and a Neukundenbonus; kept private on a shared subscription when asked.
export function PromoForm({
  open,
  s: x,
  initial,
  onClose,
}: {
  open: boolean
  s: Subscription
  initial: SubscriptionPromo | undefined
  onClose: () => void
}) {
  const t = useT(messages)
  const { locale } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateSubs()
  const set = useMutation(SubscriptionService.method.setSubscriptionPromo)
  const shared = isShared(x)
  const start = (): Values => ({
    promoUntil: initial?.promoUntil ?? '',
    promoPrice: amountText(initial?.promoPrice, locale),
    regularPrice: amountText(initial?.regularPrice, locale),
    bonusAmount: amountText(initial?.bonusAmount, locale),
    bonusExpectedOn: initial?.bonusExpectedOn ?? '',
    private: initial ? initial.visibility === Visibility.PRIVATE : false,
  })
  const toRequest = (v: Values) => {
    const bonus = optionalAmount(v.bonusAmount)
    return {
      id: x.id,
      ...(optionalDate(v.promoUntil) ? { promoUntil: v.promoUntil } : {}),
      ...(optionalAmount(v.promoPrice) ? { promoPrice: optionalAmount(v.promoPrice) } : {}),
      ...(optionalAmount(v.regularPrice) ? { regularPrice: optionalAmount(v.regularPrice) } : {}),
      ...(bonus ? { bonusAmount: bonus } : {}),
      ...(bonus && optionalDate(v.bonusExpectedOn) ? { bonusExpectedOn: v.bonusExpectedOn } : {}),
      private: shared && v.private,
    }
  }
  const form = useForm<Values>({
    defaultValues: start(),
    resolver: protoResolver(SetSubscriptionPromoRequestSchema, toRequest),
  })
  // biome-ignore lint/correctness/useExhaustiveDependencies: a fresh form each time it opens.
  useEffect(() => {
    if (open) form.reset(start())
  }, [open, x.id, initial?.id])
  const { errors, isSubmitting } = form.formState
  const v = form.watch()
  const empty = !v.promoUntil && !optionalAmount(v.bonusAmount)
  const save = form.handleSubmit(async (values) => {
    if (empty) return
    try {
      await set.mutateAsync(toRequest(values))
      onClose()
    } catch (err) {
      if (!applyViolations(err, (name, e) => form.setError(name as keyof Values, e)))
        form.setError('root', { type: 'server', message: errorText(err) })
    } finally {
      void invalidate()
    }
  })
  const money = (name: 'promoPrice' | 'regularPrice' | 'bonusAmount', label: string) => (
    <Controller
      control={form.control}
      name={name}
      render={({ field }) => (
        <MoneyInput
          label={label}
          optional
          value={field.value}
          onChange={field.onChange}
          currency={x.currency || 'EUR'}
          errorMessage={ruleText(t, errors[name]?.type)}
        />
      )}
    />
  )
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={displayName(x)}
      icon="percent"
      title={t('promo.title')}
      onSubmit={() => save()}
      submitLabel={t('promo.f.save')}
      submitting={isSubmitting || empty}
      error={errors.root?.message && t('act.failed', { reason: errors.root.message })}
      testId="subs-promo-form"
    >
      <FormRow>
        <Controller
          control={form.control}
          name="promoUntil"
          render={({ field }) => (
            <DatePicker
              label={t('promo.f.until')}
              optional
              value={field.value}
              onChange={field.onChange}
              errorMessage={ruleText(t, errors.promoUntil?.type)}
            />
          )}
        />
        {money('promoPrice', t('promo.f.price'))}
      </FormRow>
      {money('regularPrice', t('promo.f.regular'))}
      <FormRow>
        {money('bonusAmount', t('promo.f.bonus'))}
        <Controller
          control={form.control}
          name="bonusExpectedOn"
          render={({ field }) => (
            <DatePicker
              label={t('promo.f.bonusOn')}
              optional
              isDisabled={!optionalAmount(v.bonusAmount)}
              value={field.value}
              onChange={field.onChange}
            />
          )}
        />
      </FormRow>
      {shared && (
        <Controller
          control={form.control}
          name="private"
          render={({ field }) => (
            <Checkbox isSelected={field.value} onChange={field.onChange}>
              {t('promo.f.private')}
            </Checkbox>
          )}
        />
      )}
    </FormDrawer>
  )
}
