import { useMutation } from '@connectrpc/connect-query'
import { useEffect } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { applyViolations } from '../../../api/violations.ts'
import {
  ConfirmCancellationRequestSchema,
  MarkCancellationSentRequestSchema,
} from '../../../gen/lifeholder/subscriptions/v1/contracts_pb.ts'
import {
  CancelVia,
  type Subscription,
} from '../../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useT } from '../../../i18n/I18nProvider.tsx'
import { DatePicker } from '../../../ui/kit/DatePicker.tsx'
import { FormDrawer, FormRow } from '../../../ui/kit/FormDrawer.tsx'
import { protoResolver } from '../../../ui/kit/protoForm.ts'
import { Select } from '../../../ui/kit/Select.tsx'
import { messages } from '../i18n.ts'
import { ContractService, displayName, todayIso, useInvalidateSubs } from '../queries.ts'
import { optionalDate, ruleText } from './common.ts'

const VIAS = [
  [CancelVia.LETTER, 'letter'],
  [CancelVia.EMAIL, 'email'],
  [CancelVia.BUTTON, 'button'],
  [CancelVia.FAX, 'fax'],
  [CancelVia.OTHER, 'other'],
] as const

interface Values {
  on: string
  via: CancelVia
  effective: string
}

// The Kündigung as a task in two steps: «отправлена» (when and how; the end is computed from the
// terms unless given) and «подтверждена» (the company's confirmation and the end it names).
export function CancellationForm({
  open,
  mode,
  s: x,
  onClose,
}: {
  open: boolean
  mode: 'sent' | 'confirm'
  s: Subscription
  onClose: () => void
}) {
  const t = useT(messages)
  const errorText = useDescribeError()
  const invalidate = useInvalidateSubs()
  const sent = useMutation(ContractService.method.markCancellationSent)
  const confirm = useMutation(ContractService.method.confirmCancellation)
  const sentRequest = (v: Values) => ({
    id: x.id,
    sentOn: v.on,
    via: v.via,
    ...(optionalDate(v.effective) ? { effective: v.effective } : {}),
  })
  const confirmRequest = (v: Values) => ({
    id: x.id,
    confirmedOn: v.on,
    ...(optionalDate(v.effective) ? { effective: v.effective } : {}),
  })
  const form = useForm<Values>({
    defaultValues: { on: todayIso(), via: CancelVia.LETTER, effective: '' },
    resolver:
      mode === 'sent'
        ? protoResolver(MarkCancellationSentRequestSchema, sentRequest, {
            field: (p) =>
              p === 'sentOn' ? 'on' : p === 'via' || p === 'effective' ? p : undefined,
          })
        : protoResolver(ConfirmCancellationRequestSchema, confirmRequest, {
            field: (p) => (p === 'confirmedOn' ? 'on' : p === 'effective' ? p : undefined),
          }),
  })
  // biome-ignore lint/correctness/useExhaustiveDependencies: a fresh form each time it opens.
  useEffect(() => {
    if (open)
      form.reset({
        on: todayIso(),
        via: CancelVia.LETTER,
        effective: mode === 'confirm' ? (x.cancellation?.effective ?? '') : '',
      })
  }, [open, mode, x.id])
  const { errors, isSubmitting } = form.formState
  const save = form.handleSubmit(async (v) => {
    try {
      if (mode === 'sent') await sent.mutateAsync(sentRequest(v))
      else await confirm.mutateAsync(confirmRequest(v))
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
      kind={t('ct.k.title')}
      icon="file"
      title={mode === 'sent' ? t('ct.k.markSent') : t('ct.k.confirm')}
      onSubmit={() => save()}
      submitLabel={mode === 'sent' ? t('ct.k.markSent') : t('ct.k.confirm')}
      submitting={isSubmitting}
      error={errors.root?.message && t('act.failed', { reason: errors.root.message })}
      testId={mode === 'sent' ? 'subs-mark-sent' : 'subs-confirm-cancellation'}
    >
      <p className="muted small">{displayName(x)}</p>
      <FormRow>
        <Controller
          control={form.control}
          name="on"
          render={({ field }) => (
            <DatePicker
              label={mode === 'sent' ? t('ct.k.sentOn') : t('ct.k.confirmedOn')}
              value={field.value}
              onChange={field.onChange}
              max={todayIso()}
              errorMessage={ruleText(t, errors.on?.type)}
            />
          )}
        />
        {mode === 'sent' && (
          <Controller
            control={form.control}
            name="via"
            render={({ field }) => (
              <Select
                label={t('ct.k.via')}
                value={field.value}
                onChange={(v) => v !== null && field.onChange(v)}
                options={VIAS.map(([id, name]) => ({ id, label: t(`ct.via.${name}`) }))}
              />
            )}
          />
        )}
      </FormRow>
      <Controller
        control={form.control}
        name="effective"
        render={({ field }) => (
          <DatePicker
            label={mode === 'sent' ? t('ct.k.endExpected') : t('ct.k.endConfirmed')}
            optional
            value={field.value}
            onChange={field.onChange}
            errorMessage={ruleText(t, errors.effective?.type)}
          />
        )}
      />
    </FormDrawer>
  )
}
