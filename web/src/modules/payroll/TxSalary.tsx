import { useQuery } from '@connectrpc/connect-query'
import { Link } from 'react-router'
import { links } from '../../app/links.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { messages } from './i18n.ts'
import s from './income.module.css'
import { amt, monthName, PayrollService, salaryName } from './queries.ts'
import { SalaryChip } from './SalaryParts.tsx'

// «Зарплата» in the transaction drawer (Деньги): which payslip this credit pays out, as the viewer
// may see it (a private payslip or account shows nothing to the spouse), on lifeholder.payroll.v1.
export function TxSalary({ txId }: { txId: string }) {
  const t = useT(messages)
  const { fmt, locale } = useLocale()
  const q = useQuery(PayrollService.method.getTransactionSalary, { id: txId })
  const list = q.data?.items ?? []
  if (list.length === 0) return null
  return (
    <div className={s.txSalary}>
      <h4 className={s.sub}>{t('salary.drawer')}</h4>
      {list.map((m) => (
        <div key={`${m.payslipId ?? m.transactionId}`} className={s.col} data-testid="tx-salary">
          {salaryName(m.status) === 'extra' ? (
            <p className={s.muted}>{t('salary.drawerExtra', { employer: m.employer })}</p>
          ) : (
            <>
              <p className={s.muted}>
                {t('salary.drawerPayslip', {
                  month: monthName(m.period, locale),
                  employer: m.employer,
                })}
              </p>
              <div className={s.row}>
                <span>{t('salary.drawerExpected')}</span>
                <span>{m.expected ? fmt.money(amt(m.expected)) : '—'}</span>
              </div>
            </>
          )}
          <div className={s.row}>
            <span className={s.title}>
              <SalaryChip t={t} m={m} />
              {m.bonus && salaryName(m.status) !== 'extra' && (
                <Chip tone="info">{t('salary.bonus')}</Chip>
              )}
            </span>
            {salaryName(m.status) === 'differs' && m.difference && (
              <span>{t('salary.diff', { amount: fmt.money(amt(m.difference)) })}</span>
            )}
          </div>
          {m.payslipId && (
            <Link
              to={links.record('payslip', m.payslipId, { params: { year: m.period.slice(0, 4) } })}
              data-testid="tx-salary-doc"
            >
              {t('salary.drawerOpen')}
            </Link>
          )}
        </div>
      ))}
    </div>
  )
}
