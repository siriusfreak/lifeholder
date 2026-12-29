import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useState } from 'react'
import { Link } from 'react-router'
import type {
  Envelope,
  GetBudgetOverviewResponse,
} from '../../gen/lifeholder/budget/v1/budget_pb.ts'
import { TransactionService } from '../../gen/lifeholder/finance/v1/transactions_pb.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button, ButtonLink } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { ConfirmDialog, question } from '../../ui/kit/Dialog.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordDrawer, type RecordTab } from '../../ui/kit/RecordDrawer.tsx'
import { bookingPeriod, moneyHref } from '../money/links.ts'
import type { T } from './BudgetPage.tsx'
import s from './budget.module.css'
import { Bar } from './Envelopes.tsx'
import {
  amt,
  BudgetService,
  levelTone,
  num,
  sourceName,
  sourceScope,
  useInvalidateBudget,
} from './queries.ts'

type Tab = 'tx' | 'details'
const TX_PAGE = 50

// One envelope (?env=<id>): its limit, spending and what is left in the head, then its bookings in
// the period (each opens in Деньги) and its details; «Изменить» opens the plan's form, «Удалить»
// asks first. J/K move through the envelopes.
export function EnvelopeDrawer({
  t,
  o,
  name,
  id,
  onMove,
  onClose,
  onEdit,
}: {
  t: T
  o: GetBudgetOverviewResponse
  name: (key: string) => string
  id: string | null
  onMove: (id: string) => void
  onClose: () => void
  onEdit: (e: Envelope) => void
}) {
  const { fmt } = useLocale()
  const [tab, setTab] = useState<Tab>('tx')
  const [deleting, setDeleting] = useState(false)
  const invalidate = useInvalidateBudget()
  const remove = useMutation(BudgetService.method.deleteBudgetEnvelope)
  const ids = o.envelopes.map((e) => e.id)
  const index = id ? ids.indexOf(id) : -1
  const e = index >= 0 ? o.envelopes[index] : undefined
  const prev = index > 0 ? ids[index - 1] : undefined
  const next = index >= 0 ? ids[index + 1] : undefined
  const common = {
    open: id !== null,
    onClose,
    kind: t('env.kind'),
    icon: 'pie' as const,
    testId: 'budget-env-drawer',
    nav: {
      onPrev: prev ? () => onMove(prev) : undefined,
      onNext: next ? () => onMove(next) : undefined,
      ...(index >= 0 ? { index, total: ids.length } : {}),
    },
  }
  if (!e) return <RecordDrawer {...common} status={<Skeleton rows={3} label={t('loading')} />} />
  const label = name(e.categoryKey)
  const editable = e.isShared || e.isMine
  const tabs: RecordTab<Tab>[] = [
    { id: 'tx', label: t('env.tab.tx'), render: () => <Bookings t={t} o={o} e={e} /> },
    {
      id: 'details',
      label: t('env.tab.details'),
      render: () => (
        <dl className={s.kv}>
          <dt>{t('env.limit')}</dt>
          <dd>
            <Amount value={amt(e.amount)} tone="none" />
          </dd>
          {num(e.carry) !== 0 && (
            <>
              <dt>{t('env.carryLabel')}</dt>
              <dd>
                <Amount value={amt(e.carry)} sign="always" />
              </dd>
            </>
          )}
          <dt>{t('env.counts')}</dt>
          <dd>{t(`env.source.${sourceName(e.source)}`)}</dd>
          <dt>{t('env.rollover')}</dt>
          <dd>{e.rollover ? '✓' : '—'}</dd>
          <dt>{t('env.scope')}</dt>
          <dd>{e.isShared ? t('env.shared') : t('env.private')}</dd>
        </dl>
      ),
    },
  ]
  return (
    <>
      <RecordDrawer<Tab>
        {...common}
        title={label}
        amount={
          <span className={s.drawerAmount}>
            <Amount value={amt(e.spent)} size="lg" tone="none" />
            <span className={s.muted}>{t('env.ofLimit', { limit: fmt.money(amt(e.limit)) })}</span>
          </span>
        }
        meta={
          <>
            <Chip tone={levelTone(e.level)}>{e.percent} %</Chip>
            <Chip tone={e.isShared ? 'info' : 'private'}>
              {e.isShared ? t('env.shared') : t('env.private')}
            </Chip>
            {num(e.remaining) < 0 ? (
              <Chip tone="danger">
                {t('env.over', { amount: fmt.money((-num(e.remaining)).toFixed(2)) })}
              </Chip>
            ) : (
              <Chip tone="ok">{t('env.left', { amount: fmt.money(amt(e.remaining)) })}</Chip>
            )}
          </>
        }
        byline={<Bar percent={e.percent} level={e.level} label={label} />}
        {...(editable ? {} : { notice: <p className={s.muted}>{t('env.readOnly')}</p> })}
        tabs={tabs}
        tab={tab}
        onTabChange={setTab}
        {...(editable && {
          footer: (
            <div className={s.drawerFoot}>
              <Button
                variant="danger-soft"
                onPress={() => setDeleting(true)}
                data-testid="budget-envelope-delete"
              >
                {t('env.delete')}
              </Button>
              <Button variant="pri" onPress={() => onEdit(e)} data-testid="budget-env-edit">
                {t('env.edit')}
              </Button>
            </div>
          ),
        })}
      />
      <ConfirmDialog
        {...question(t('env.confirmDelete', { name: label }))}
        icon={<Icon name="trash" />}
        isOpen={deleting}
        onOpenChange={setDeleting}
        onConfirm={async () => {
          await remove.mutateAsync({ id: e.id })
          onClose()
          await invalidate()
        }}
      />
    </>
  )
}

// The category's bookings in the period, on the accounts the envelope counts; each opens in
// Деньги (?open=transaction:<id>).
function Bookings({ t, o, e }: { t: T; o: GetBudgetOverviewResponse; e: Envelope }) {
  const { fmt } = useLocale()
  const p = o.period
  const q = useQuery(TransactionService.method.listTransactions, {
    scope: sourceScope(e.source),
    from: p?.start ?? '',
    to: p?.lastDay ?? '',
    category: e.categoryKey,
    pageSize: TX_PAGE,
  })
  if (q.isPending) return <Skeleton rows={3} label={t('loading')} />
  if (q.isError) return <ErrorState error={q.error} onRetry={() => void q.refetch()} inline />
  const list = q.data.transactions
  const all = moneyHref({
    category: e.categoryKey,
    period: p ? `${p.start}..${p.lastDay}` : null,
  })
  return (
    <div className={s.col} data-testid="budget-env-bookings">
      <p className={s.muted}>{t('env.txNote')}</p>
      {list.length === 0 ? (
        <p className={s.muted}>{t('env.txEmpty')}</p>
      ) : (
        <ul className={s.txList}>
          {list.map((x) => (
            <li key={x.id} className={s.txRow}>
              <Link
                className={s.txLink}
                to={moneyHref({ tx: x.id, period: bookingPeriod(x.bookingDate) })}
                data-testid="budget-env-tx"
              >
                <span className={s.txDate}>{fmt.date(x.bookingDate)}</span>
                <span className={s.txName}>{x.displayName || x.counterparty || x.purpose}</span>
                <Amount value={amt(x.amount)} />
              </Link>
            </li>
          ))}
        </ul>
      )}
      {q.data.page?.nextPageToken && <p className={s.muted}>{t('env.txMore', { n: TX_PAGE })}</p>}
      <ButtonLink variant="ghost" size="sm" href={all} data-testid="budget-env-all">
        {t('env.txAll')}
      </ButtonLink>
    </div>
  )
}
