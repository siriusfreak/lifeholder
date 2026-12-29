import type { UseQueryResult } from '@tanstack/react-query'
import type { GetInvestSummaryResponse } from '../../gen/lifeholder/invest/v1/invest_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { type Kpi, KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { messages } from './i18n.ts'
import { amt, BROKER_SHORT, brokerName, num } from './queries.ts'

// The figures of the page's year: value, dividends, realized result, Sparer-Pauschbetrag. A past
// year's value is what was held on its 31 December (the server never sends today's value for it);
// without year-end prices that is the cost basis, labelled as such.
export function Kpis({ summary }: { summary: UseQueryResult<GetInvestSummaryResponse> }) {
  const t = useT(messages)
  const { fmt } = useLocale()
  if (summary.isPending) {
    return (
      <div data-testid="invest-kpis-loading">
        <Skeleton rows={1} label={t('kpi.loading')} />
      </div>
    )
  }
  if (summary.isError) {
    return (
      <div data-testid="invest-kpis-error">
        <ErrorState error={summary.error} onRetry={() => void summary.refetch()} />
      </div>
    )
  }
  const s = summary.data
  const money = (v: string) => fmt.money(v)
  // Two accounts at one broker are listed apart; the total counts each once.
  const held = s.byAccount.filter((a) => a.positions > 0)
  const byBroker =
    held.length > s.byBroker.length
      ? held.map((a) => `${a.account?.label ?? ''} ${money(amt(a.valueEur))}`).join(' · ')
      : s.byBroker
          .map((b) => `${BROKER_SHORT[brokerName(b.broker)]} ${money(amt(b.valueEur))}`)
          .join(' · ')
  const loss = s.stockLosses[0]
  const realized = amt(s.realizedEur)
  const realizedNeg = realized.startsWith('-')
  const ordered = num(s.exemptionOrdered)
  const allowance = num(s.exemptionAllowance)
  let exemptionHint = t('kpi.exemptionNone')
  if (ordered > allowance) exemptionHint = t('kpi.exemptionOver')
  else if (ordered > 0 && ordered < allowance)
    exemptionHint = t('kpi.exemptionRest', { amount: money(String(allowance - ordered)) })
  else if (ordered > 0) exemptionHint = t('kpi.exemptionFull')
  const yearEnd = s.yearEnd
  const allAtCost = yearEnd && s.positions > 0 && s.valuedAtCost === s.positions
  let valueLabel = t('kpi.value')
  if (allAtCost) valueLabel = t('kpi.costYearEnd', { year: s.year })
  else if (yearEnd) valueLabel = t('kpi.valueYearEnd', { year: s.year })
  let valueSub: string = byBroker || t(yearEnd ? 'kpi.noPositionsYearEnd' : 'kpi.noPositions')
  if (allAtCost) valueSub = t('kpi.noYearEndPrices')
  else if (s.valuedAtCost > 0)
    valueSub += ` · ${t(yearEnd ? 'kpi.atCostYearEnd' : 'kpi.atCost', { n: s.valuedAtCost })}`
  const items: Kpi[] = [
    {
      id: 'value',
      testId: 'kpi-value',
      label: <span data-testid="kpi-value-label">{valueLabel}</span>,
      value: money(amt(s.valueEur)),
      sub: <span data-testid="kpi-value-split">{valueSub}</span>,
    },
    {
      id: 'dividends',
      testId: 'kpi-dividends',
      label: t('kpi.dividends', { year: s.year }),
      value: money(amt(s.dividendsEur)),
      sub: t('kpi.withholding', {
        paid: money(amt(s.foreignTaxPaid)),
        credit: money(amt(s.foreignTaxCreditable)),
      }),
    },
    {
      id: 'realized',
      testId: 'kpi-realized',
      label: t('kpi.realized', { year: s.year }),
      value: `${realizedNeg ? '' : '+'}${money(realized)}`,
      tone: realizedNeg ? 'danger' : 'positive',
      sub: loss
        ? t('kpi.stockLoss', {
            broker: BROKER_SHORT[brokerName(loss.broker)],
            amount: money(`-${amt(loss.amount)}`),
          })
        : t('kpi.noStockLoss'),
    },
    {
      id: 'exemption',
      testId: 'kpi-exemption',
      label: t('kpi.exemption', { year: s.year }),
      value: `${fmt.amount(num(s.exemptionUsed), 0)} / ${money(amt(s.exemptionAllowance))}`,
      sub: exemptionHint,
    },
  ]
  return (
    <div data-testid="invest-kpis">
      <KpiStrip label={t('kpi.label')} items={items} />
    </div>
  )
}
