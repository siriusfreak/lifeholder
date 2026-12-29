import type { MessageInitShape } from '@bufbuild/protobuf'
import { useMutation } from '@connectrpc/connect-query'
import { useEffect, useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { applyViolations } from '../../../api/violations.ts'
import { SetSubscriptionTermsRequestSchema } from '../../../gen/lifeholder/subscriptions/v1/contracts_pb.ts'
import {
  type GetSubscriptionResponse,
  NoticeUnit,
  type Terms,
  type TermsSource,
} from '../../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useT } from '../../../i18n/I18nProvider.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { DatePicker } from '../../../ui/kit/DatePicker.tsx'
import { FormDrawer, FormRow } from '../../../ui/kit/FormDrawer.tsx'
import { protoResolver } from '../../../ui/kit/protoForm.ts'
import { Select } from '../../../ui/kit/Select.tsx'
import { TextField } from '../../../ui/kit/TextField.tsx'
import { Checkbox, Switch } from '../../../ui/kit/Toggle.tsx'
import { messages } from '../i18n.ts'
import { ContractService, SubscriptionService, useInvalidateSubs } from '../queries.ts'
import { optionalDate, ruleText } from './common.ts'
import s from './forms.module.css'

interface Values {
  contractStart: string
  contractEnd: string
  minTermMonths: string
  noticeValue: string
  noticeUnit: NoticeUnit
  noticeMonthEnd: boolean
  renewalMonths: string
  consumerRules: boolean
  reminderDays: string
  calendarReminder: boolean
}

const digits = (v: string, n: number) => v.replace(/\D/g, '').slice(0, n)

function valuesOf(tm: Terms | undefined, reminderDays: number, calendar: boolean): Values {
  return {
    contractStart: tm?.contractStart ?? '',
    contractEnd: tm?.contractEnd ?? '',
    minTermMonths: tm?.minTermMonths ? String(tm.minTermMonths) : '',
    noticeValue: tm?.noticeValue ? String(tm.noticeValue) : '',
    noticeUnit: tm?.noticeUnit || NoticeUnit.MONTHS,
    noticeMonthEnd: tm?.noticeMonthEnd ?? false,
    renewalMonths: String(tm?.renewalMonths ?? 0),
    consumerRules: tm?.consumerRules ?? true,
    reminderDays: String(reminderDays),
    calendarReminder: calendar,
  }
}

// «Условия расторжения»: the contract's dates, minimum term, notice and renewal (§309 Nr. 9 BGB
// for consumer contracts), read from a linked document or a mail when asked, and when to remind.
export function TermsForm({
  open,
  d,
  onClose,
}: {
  open: boolean
  d: GetSubscriptionResponse
  onClose: () => void
}) {
  const t = useT(messages)
  const x = d.subscription
  const errorText = useDescribeError()
  const invalidate = useInvalidateSubs()
  const setTerms = useMutation(ContractService.method.setSubscriptionTerms)
  const update = useMutation(SubscriptionService.method.updateSubscription)
  const extract = useMutation(ContractService.method.extractSubscriptionTerms)
  // What the extraction read: its source goes with the saved terms.
  const [read, setRead] = useState<{
    source?: TermsSource
    documentId?: string
    quote: string
  } | null>(null)
  const toRequest = (v: Values): MessageInitShape<typeof SetSubscriptionTermsRequestSchema> => ({
    id: x?.id ?? '',
    ...(optionalDate(v.contractStart) ? { contractStart: v.contractStart } : {}),
    ...(optionalDate(v.contractEnd) ? { contractEnd: v.contractEnd } : {}),
    minTermMonths: Number(v.minTermMonths) || 0,
    noticeValue: Number(v.noticeValue) || 0,
    ...(Number(v.noticeValue) > 0 ? { noticeUnit: v.noticeUnit } : {}),
    noticeMonthEnd: v.noticeMonthEnd,
    renewalMonths: Number(v.renewalMonths) || 0,
    consumerRules: v.consumerRules,
    ...(read?.source ? { source: read.source } : {}),
    ...(read?.documentId ? { documentId: read.documentId } : {}),
  })
  const form = useForm<Values>({
    defaultValues: valuesOf(x?.terms, x?.reminderDays ?? 14, x?.calendarReminder ?? false),
    resolver: protoResolver(SetSubscriptionTermsRequestSchema, toRequest),
  })
  // biome-ignore lint/correctness/useExhaustiveDependencies: a fresh form each time it opens.
  useEffect(() => {
    if (!open || !x) return
    setRead(null)
    form.reset(valuesOf(x.terms, x.reminderDays, x.calendarReminder))
  }, [open, x?.id, x?.updatedAt])
  const { errors, isSubmitting } = form.formState
  if (!x) return null
  const sources = [
    ...d.documents.map((doc) => ({
      key: `d:${doc.documentId}`,
      label: t('terms.fromDoc', { title: doc.title }),
      req: { documentId: doc.documentId },
    })),
    ...d.signals
      .filter((g) => g.emailId)
      .map((g) => ({
        key: `m:${g.emailId}`,
        label: t('terms.fromMail', { subject: g.subject || g.sender }),
        req: { emailId: g.emailId ?? '' },
      })),
  ]
  const runExtract = async (req: { documentId?: string; emailId?: string }) => {
    const res = await extract.mutateAsync({ id: x.id, ...req })
    const v = valuesOf(
      res.terms,
      Number(form.getValues('reminderDays')),
      form.getValues('calendarReminder'),
    )
    form.reset(v, { keepDefaultValues: true })
    setRead({
      ...(res.terms?.source ? { source: res.terms.source } : {}),
      ...(req.documentId ? { documentId: req.documentId } : {}),
      quote: res.quote,
    })
  }
  const save = form.handleSubmit(async (v) => {
    try {
      await setTerms.mutateAsync(toRequest(v))
      const days = Math.min(90, Number(v.reminderDays) || 0)
      if (days !== x.reminderDays || v.calendarReminder !== x.calendarReminder)
        await update.mutateAsync({
          id: x.id,
          reminderDays: days,
          calendarReminder: v.calendarReminder,
        })
      onClose()
    } catch (err) {
      if (!applyViolations(err, (name, e) => form.setError(name as keyof Values, e)))
        form.setError('root', { type: 'server', message: errorText(err) })
    } finally {
      void invalidate()
    }
  })
  const num = (
    name: 'minTermMonths' | 'renewalMonths' | 'noticeValue' | 'reminderDays',
    label: string,
    max: number,
  ) => (
    <Controller
      control={form.control}
      name={name}
      render={({ field }) => (
        <TextField
          label={label}
          inputMode="numeric"
          value={field.value}
          onChange={(v) => field.onChange(digits(v, max))}
          errorMessage={ruleText(t, errors[name]?.type)}
        />
      )}
    />
  )
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('ct.title')}
      icon="file"
      title={t('sec.terms')}
      onSubmit={() => save()}
      submitLabel={t('terms.save')}
      submitting={isSubmitting}
      error={
        (errors.root?.message || extract.isError) &&
        t('act.failed', { reason: errors.root?.message ?? errorText(extract.error) })
      }
      testId="subs-terms"
    >
      <p className="muted small">
        <strong>{t('terms.help.title')}.</strong> {t('terms.help.text')}
      </p>
      {sources.length > 0 && (
        <div className={s.extract}>
          <span className="muted small">{t('terms.extract')}</span>
          {sources.map((src) => (
            <Button
              key={src.key}
              size="sm"
              variant="ghost"
              data-testid="subs-extract"
              isDisabled={extract.isPending}
              onPress={() => void runExtract(src.req).catch(() => undefined)}
            >
              {src.label}
            </Button>
          ))}
        </div>
      )}
      {extract.isPending && <p className="muted small">{t('terms.extracting')}</p>}
      {read && (
        <div className="notice" data-testid="subs-suggestion">
          {read.quote ? `${t('terms.quote', { quote: read.quote })} ` : ''}
          {t('terms.review')}
        </div>
      )}
      <FormRow>
        <Controller
          control={form.control}
          name="contractStart"
          render={({ field }) => (
            <DatePicker
              label={t('terms.start')}
              optional
              value={field.value}
              onChange={field.onChange}
              errorMessage={ruleText(t, errors.contractStart?.type)}
            />
          )}
        />
        <Controller
          control={form.control}
          name="contractEnd"
          render={({ field }) => (
            <DatePicker
              label={t('terms.end')}
              optional
              value={field.value}
              onChange={field.onChange}
              errorMessage={ruleText(t, errors.contractEnd?.type)}
            />
          )}
        />
      </FormRow>
      <FormRow>
        {num('minTermMonths', t('terms.minTerm'), 3)}
        {num('renewalMonths', t('terms.renewal'), 2)}
      </FormRow>
      <FormRow>
        {num('noticeValue', t('terms.notice'), 3)}
        <Controller
          control={form.control}
          name="noticeUnit"
          render={({ field }) => (
            <Select
              label={t('terms.noticeUnit')}
              value={field.value}
              onChange={(v) => v !== null && field.onChange(v)}
              options={[
                { id: NoticeUnit.DAYS, label: t('terms.unit.days') },
                { id: NoticeUnit.WEEKS, label: t('terms.unit.weeks') },
                { id: NoticeUnit.MONTHS, label: t('terms.unit.months') },
              ]}
            />
          )}
        />
      </FormRow>
      <Controller
        control={form.control}
        name="noticeMonthEnd"
        render={({ field }) => (
          <Checkbox isSelected={field.value} onChange={field.onChange}>
            {t('terms.monthEnd')}
          </Checkbox>
        )}
      />
      <Controller
        control={form.control}
        name="consumerRules"
        render={({ field }) => (
          <Checkbox isSelected={field.value} onChange={field.onChange}>
            {t('terms.consumer')}
          </Checkbox>
        )}
      />
      <FormRow>
        {num('reminderDays', t('terms.reminder'), 2)}
        <Controller
          control={form.control}
          name="calendarReminder"
          render={({ field }) => (
            <Switch isSelected={field.value} onChange={field.onChange}>
              {t('terms.calendar')}
            </Switch>
          )}
        />
      </FormRow>
    </FormDrawer>
  )
}
