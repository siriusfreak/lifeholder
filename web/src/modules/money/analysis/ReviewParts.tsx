import type { components } from '../../../api/gen/reports.ts'
import { INTL_LOCALE } from '../../../i18n/format.ts'
import type { TFunction } from '../../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../../i18n/messages.ts'
import type { reviewMessages } from './reviewMessages.ts'

// The month or year in review, as reports.v1.GetReview answers it in the REST shape (Money as
// the amount string; api/restShape.ts): the parts of «Анализ» below the flow — categories, what
// changed, unusual spending, subscriptions, and for a year the months and gross → net pay.

type S = components['schemas']
export type Review = S['Review']
export type Totals = S['Totals']
export type SankeyNode = S['SankeyNode']
export type SubItem = S['SubItem']

export type T = TFunction<MessageKey<typeof reviewMessages>>
export type Money = (amount: string | number) => string
export type Label = (key: string) => string

export const INTL: Record<string, string> = INTL_LOCALE

export function num(s: string | undefined): number {
  return s === undefined ? 0 : Number(s)
}

// nodeLabel names a node of the flow in the reader's words.
export function nodeLabel(t: T, catLabel: Label, n: SankeyNode): string {
  switch (n.kind) {
    case 'hub':
      return t('node.hub')
    case 'gross':
      return t('node.gross', { who: n.is_mine ? t('node.me') : t('node.partner') })
    case 'deduction':
      return t(
        n.key === 'taxes'
          ? 'node.taxes'
          : n.key === 'social'
            ? 'node.social'
            : n.key === 'bav'
              ? 'node.bav'
              : 'node.unbooked',
      )
    case 'shares':
      // The plan is named only when its records confirm the vests (key: the broker).
      return n.key === 'equateplus' ? t('node.sharesAt', { plan: 'EquatePlus' }) : t('node.shares')
    case 'extra':
      return t('node.extra')
    case 'refunds':
      return t('node.refunds')
    case 'income_back':
      return t('node.incomeBack', { name: catLabel(n.key) })
    case 'reserves':
      return t('node.reserves')
    case 'invested':
      return t('node.invested')
    case 'kept':
      return t('node.kept')
  }
  return catLabel(n.key)
}

// «Расходы по категориям» (money/money-analysis.html): the amount, its share of the spending, the
// period it is compared with and the difference.
export function Spending({
  r,
  t,
  money,
  catLabel,
  against,
  labels,
}: {
  r: Review
  t: T
  money: Money
  catLabel: Label
  against: 'previous' | 'last_year'
  labels: { share: string; diff: string; title: string; total: string }
}) {
  const total = r.spending.reduce((n, l) => n + num(l.amount), 0)
  const pct = (v: number) => `${total > 0 ? Math.round((v / total) * 100) : 0}%`
  const base = (l: Review['spending'][number]) =>
    against === 'previous' ? l.previous : r.kind === 'month' ? l.last_year : undefined
  return (
    <section className="card rv-card rv-wide" data-testid="review-spending">
      <h2 className="rv-h">{labels.title}</h2>
      {r.spending.length === 0 ? (
        <p className="muted small">{t('spend.none')}</p>
      ) : (
        <div className="rv-scroll">
          <table className="rv-table">
            <thead>
              <tr>
                <th>{t('spend.category')}</th>
                <th className="num">{t('spend.amount')}</th>
                <th className="num rv-share">{labels.share}</th>
                <th className="num">
                  {against === 'previous' ? t('spend.prev') : t('spend.lastYear')}
                </th>
                <th className="num">{labels.diff}</th>
              </tr>
            </thead>
            <tbody>
              {r.spending.map((l) => {
                const b = base(l)
                const d = b === undefined ? undefined : num(l.amount) - num(b)
                return (
                  <tr key={l.key}>
                    <td>
                      <div>{catLabel(l.key)}</div>
                      <div
                        className="rv-bar"
                        style={{ width: `${total > 0 ? (num(l.amount) / total) * 100 : 0}%` }}
                      />
                    </td>
                    <td className="num">{money(l.amount)}</td>
                    <td className="num muted rv-share">{pct(num(l.amount))}</td>
                    <td className="num muted">{b !== undefined ? money(b) : '—'}</td>
                    <td
                      className={`num ${d === undefined ? 'muted' : d > 0 ? 'rv-up' : 'rv-down'}`}
                    >
                      {d === undefined ? '—' : `${d > 0 ? '+' : ''}${money(d)}`}
                    </td>
                  </tr>
                )
              })}
            </tbody>
            <tfoot>
              <tr>
                <td>{labels.total}</td>
                <td className="num">{money(total)}</td>
                <td className="num rv-share" />
                <td />
                <td />
              </tr>
            </tfoot>
          </table>
        </div>
      )}
    </section>
  )
}

export function Changes({
  r,
  t,
  money,
  catLabel,
}: {
  r: Review
  t: T
  money: Money
  catLabel: Label
}) {
  const groups = [
    { against: 'previous', title: t('changes.previous') },
    { against: 'last_year', title: t('changes.lastYear') },
  ] as const
  return (
    <section className="card rv-card" data-testid="review-changes">
      <h2 className="rv-h">{t('changes.title')}</h2>
      {r.changes.length === 0 && <p className="muted small">{t('changes.none')}</p>}
      {groups.map((g) => {
        const rows = r.changes.filter((c) => c.against === g.against)
        if (rows.length === 0 || (g.against === 'last_year' && r.kind === 'year')) return null
        return (
          <div key={g.against}>
            <h3 className="rv-sub">{g.title}</h3>
            <ul className="rv-list">
              {rows.map((c) => {
                const d = num(c.delta)
                return (
                  <li key={c.key}>
                    <span className="rv-grow">{catLabel(c.key)}</span>
                    <span className="muted small">
                      {t('changes.row', { from: money(c.base), to: money(c.amount) })}
                    </span>
                    <span className={`num ${d > 0 ? 'rv-up' : 'rv-down'}`}>
                      {d > 0 ? '▲ +' : '▼ '}
                      {money(d)}
                    </span>
                  </li>
                )
              })}
            </ul>
          </div>
        )
      })}
    </section>
  )
}

export function Unusual({
  r,
  t,
  money,
  catLabel,
  locale,
}: {
  r: Review
  t: T
  money: Money
  catLabel: Label
  locale: string
}) {
  const date = new Intl.DateTimeFormat(INTL[locale], { day: '2-digit', month: '2-digit' })
  return (
    <section className="card rv-card" data-testid="review-unusual">
      <h2 className="rv-h">{t(r.kind === 'year' ? 'unusual.titleYear' : 'unusual.title')}</h2>
      {r.unusual.length === 0 ? (
        <p className="muted small">{t('unusual.none')}</p>
      ) : (
        <ul className="rv-list">
          {r.unusual.map((u) =>
            u.kind === 'category' ? (
              <li key={`c-${u.key}`}>
                <span className="rv-grow">
                  {t('unusual.category', {
                    category: catLabel(u.key),
                    amount: money(u.amount),
                    baseline: money(u.baseline),
                  })}
                </span>
              </li>
            ) : (
              <li key={`b-${u.transaction_id}`}>
                <span className="rv-grow">
                  <span>
                    {t('unusual.booking', { name: u.name ?? '', category: catLabel(u.key) })}
                  </span>
                  {num(u.baseline) > 0 && (
                    <span className="muted small">
                      {' '}
                      · {t('unusual.bookingBase', { baseline: money(u.baseline) })}
                    </span>
                  )}
                </span>
                <span className="muted small">{u.date ? date.format(new Date(u.date)) : ''}</span>
                <span className="num">{money(u.amount)}</span>
              </li>
            ),
          )}
        </ul>
      )}
    </section>
  )
}

export function Subs({ r, t, money, locale }: { r: Review; t: T; money: Money; locale: string }) {
  const s = r.subscriptions
  const date = new Intl.DateTimeFormat(INTL[locale], { day: '2-digit', month: '2-digit' })
  const row = (x: SubItem, extra?: string) => (
    <li key={`${x.id}-${x.on ?? ''}`}>
      <span className="rv-grow">
        {x.name}
        {x.status === 'suggested' && <span className="muted small"> · {t('subs.suggested')}</span>}
      </span>
      <span className="muted small">{x.on ? date.format(new Date(x.on)) : ''}</span>
      <span className="num">{extra ?? money(x.amount)}</span>
    </li>
  )
  const none = s.new.length + s.changed.length + s.cancelled.length === 0
  return (
    <section className="card rv-card" data-testid="review-subs">
      <h2 className="rv-h">{t('subs.title')}</h2>
      <p className="muted small">{t('subs.monthly', { amount: money(s.monthly), n: s.active })}</p>
      {none && <p className="muted small">{t('subs.none')}</p>}
      {s.new.length > 0 && (
        <>
          <h3 className="rv-sub">{t('subs.new')}</h3>
          <ul className="rv-list">{s.new.map((x) => row(x))}</ul>
        </>
      )}
      {s.changed.length > 0 && (
        <>
          <h3 className="rv-sub">{t('subs.changed')}</h3>
          <ul className="rv-list">
            {s.changed.map((x) =>
              row(x, t('subs.priceRow', { old: money(x.old_amount ?? '0'), new: money(x.amount) })),
            )}
          </ul>
        </>
      )}
      {s.cancelled.length > 0 && (
        <>
          <h3 className="rv-sub">{t('subs.cancelled')}</h3>
          <ul className="rv-list">{s.cancelled.map((x) => row(x))}</ul>
        </>
      )}
    </section>
  )
}

export function Months({ r, t, money, locale }: { r: Review; t: T; money: Money; locale: string }) {
  const mf = new Intl.DateTimeFormat(INTL[locale], { month: 'short' })
  const max = Math.max(1, ...r.months.flatMap((m) => [num(m.income), num(m.spending)]))
  return (
    <section className="card rv-card" data-testid="review-months">
      <h2 className="rv-h">{t('months.title')}</h2>
      <div className="rv-scroll">
        <table className="rv-table">
          <thead>
            <tr>
              <th>{t('months.month')}</th>
              <th className="num">{t('months.income')}</th>
              <th className="num">{t('months.spending')}</th>
              <th className="num">{t('months.saved')}</th>
            </tr>
          </thead>
          <tbody>
            {r.months.map((m) => {
              const saved = num(m.income) - num(m.spending)
              return (
                <tr key={m.month}>
                  <td>
                    <div>{mf.format(new Date(m.month))}</div>
                    <div
                      className="rv-bar rv-bar-in"
                      style={{ width: `${(num(m.income) / max) * 100}%` }}
                    />
                    <div
                      className="rv-bar"
                      style={{ width: `${(num(m.spending) / max) * 100}%` }}
                    />
                  </td>
                  <td className="num">{money(m.income)}</td>
                  <td className="num">{money(m.spending)}</td>
                  <td className={`num ${saved < 0 ? 'rv-down' : ''}`}>{money(saved)}</td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>
    </section>
  )
}
