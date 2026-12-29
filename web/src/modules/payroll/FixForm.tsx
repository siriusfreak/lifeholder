import { useMutation } from '@connectrpc/connect-query'
import { Controller } from 'react-hook-form'
import {
  amountOf,
  decimalText,
  MoneyCtl,
  optionalAmount,
  TextCtl,
  useObligationForm,
  useRuleText,
} from '../../components/obligations/form.tsx'
import {
  FixPayslipRequestSchema,
  type Payslip,
} from '../../gen/lifeholder/payroll/v1/payroll_pb.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { MonthPicker } from '../../ui/kit/DatePicker.tsx'
import { FormDrawer, FormRow } from '../../ui/kit/FormDrawer.tsx'
import type { T } from './IncomePage.tsx'
import { monthName, PayrollService, useInvalidatePayroll } from './queries.ts'

// The owner's values for one of their payslips (?fix=<id>): a misread employer or month too (a
// manual fix then counts for its month and wins over every other reading of it), checked by
// FixPayslipRequest's protovalidate rules. Gross and net are required; an amount left empty stays
// unprinted.

interface FixValues {
  employer: string
  period: string
  gross: string
  taxGross: string
  lohnsteuer: string
  soli: string
  kirchensteuer: string
  net: string
  payout: string
}

export function FixForm({ t, p, onClose }: { t: T; p: Payslip | undefined; onClose: () => void }) {
  const { locale } = useLocale()
  const invalidate = useInvalidatePayroll()
  const fix = useMutation(PayrollService.method.fixPayslip)
  const rule = useRuleText()
  const text = (v: string | undefined) => decimalText(v, locale)
  const f = useObligationForm({
    open: p !== undefined,
    deps: [p?.id],
    initial: (): FixValues => ({
      employer: p?.employer ?? '',
      period: p?.period ?? '',
      gross: text(p?.gross?.amount),
      taxGross: text(p?.taxGross?.amount),
      lohnsteuer: text(p?.lohnsteuer?.amount),
      soli: text(p?.soli?.amount),
      kirchensteuer: text(p?.kirchensteuer?.amount),
      net: text(p?.net?.amount),
      payout: text(p?.payout?.amount),
    }),
    schema: FixPayslipRequestSchema,
    toRequest: (v: FixValues) => ({
      id: p?.id ?? '',
      ...(v.employer.trim() !== '' && v.employer.trim() !== p?.employer
        ? { employer: v.employer.trim() }
        : {}),
      ...(v.period !== p?.period ? { period: v.period } : {}),
      gross: amountOf(v.gross),
      taxGross: optionalAmount(v.taxGross),
      lohnsteuer: optionalAmount(v.lohnsteuer),
      soli: optionalAmount(v.soli),
      kirchensteuer: optionalAmount(v.kirchensteuer),
      net: amountOf(v.net),
      payout: optionalAmount(v.payout),
    }),
    send: async (req) => {
      await fix.mutateAsync(req)
      await invalidate()
    },
    onDone: onClose,
  })
  const { control } = f.form
  const err = f.errors
  return (
    <FormDrawer
      open={p !== undefined}
      onClose={onClose}
      kind={t('drawer.kind')}
      icon="wallet"
      title={p ? `${t('wage.fixTitle')} · ${monthName(p.period, locale)}` : t('wage.fixTitle')}
      onSubmit={f.save}
      submitting={f.submitting}
      submitLabel={t('wage.fixSave')}
      error={f.error}
      testId="payslip-fix"
    >
      <FormRow>
        <TextCtl
          control={control}
          errors={err}
          name="employer"
          label={t('wage.f.employer')}
          maxLength={200}
        />
        <Controller
          control={control}
          name="period"
          render={({ field }) => (
            <MonthPicker
              label={t('wage.f.period')}
              value={field.value}
              onChange={field.onChange}
              errorMessage={rule(err.period?.type)}
            />
          )}
        />
      </FormRow>
      <FormRow>
        <MoneyCtl control={control} errors={err} name="gross" label={t('wage.f.gross')} />
        <MoneyCtl
          control={control}
          errors={err}
          name="taxGross"
          label={t('wage.f.tax_gross')}
          optional
        />
      </FormRow>
      <FormRow>
        <MoneyCtl
          control={control}
          errors={err}
          name="lohnsteuer"
          label={t('wage.f.lohnsteuer')}
          optional
        />
        <MoneyCtl control={control} errors={err} name="soli" label={t('wage.f.soli')} optional />
        <MoneyCtl
          control={control}
          errors={err}
          name="kirchensteuer"
          label={t('wage.f.kirchensteuer')}
          optional
        />
      </FormRow>
      <FormRow>
        <MoneyCtl control={control} errors={err} name="net" label={t('wage.f.net')} />
        <MoneyCtl
          control={control}
          errors={err}
          name="payout"
          label={t('wage.f.payout')}
          optional
        />
      </FormRow>
    </FormDrawer>
  )
}
