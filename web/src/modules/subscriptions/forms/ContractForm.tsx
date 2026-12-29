import type { MessageInitShape } from '@bufbuild/protobuf'
import { useMutation } from '@connectrpc/connect-query'
import { useEffect } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { applyViolations } from '../../../api/violations.ts'
import {
  type Subscription,
  UpdateSubscriptionRequestSchema,
} from '../../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useT } from '../../../i18n/I18nProvider.tsx'
import { FormDrawer, FormRow } from '../../../ui/kit/FormDrawer.tsx'
import { protoResolver } from '../../../ui/kit/protoForm.ts'
import { TextField } from '../../../ui/kit/TextField.tsx'
import { Checkbox } from '../../../ui/kit/Toggle.tsx'
import { messages } from '../i18n.ts'
import { SubscriptionService, useInvalidateSubs } from '../queries.ts'
import { ruleText } from './common.ts'

interface Values {
  contractNumber: string
  customerNumber: string
  providerAddress: string
  contract: boolean
}

// «Данные договора»: the numbers and the company's address a Kündigung letter needs, and the mark
// that keeps it in «Договоры».
export function ContractForm({
  open,
  s: x,
  onClose,
}: {
  open: boolean
  s: Subscription
  onClose: () => void
}) {
  const t = useT(messages)
  const errorText = useDescribeError()
  const invalidate = useInvalidateSubs()
  const update = useMutation(SubscriptionService.method.updateSubscription)
  const initial = (): Values => ({
    contractNumber: x.contractNumber ?? '',
    customerNumber: x.customerNumber ?? '',
    providerAddress: x.providerAddress ?? '',
    contract: x.contract,
  })
  const toRequest = (v: Values): MessageInitShape<typeof UpdateSubscriptionRequestSchema> => ({
    id: x.id,
    contractNumber: v.contractNumber.trim(),
    customerNumber: v.customerNumber.trim(),
    providerAddress: v.providerAddress.trim(),
    ...(v.contract !== x.contract ? { contract: v.contract } : {}),
  })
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
    try {
      await update.mutateAsync(toRequest(v))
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
      kind={t('ct.title')}
      icon="file"
      title={t('ct.open')}
      onSubmit={() => save()}
      submitLabel={t('ct.save')}
      submitting={isSubmitting}
      error={errors.root?.message && t('act.failed', { reason: errors.root.message })}
      testId="subs-contract-form"
    >
      <FormRow>
        <Controller
          control={form.control}
          name="contractNumber"
          render={({ field }) => (
            <TextField
              label={t('ct.number')}
              optional
              maxLength={60}
              value={field.value}
              onChange={field.onChange}
              errorMessage={ruleText(t, errors.contractNumber?.type)}
            />
          )}
        />
        <Controller
          control={form.control}
          name="customerNumber"
          render={({ field }) => (
            <TextField
              label={t('ct.customer')}
              optional
              maxLength={60}
              value={field.value}
              onChange={field.onChange}
              errorMessage={ruleText(t, errors.customerNumber?.type)}
            />
          )}
        />
      </FormRow>
      <Controller
        control={form.control}
        name="providerAddress"
        render={({ field }) => (
          <TextField
            label={t('ct.address')}
            optional
            multiline
            rows={3}
            maxLength={400}
            placeholder={t('ct.addressHint')}
            value={field.value}
            onChange={field.onChange}
            errorMessage={ruleText(t, errors.providerAddress?.type)}
          />
        )}
      />
      <Controller
        control={form.control}
        name="contract"
        render={({ field }) => (
          <Checkbox isSelected={field.value} onChange={field.onChange}>
            {t('ct.mark')}
          </Checkbox>
        )}
      />
    </FormDrawer>
  )
}
