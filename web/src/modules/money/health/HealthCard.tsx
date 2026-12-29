import './health.css'
import { type Timestamp, timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation, useTransport } from '@connectrpc/connect-query'
import { useQueryClient, useQuery as useTanQuery } from '@tanstack/react-query'
import { Link } from 'react-router'
import { useScope } from '../../../app/scope.tsx'
import { AccountService } from '../../../gen/lifeholder/finance/v1/accounts_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { todayLocalIso } from '../../../ui/period.ts'
import { invalidateFinance } from '../financeApi.ts'
import { feedHealthQuery } from '../lazyApi.ts'
import { bookingPeriod, moneyHref } from '../links.ts'
import { type AccountHealth, type DebitAlert, reasonOf, statusOf } from './healthApi.ts'
import { healthMessages } from './i18n.ts'

// One query for the whole Accounts view: the badges and the debit card share it.
// The cache Home shares (lazyApi.feedHealthQuery: one query key for the feed health).
function useFeedHealth() {
  const transport = useTransport()
  return useTanQuery({ ...feedHealthQuery(transport), select: (d) => d.raw })
}

const iso = (t: Timestamp | undefined) => (t ? timestampDate(t).toISOString() : undefined)

// HealthBadge is the bank feed state of one account (OK / differs by X € / not synced since …),
// with «accept balance» for the owner of a drifting account.
export function HealthBadge({ accountId }: { accountId: string }) {
  const health = useFeedHealth()
  const h = health.data?.accounts.find((x) => x.accountId === accountId)
  if (!h) return null
  return <HealthChips h={h} />
}

function HealthChips({ h }: { h: AccountHealth }) {
  const t = useT(healthMessages)
  const { fmt } = useLocale()
  const { scope } = useScope()
  const queryClient = useQueryClient()
  const errorText = useDescribeError()
  const accept = useMutation(AccountService.method.acceptAccountBalance, {
    onSettled: () => invalidateFinance(queryClient),
  })
  const status = statusOf(h)
  const money = (m: { amount: string; currency: string } | undefined) =>
    m ? fmt.money(m.amount, m.currency) : '—'
  // Without a live bank feed (a file, cash or unlinked account) «feed OK» would say nothing.
  let chip: { tone: string; text: string; hint: string } | null
  switch (status) {
    case 'drift':
      chip = {
        tone: 'amber',
        text: t('health.drift', { amount: money(h.drift) }),
        hint: t('health.driftHint', { reported: money(h.reported), computed: money(h.computed) }),
      }
      break
    case 'stale':
      chip = {
        tone: 'red',
        text: t('health.stale', {
          date: h.staleSince
            ? fmt.date(iso(h.staleSince) ?? '')
            : h.lastSyncedAt
              ? fmt.date(iso(h.lastSyncedAt) ?? '')
              : '—',
        }),
        hint: t('health.staleHint'),
      }
      break
    case 'gap':
      chip = {
        tone: 'amber',
        text: t('health.gap', { date: h.gapSince ? fmt.date(h.gapSince) : '—' }),
        hint: t('health.gapHint', { n: h.gapDays ?? 0 }),
      }
      break
    default:
      chip = h.monitored ? { tone: 'teal', text: t('health.ok'), hint: t('health.okHint') } : null
  }
  if (!chip && h.duplicates === 0) return null
  return (
    <span className="health-chips" data-testid="account-health" data-status={status}>
      {chip && (
        <span className={`chip ${chip.tone}`} title={chip.hint} data-testid="account-health-chip">
          {chip.text}
        </span>
      )}
      {h.duplicates > 0 && (
        <Link
          className="chip gray"
          to={moneyHref({ tab: 'review' }, scope)}
          title={t('health.duplicatesHint')}
          data-testid="account-health-duplicates"
        >
          {t('health.duplicates', { n: h.duplicates })}
        </Link>
      )}
      {status === 'drift' && h.isMine && (
        <button
          type="button"
          className="btn ghost"
          title={t('health.acceptHint')}
          disabled={accept.isPending}
          data-testid="account-health-accept"
          onClick={() => accept.mutate({ id: h.accountId })}
        >
          {t('health.accept')}
        </button>
      )}
      {accept.isError && (
        <span className="xsmall health-error" role="alert">
          {t('health.failed', { reason: errorText(accept.error) })}
        </span>
      )}
    </span>
  )
}

// DebitWatchCard lists the direct debits worth a second look, with the last day of the refund
// right; nothing when there are none.
export function DebitWatchCard() {
  const t = useT(healthMessages)
  const health = useFeedHealth()
  const debits = health.data?.debits.filter((d) => !d.dismissed) ?? []
  if (debits.length === 0) return null
  return (
    <section className="card" aria-labelledby="debit-watch-title" data-testid="debit-watch">
      <h2 id="debit-watch-title">{t('debit.title')}</h2>
      <p className="muted xsmall health-hint">{t('debit.hint')}</p>
      <ul className="money-rows">
        {debits.map((d) => (
          <DebitRow key={d.id} d={d} />
        ))}
      </ul>
    </section>
  )
}

function DebitRow({ d }: { d: DebitAlert }) {
  const t = useT(healthMessages)
  const { fmt } = useLocale()
  const { scope } = useScope()
  const queryClient = useQueryClient()
  const errorText = useDescribeError()
  const dismiss = useMutation(AccountService.method.dismissDebitAlert, {
    onSettled: () => invalidateFinance(queryClient),
  })
  const overdue = d.returnBy < todayLocalIso()
  const why = reasonOf(d.reason)
  const reason =
    why === 'amount_jump'
      ? t('debit.reason.amount_jump', {
          median: d.median ? fmt.money(d.median.amount, d.median.currency) : '—',
        })
      : t(`debit.reason.${why}`)
  return (
    <li data-testid="debit-alert" data-reason={why}>
      <div className="grow">
        <div className="health-debit-name">{d.name || '—'}</div>
        <div className="muted xsmall">
          {[fmt.date(d.bookingDate), d.accountName, d.shared ? t('debit.shared') : '']
            .filter(Boolean)
            .join(' · ')}
        </div>
        <div className="xsmall">
          <span className="chip amber" data-testid="debit-reason">
            {reason}
          </span>{' '}
          <span
            className={`chip ${overdue ? 'gray' : 'red'}`}
            title={t('debit.returnByHint')}
            data-testid="debit-return-by"
          >
            {overdue
              ? t('debit.overdue', { date: fmt.date(d.returnBy) })
              : t('debit.returnBy', { date: fmt.date(d.returnBy) })}
          </span>
        </div>
      </div>
      <span className="num health-debit-amount">
        {d.amount ? fmt.money(d.amount.amount, d.amount.currency) : '—'}
      </span>
      <div className="money-actions">
        <Link
          className="btn ghost"
          to={moneyHref(
            { tx: d.transactionId, period: bookingPeriod(d.bookingDate), account: d.accountId },
            scope,
          )}
          data-testid="debit-open"
        >
          {t('debit.open')}
        </Link>
        {d.isMine && (
          <button
            type="button"
            className="btn"
            disabled={dismiss.isPending}
            data-testid="debit-dismiss"
            onClick={() => dismiss.mutate({ id: d.id })}
          >
            {t('debit.ok')}
          </button>
        )}
      </div>
      {dismiss.isError && (
        <div className="notice error health-debit-error" role="alert">
          {t('health.failed', { reason: errorText(dismiss.error) })}
        </div>
      )}
    </li>
  )
}
