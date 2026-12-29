import './fees.css'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { Link } from 'react-router'
import { type Scope, useScope } from '../../app/scope.tsx'
import { FeeService, SourceKind } from '../../gen/lifeholder/fees/v1/fees_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { pluralCategory } from '../../i18n/format.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { Locale, MessageKey } from '../../i18n/messages.ts'
import { PageHeader } from '../../ui/PageHeader.tsx'
import {
  type AccountTotal,
  amountOf,
  codeOf,
  eur,
  type FeeItem,
  feesKeys,
  type Hint,
  hintLink,
  type Kind,
  kindOf,
  type Overview,
  sourceLink,
} from './api.ts'
import { messages } from './i18n.ts'

type T = TFunction<MessageKey<typeof messages>>
type Who = 'all' | 'shared' | 'mine'
// The page header's Мои/Общие/Все (the app scope, ?scope=) filters the fees here: the overview
// carries every fee the caller sees, so the filter is local.
const WHO_OF: Record<Scope, Who> = { mine: 'mine', household: 'shared', all: 'all' }
const PAGE = 50

// «33 списания», «1 списание», «5 списаний».
export function paidSub(t: T, locale: Locale, count: number): string {
  const rule = pluralCategory(locale, count)
  return t(
    rule === 'one' ? 'kpi.paidSub.one' : rule === 'few' ? 'kpi.paidSub.few' : 'kpi.paidSub.many',
    { count },
  )
}

// «Комиссии» (§9.46): the fees of the last 12 months per kind and account, the hints, every fee.
export function FeesPage() {
  const t = useT(messages)
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const queryClient = useQueryClient()
  const who = WHO_OF[useScope().scope]
  const [kind, setKind] = useState<Kind | null>(null)
  const q = useQuery(FeeService.method.getFees, {})
  const check = useMutation(FeeService.method.checkFees)
  const invalidate = () => queryClient.invalidateQueries({ queryKey: feesKeys.all })

  return (
    <div className="fee-page" data-testid="fees-page">
      <PageHeader title={t('page.title')} />
      <p className="muted small fee-lead">{t('page.lead')}</p>
      <div className="fee-toolbar">
        <div className="fee-toolbar-actions">
          {q.data && (
            <span className="muted xsmall">
              {t('page.window', { from: fmt.date(q.data.from), to: fmt.date(q.data.to) })}
              {q.data.checkedAt
                ? ` · ${t('page.checked', { date: fmt.dateTime(timestampDate(q.data.checkedAt).toISOString()) })}`
                : ''}
            </span>
          )}
          <button
            type="button"
            className="btn"
            disabled={check.isPending}
            onClick={() => check.mutate({})}
            data-testid="fee-check"
          >
            {check.isSuccess ? t('check.queued') : t('check.now')}
          </button>
        </div>
      </div>
      {q.isPending ? (
        <p className="muted small">{t('loading')}</p>
      ) : q.isError ? (
        <div className="notice error" role="alert">
          <span className="fee-grow">{t('error', { reason: errorText(q.error) })}</span>
          <button type="button" className="btn" onClick={() => void q.refetch()}>
            {t('retry')}
          </button>
        </div>
      ) : (
        <Body
          t={t}
          o={q.data}
          who={who}
          kind={kind}
          setKind={setKind}
          onChanged={() => void invalidate()}
        />
      )}
    </div>
  )
}

function visibleTo<X extends { mine: boolean; shared: boolean }>(xs: X[], who: Who): X[] {
  if (who === 'shared') return xs.filter((x) => x.shared)
  if (who === 'mine') return xs.filter((x) => !x.shared && x.mine)
  return xs
}

interface Totals {
  paid: number
  estimated: number
  claimed: number
  count: number
}

// An account's fees as the page shows them: the server's totals, or the shown rows' own.
interface AccountView extends Totals {
  key: string
  label: string
  shared: boolean
  kinds: (Totals & { kind: Kind })[]
}

function accountView(a: AccountTotal): AccountView {
  return {
    key: a.key,
    label: a.label,
    shared: a.shared,
    ...toTotals(a),
    kinds: a.kinds.map((k) => ({ kind: kindOf(k.kind), ...toTotals(k) })),
  }
}

function totalsOf(items: FeeItem[]): Totals {
  const out: Totals = { paid: 0, estimated: 0, claimed: 0, count: 0 }
  for (const it of items) {
    if (it.dismissed) continue
    const v = eur(it.amount)
    if (it.claimed) out.claimed += v
    else if (it.estimated) out.estimated += v
    else out.paid += v
    out.count++
  }
  return out
}

function Body({
  t,
  o,
  who,
  kind,
  setKind,
  onChanged,
}: {
  t: T
  o: Overview
  who: Who
  kind: Kind | null
  setKind: (k: Kind | null) => void
  onChanged: () => void
}) {
  const { fmt, locale } = useLocale()
  // The filter works on the rows: totals per kind and account are recomputed from what is shown.
  const items = visibleTo(o.items, who)
  const hints = visibleTo(o.hints, who)
  const total = who === 'all' ? toTotals(o.total) : totalsOf(items)
  const kinds = groupBy(items, (it) => kindOf(it.kind))
  const accounts = who === 'all' ? o.accounts.map(accountView) : accountsOf(items)
  const max = Math.max(1, ...[...kinds.values()].map((x) => x.paid + x.estimated + x.claimed))
  const accountFees = items.some((it) => kindOf(it.kind) === 'account' && !it.dismissed)
  return (
    <>
      <div className="fee-kpis" data-testid="fee-kpis">
        <div className="card fee-kpi">
          <span className="muted small">{t('kpi.paid')}</span>
          <strong className="num fee-big" data-testid="fee-paid">
            {fmt.money(total.paid)}
          </strong>
          <span className="muted xsmall">{paidSub(t, locale, total.count)}</span>
        </div>
        <div className="card fee-kpi">
          <span className="muted small">{t('kpi.perMonth')}</span>
          <strong className="num fee-big">{fmt.money(total.paid / 12)}</strong>
        </div>
        <div className="card fee-kpi">
          <span className="muted small">{t('kpi.estimated')}</span>
          <strong className="num fee-big" data-testid="fee-estimated">
            {fmt.money(total.estimated)}
          </strong>
          <span className="muted xsmall">{t('kpi.estimatedSub')}</span>
        </div>
        {total.claimed > 0 && (
          <div className="card fee-kpi">
            <span className="muted small">{t('kpi.claimed')}</span>
            <strong className="num fee-big fee-red" data-testid="fee-claimed">
              {fmt.money(total.claimed)}
            </strong>
            <span className="muted xsmall">{t('kpi.claimedSub')}</span>
          </div>
        )}
      </div>

      <Hints t={t} hints={hints} onChanged={onChanged} />

      {accountFees && (
        <div className="notice fee-tax" data-testid="fee-tax-note">
          <span className="fee-grow">{t('tax.note')}</span>
          <Link className="btn ghost" to="/tax">
            {t('tax.link')}
          </Link>
        </div>
      )}

      <div className="fee-grid">
        <section className="card fee-card" data-testid="fee-kinds">
          <h2 className="card-title">{t('cat.title')}</h2>
          {kinds.size === 0 ? (
            <p className="muted small">{t('items.empty')}</p>
          ) : (
            <ul className="fee-bars">
              {[...kinds.entries()]
                .sort((a, b) => sumT(b[1]) - sumT(a[1]))
                .map(([k, v]) => (
                  <li key={k}>
                    <button
                      type="button"
                      className="fee-bar-row"
                      aria-pressed={kind === k}
                      onClick={() => setKind(kind === k ? null : k)}
                      data-testid={`fee-kind-${k}`}
                    >
                      <span className="fee-bar-label">
                        {t(`kind.${k}`)}
                        <span className="muted xsmall"> · {v.count}</span>
                      </span>
                      <span className="num">
                        {fmt.money(sumT(v))}
                        {v.estimated > 0 && v.paid === 0 && (
                          <span className="muted xsmall"> {t('items.estimated')}</span>
                        )}
                      </span>
                      <span className="fee-bar" aria-hidden="true">
                        <span style={{ width: `${(sumT(v) / max) * 100}%` }} />
                      </span>
                    </button>
                  </li>
                ))}
            </ul>
          )}
        </section>
        <section className="card fee-card" data-testid="fee-accounts">
          <h2 className="card-title">{t('acc.title')}</h2>
          {accounts.length === 0 ? (
            <p className="muted small">{t('items.empty')}</p>
          ) : (
            <ul className="fee-accs">
              {accounts.map((a) => (
                <li key={a.key} className="fee-acc" data-testid="fee-account">
                  <span className="fee-acc-name">
                    {a.key === 'dunning' ? t('acc.dunning') : a.label}
                    {a.shared && <span className="chip teal">{t('acc.shared')}</span>}
                  </span>
                  <strong className="num">{fmt.money(sumT(a))}</strong>
                  <span className="fee-acc-kinds muted xsmall">
                    {a.kinds.map((k) => `${t(`kind.${k.kind}`)} ${fmt.money(sumT(k))}`).join(' · ')}
                  </span>
                </li>
              ))}
            </ul>
          )}
        </section>
      </div>

      <Items t={t} items={items} kind={kind} setKind={setKind} onChanged={onChanged} />
    </>
  )
}

type Money = { amount: string } | undefined

function toTotals(
  x: { paid?: Money; estimated?: Money; claimed?: Money; count: number } | undefined,
): Totals {
  return {
    paid: eur(x?.paid),
    estimated: eur(x?.estimated),
    claimed: eur(x?.claimed),
    count: x?.count ?? 0,
  }
}

function sumT(x: Totals): number {
  return x.paid + x.estimated + x.claimed
}

function groupBy<K>(items: FeeItem[], key: (it: FeeItem) => K): Map<K, Totals> {
  const out = new Map<K, Totals>()
  for (const it of items) {
    if (it.dismissed) continue
    const k = key(it)
    const cur = out.get(k) ?? { paid: 0, estimated: 0, claimed: 0, count: 0 }
    const v = eur(it.amount)
    if (it.claimed) cur.claimed += v
    else if (it.estimated) cur.estimated += v
    else cur.paid += v
    cur.count++
    out.set(k, cur)
  }
  return out
}

function accountsOf(items: FeeItem[]): AccountView[] {
  const out = new Map<string, { a: Omit<AccountView, 'kinds'>; k: Map<Kind, Totals> }>()
  for (const it of items) {
    if (it.dismissed) continue
    let e = out.get(it.accountKey)
    if (!e) {
      e = {
        a: {
          key: it.accountKey,
          label: it.accountLabel,
          shared: it.shared,
          paid: 0,
          estimated: 0,
          claimed: 0,
          count: 0,
        },
        k: new Map(),
      }
      out.set(it.accountKey, e)
    }
    const kind = kindOf(it.kind)
    const cur = e.k.get(kind) ?? { paid: 0, estimated: 0, claimed: 0, count: 0 }
    const v = eur(it.amount)
    if (it.claimed) cur.claimed += v
    else if (it.estimated) cur.estimated += v
    else cur.paid += v
    cur.count++
    e.k.set(kind, cur)
  }
  return [...out.values()]
    .map(({ a, k }) => {
      const kinds = [...k.entries()].map(([kind, v]) => ({ kind, ...v }))
      const sum = (f: keyof Totals) => kinds.reduce((n, x) => n + x[f], 0)
      return {
        ...a,
        kinds,
        count: sum('count'),
        paid: sum('paid'),
        estimated: sum('estimated'),
        claimed: sum('claimed'),
      }
    })
    .sort((x, y) => sumT(y) - sumT(x))
}

function hintText(t: T, fmt: ReturnType<typeof useLocale>['fmt'], h: Hint): string {
  const vars = {
    label: h.accountLabel || '—',
    paid: fmt.money(amountOf(h.paid)),
    saving: fmt.money(amountOf(h.saving)),
    alt: h.altLabel,
  }
  const code = codeOf(h)
  if (code === 'fx_card' && h.altLabel) return t('hint.fx_card.alt', vars)
  return t(`hint.${code}`, vars)
}

function Hints({ t, hints, onChanged }: { t: T; hints: Hint[]; onChanged: () => void }) {
  const [showHidden, setShowHidden] = useState(false)
  const live = hints.filter((h) => !h.dismissed)
  const hidden = hints.filter((h) => h.dismissed)
  return (
    <section className="card fee-card" data-testid="fee-hints">
      <h2 className="card-title">{t('hints.title')}</h2>
      {live.length === 0 ? (
        <p className="muted small">{t('hints.empty')}</p>
      ) : (
        <ul className="fee-hints">
          {live.map((h) => (
            <HintRow key={h.id} t={t} h={h} onChanged={onChanged} />
          ))}
        </ul>
      )}
      {hidden.length > 0 && (
        <>
          <button
            type="button"
            className="btn ghost fee-self-start"
            aria-expanded={showHidden}
            onClick={() => setShowHidden(!showHidden)}
          >
            {t('hints.hidden', { count: hidden.length })}
          </button>
          {showHidden && (
            <ul className="fee-hints fee-hidden">
              {hidden.map((h) => (
                <HintRow key={h.id} t={t} h={h} onChanged={onChanged} />
              ))}
            </ul>
          )}
        </>
      )}
    </section>
  )
}

function HintRow({ t, h, onChanged }: { t: T; h: Hint; onChanged: () => void }) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const toggle = useMutation(FeeService.method.setFeeHintDismissed, { onSettled: onChanged })
  const link = hintLink(h)
  return (
    <li className="fee-hint" data-testid="fee-hint" data-code={codeOf(h)}>
      <div className="fee-hint-text">
        <span>{hintText(t, fmt, h)}</span>
        <span className="fee-hint-meta">
          <span className="chip teal">
            {t('hints.saving', { amount: fmt.money(amountOf(h.saving)) })}
          </span>
          {h.hasTask && <span className="chip gray">{t('hints.task')}</span>}
          {!h.shared && <span className="chip priv">{t('private')}</span>}
          <Link to={link.to} className="xsmall">
            {t(`link.${link.key}`)}
          </Link>
        </span>
        {toggle.isError && (
          <span className="fee-red xsmall" role="alert">
            {t('failed', { reason: errorText(toggle.error) })}
          </span>
        )}
      </div>
      <button
        type="button"
        className="btn ghost"
        disabled={toggle.isPending}
        onClick={() => toggle.mutate({ id: h.id, dismissed: !h.dismissed })}
        data-testid="fee-hint-toggle"
      >
        {h.dismissed ? t('hints.show') : t('hints.hide')}
      </button>
    </li>
  )
}

function Items({
  t,
  items,
  kind,
  setKind,
  onChanged,
}: {
  t: T
  items: FeeItem[]
  kind: Kind | null
  setKind: (k: Kind | null) => void
  onChanged: () => void
}) {
  const [limit, setLimit] = useState(PAGE)
  const rows = kind ? items.filter((it) => kindOf(it.kind) === kind) : items
  return (
    <section className="card fee-card" data-testid="fee-items">
      <div className="fee-items-head">
        <h2 className="card-title">{t('items.title')}</h2>
        {kind && (
          <span className="row xsmall fee-filter">
            <span className="chip blue">{t('items.filtered', { kind: t(`kind.${kind}`) })}</span>
            <button type="button" className="btn ghost" onClick={() => setKind(null)}>
              {t('items.clear')}
            </button>
          </span>
        )}
      </div>
      {rows.length === 0 ? (
        <p className="muted small" data-testid="fee-empty">
          {t('items.empty')}
        </p>
      ) : (
        <>
          <table className="fee-table">
            <thead>
              <tr>
                <th>{t('items.date')}</th>
                <th>{t('items.kind')}</th>
                <th>{t('items.who')}</th>
                <th className="num">{t('items.amount')}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {rows.slice(0, limit).map((it) => (
                <ItemRow key={it.id} t={t} it={it} onChanged={onChanged} />
              ))}
            </tbody>
          </table>
          {rows.length > limit && (
            <button
              type="button"
              className="btn ghost fee-self-start"
              onClick={() => setLimit(limit + PAGE)}
            >
              {t('items.more', { count: rows.length - limit })}
            </button>
          )}
        </>
      )}
    </section>
  )
}

function ItemRow({ t, it, onChanged }: { t: T; it: FeeItem; onChanged: () => void }) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const toggle = useMutation(FeeService.method.setFeeItemDismissed, { onSettled: onChanged })
  const fx = it.fx
  const kind = kindOf(it.kind)
  // A broker event's text is the broker's own English booking line («Sell trade <ISIN> …,
  // quantity: 14.798353»): the row names the kind of fee and keeps that line as the tooltip.
  const brokerEvent = it.sourceKind === SourceKind.BROKER_EVENT
  return (
    <tr
      className={`fee-tr ${it.dismissed ? 'fee-dismissed' : ''}`}
      data-testid="fee-item"
      data-kind={kind}
    >
      <td className="muted small">{fmt.date(it.bookedOn)}</td>
      <td>
        {t(`kind.${kind}`)}
        {it.estimated && <span className="chip amber">{t('items.estimated')}</span>}
        {it.claimed && <span className="chip red">{t('items.claimed')}</span>}
        {it.dismissed && <span className="chip gray">{t('items.dismissed')}</span>}
      </td>
      <td>
        <span className="fee-who">
          <Link to={sourceLink(it)} title={brokerEvent ? it.counterparty : undefined}>
            {brokerEvent
              ? t(it.detail === 'trade' ? 'items.broker.trade' : 'items.broker.fee')
              : it.counterparty || it.accountLabel || t('items.open')}
          </Link>
          <span className="muted xsmall">
            {it.accountKey === 'dunning' ? t('acc.dunning') : it.accountLabel}
            {!it.shared && ` · ${t('private')}`}
          </span>
          {fx && (
            <span className="muted xsmall" data-testid="fee-fx">
              {t('items.fx', {
                amount: fmt.amount(eur(fx.amount), 2),
                currency: fx.currency,
                rate: fmt.number(Number(fx.ecbRate), 4),
                date: fmt.date(fx.ecbDay),
              })}
              {fx.bankRate ? t('items.fxBank', { rate: fmt.number(Number(fx.bankRate), 4) }) : ''}
            </span>
          )}
          {toggle.isError && (
            <span className="fee-red xsmall" role="alert">
              {t('failed', { reason: errorText(toggle.error) })}
            </span>
          )}
        </span>
      </td>
      <td className="num fee-amount">{fmt.money(amountOf(it.amount))}</td>
      <td>
        <button
          type="button"
          className="btn ghost"
          disabled={toggle.isPending}
          onClick={() => toggle.mutate({ id: it.id, dismissed: !it.dismissed })}
          data-testid="fee-item-toggle"
        >
          {it.dismissed ? t('items.restore') : t('items.dismiss')}
        </button>
      </td>
    </tr>
  )
}
