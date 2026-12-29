import { useQuery } from '@connectrpc/connect-query'
import { keepPreviousData } from '@tanstack/react-query'
import { Link } from 'react-router'
import { useScope } from '../../../app/scope.tsx'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { shellMessages } from '../../../i18n/shell.ts'
import { Amount } from '../../../ui/kit/Amount.tsx'
import { type Kpi, KpiStrip } from '../../../ui/kit/KpiStrip.tsx'
import { type PeriodValue, periodLabel } from '../../../ui/period.ts'
import type { TxFilters } from '../financeApi.ts'
import { messages } from '../i18n.ts'
import { moneyHref } from '../links.ts'
import { useReviewCount } from '../navCount.ts'
import { AccountService, amountOf, summaryInput } from '../queries.ts'
import { txMessages } from '../txMessages.ts'

// The KPI strip over the list (money/money-transactions.html .kpis): spending, income and net of
// the period narrowed by the same filters as the table (GetSummary takes them), and «На проверке»,
// the whole queue whatever the filters, with a link to work through it: the tab's badge, so the
// strip, the tab, the sidebar and the queue's «Все» show one number (review/queueSources.ts).
export function TxKpis({
  filters,
  period,
  filtered,
}: {
  filters: TxFilters
  period: PeriodValue
  filtered: boolean
}) {
  const t = useT(txMessages)
  const tm = useT(messages)
  const ts = useT(shellMessages)
  const { locale } = useLocale()
  const { scope } = useScope()
  const q = useQuery(AccountService.method.getSummary, summaryInput(scope, filters), {
    placeholderData: keepPreviousData,
  })
  const s = q.data
  const review = useReviewCount()
  const dash = '—'
  const label = periodLabel(period, locale, ts('ui.period.all'))
  const money = (
    m: { amount?: { amount: string; currency: string } | undefined },
    sign = false,
  ) => {
    const a = amountOf(m)
    return <Amount value={a.amount} currency={a.currency} sign={sign ? 'always' : 'auto'} />
  }
  const items: Kpi[] = [
    {
      id: 'expenses',
      label: `${t('kpi.expenses')} · ${label}`,
      value: s ? money({ amount: s.expenses }) : dash,
      sub: s ? t('kpi.expensesSub', { n: s.transactions }) : undefined,
    },
    {
      id: 'income',
      label: t('kpi.income'),
      value: s ? money({ amount: s.income }, true) : dash,
      sub: s ? t('kpi.incomeSub', { n: s.taxRelevant }) : undefined,
    },
    {
      id: 'net',
      label: t('kpi.net'),
      value: s ? money({ amount: s.net }, true) : dash,
      sub: (
        <span data-testid="kpi-period">
          {filtered ? tm('kpi.filtered', { period: label }) : label}
        </span>
      ),
    },
    {
      id: 'review',
      label: t('kpi.review'),
      value: <span data-testid="kpi-review">{review ?? dash}</span>,
      sub: <Link to={moneyHref({ tab: 'review' }, scope)}>{t('kpi.reviewLink')}</Link>,
      ...(review ? { tone: 'warn' as const } : {}),
    },
  ]
  return (
    <div data-testid="money-kpis">
      <KpiStrip items={items} label={t('kpi.label')} />
    </div>
  )
}
