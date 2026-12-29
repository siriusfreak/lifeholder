import { useMutation } from '@connectrpc/connect-query'
import { useId } from 'react'
import { Link } from 'react-router'
import { links } from '../../app/links.ts'
import type { SalaryMatch } from '../../gen/lifeholder/payroll/v1/payroll_pb.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip, type ChipTone } from '../../ui/kit/Chip.tsx'
import type { T } from './IncomePage.tsx'
import s from './income.module.css'
import {
  amt,
  monthName,
  PayrollService,
  SalaryAction,
  type SalaryName,
  salaryName,
  salaryProblem,
  useInvalidatePayroll,
} from './queries.ts'

// Payslip ↔ salary credit (payroll matcher): the status chip, the credit in a payslip's drawer with
// the owner's decision, and the employer's one-off payments no payslip explains.

const TONE: Record<SalaryName, ChipTone> = {
  matched: 'ok',
  differs: 'warn',
  missing: 'danger',
  pending: 'neutral',
  no_data: 'neutral',
  no_payout: 'neutral',
  superseded: 'neutral',
  dismissed: 'neutral',
  extra: 'info',
}

export function SalaryChip({ t, m }: { t: T; m: SalaryMatch }) {
  const name = salaryName(m.status)
  return (
    <span data-testid={`salary-${name}`}>
      <Chip tone={TONE[name]}>{t(`salary.status.${name}`)}</Chip>
    </span>
  )
}

// The salary credit of one payslip: its status, what arrived and when (the booking opens in Деньги),
// the difference; the owner says «всё верно» for a difference or a missing credit, or goes back to
// the matcher after deciding by hand.
export function SalaryPanel({ t, m, mine }: { t: T; m: SalaryMatch | undefined; mine: boolean }) {
  const { fmt } = useLocale()
  const invalidate = useInvalidatePayroll()
  const decide = useMutation(PayrollService.method.setPayslipSalary)
  if (!m) return <p className={s.muted}>{t('salary.none')}</p>
  const problem = salaryProblem(m.status)
  const received =
    m.received && m.bookingDate
      ? t('salary.received', { amount: fmt.money(amt(m.received)), date: fmt.date(m.bookingDate) })
      : undefined
  return (
    <div className={s.col} data-testid="salary-cell">
      <span className={s.title}>
        <SalaryChip t={t} m={m} />
        {m.bonus && <Chip tone="info">{t('salary.bonus')}</Chip>}
        {m.manual && <span className={s.muted}>{t('salary.manual')}</span>}
      </span>
      <dl className={s.kv}>
        <div className={s.kvRow}>
          <dt>{t('salary.drawerExpected')}</dt>
          <dd>{m.expected ? <Amount value={amt(m.expected)} tone="none" /> : '—'}</dd>
        </div>
        {received && (
          <div className={s.kvRow}>
            <dt>{t('salary.arrived')}</dt>
            <dd>
              {m.transactionId ? (
                <Link to={links.record('transaction', m.transactionId)} data-testid="salary-tx">
                  {received}
                </Link>
              ) : (
                received
              )}
            </dd>
          </div>
        )}
        {salaryName(m.status) === 'differs' && m.difference && (
          <div className={s.kvRow}>
            <dt>{t('salary.difference')}</dt>
            <dd>{t('salary.diff', { amount: fmt.money(amt(m.difference)) })}</dd>
          </div>
        )}
      </dl>
      {mine && m.payslipId && (problem || m.manual) && (
        <Button
          size="sm"
          variant={problem ? 'pri' : 'ghost'}
          isDisabled={decide.isPending}
          onPress={() =>
            decide.mutate(
              {
                id: m.payslipId ?? '',
                action: problem ? SalaryAction.DISMISS : SalaryAction.AUTO,
              },
              { onSettled: () => void invalidate() },
            )
          }
          data-testid={problem ? 'salary-ok' : 'salary-auto'}
        >
          {problem ? t('salary.ok') : t('salary.auto')}
        </Button>
      )}
    </div>
  )
}

// Employer credits no payslip explains (bonus, Nachzahlung), only the owner's.
export function SalaryExtras({ t, list }: { t: T; list: readonly SalaryMatch[] }) {
  const { fmt, locale } = useLocale()
  const id = useId()
  const extras = list.filter((m) => salaryName(m.status) === 'extra')
  if (extras.length === 0) return null
  return (
    <section className={s.card} aria-labelledby={id} data-testid="salary-extras">
      <h2 id={id} className={s.h}>
        {t('salary.extras')}
      </h2>
      <p className={s.muted}>{t('salary.extrasHint')}</p>
      <ul className={s.rows}>
        {extras.map((m) => (
          <li key={`${m.transactionId}`} className={s.row} data-testid="salary-extra">
            <span>
              {monthName(m.period, locale)} · {m.employer}
            </span>
            {m.transactionId ? (
              <Link to={links.record('transaction', m.transactionId)}>
                {fmt.money(amt(m.received))}
                {m.bookingDate ? `, ${fmt.date(m.bookingDate)}` : ''}
              </Link>
            ) : (
              fmt.money(amt(m.received))
            )}
          </li>
        ))}
      </ul>
    </section>
  )
}
