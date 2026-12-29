import type { UseQueryResult } from '@tanstack/react-query'
import { useMemo } from 'react'
import { listScope } from '../../api/listScope.ts'
import { useScope } from '../../app/scope.tsx'
import {
  type BrokerEvent,
  EventKind,
  type GetInvestYearsResponse,
} from '../../gen/lifeholder/invest/v1/invest_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { EmptyState, ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordList } from '../../ui/kit/RecordTracker.tsx'
import { brokerText } from './EventsView.tsx'
import { messages } from './i18n.ts'
import s from './invest.module.css'
import { amt, eventKindName, num, sumMoney, useAllBrokerEvents } from './queries.ts'
import { YearsView } from './YearsView.tsx'

// The kinds a payout is made of: the dividend or interest, and the foreign tax withheld from it.
const PAYOUT = new Set<EventKind>([EventKind.DIVIDEND, EventKind.INTEREST, EventKind.WITHHOLDING])

// «Дивиденды» (PLAN §2.3 template 8, a report): the year's dividends and interest with the foreign
// tax withheld, by security, as a list (a card per payout on a phone; a row opens the event under
// «Операции»), and «По годам» under it — every year since the first transaction with its totals; a
// year opens its taxes.
export function DividendsView({
  year,
  years,
  onOpenYear,
  onOpenEvent,
}: {
  year: number
  years: UseQueryResult<GetInvestYearsResponse>
  onOpenYear: (year: number) => void
  onOpenEvent: (id: string) => void
}) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const { scope } = useScope()
  const q = useAllBrokerEvents({ scope: listScope[scope], year })
  const rows = useMemo(() => (q.data ?? []).filter((e) => PAYOUT.has(e.kind)), [q.data])
  const total = (k: EventKind) =>
    sumMoney(rows.filter((e) => e.kind === k).map((e) => amt(e.amountEur)))
  return (
    <div className={s.col}>
      <RecordList<BrokerEvent>
        label={t('tab.dividends')}
        testId="dividends-list"
        rowTestId="dividend-row"
        rows={rows}
        rowKey={(e) => e.id}
        rowName={(e) => `${fmt.date(e.tradeDate)} ${e.instrument?.name ?? ''}`}
        titleLabel={t('positions.instrument')}
        title={(e) => (
          <span className={s.title}>
            {e.instrument?.name || e.instrument?.isin || brokerText(e.description) || '—'}
            <Chip>{t(`event.${eventKindName(e.kind)}`)}</Chip>
            {!e.isMine && <Chip>{t('owner.partner')}</Chip>}
          </span>
        )}
        sub={(e) => (
          <span>
            {fmt.date(e.tradeDate)}
            {e.instrument && ` · ${e.instrument.isin}`}
            {num(e.taxEur) !== 0 &&
              ` · ${t('dividends.tax', { amount: fmt.money(amt(e.taxEur)) })}`}
          </span>
        )}
        columns={[
          {
            id: 'amount',
            label: t('events.amount'),
            align: 'end',
            width: 'md',
            render: (e) => <Amount value={amt(e.amountEur)} />,
          },
        ]}
        onOpen={onOpenEvent}
        {...(q.isPending
          ? { status: <Skeleton rows={4} label={t('events.loading')} /> }
          : q.isError
            ? { status: <ErrorState error={q.error} onRetry={() => void q.refetch()} /> }
            : rows.length === 0
              ? {
                  status: (
                    <EmptyState
                      title={t('tab.dividends')}
                      message={t('dividends.empty', { year })}
                      inline
                    />
                  ),
                }
              : {})}
        foot={
          rows.length > 0 ? (
            <span className={s.muted} data-testid="dividends-total">
              {t('dividends.total', {
                dividends: fmt.money(total(EventKind.DIVIDEND)),
                interest: fmt.money(total(EventKind.INTEREST)),
                withheld: fmt.money(total(EventKind.WITHHOLDING)),
              })}
            </span>
          ) : undefined
        }
      />
      <YearsView years={years} selected={year} onOpen={onOpenYear} />
    </div>
  )
}
