import './prices.css'
import { useQuery } from '@connectrpc/connect-query'
import { useEffect, useId, useMemo, useState } from 'react'
import { PriceService } from '../../gen/lifeholder/prices/v1/prices_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { TabPanel, Tabs } from '../../ui/kit/Tabs.tsx'
import { PageHeader } from '../../ui/PageHeader.tsx'
import {
  amountOf,
  type Basket,
  basketOf,
  changeTone,
  defaultBasket,
  defaultSort,
  defaultTab,
  inTab,
  type Product,
  type Purchase,
  type Sort,
  type Summary,
  sortProducts,
  sourceOf,
  type Tab,
  type Unit,
  unitOf,
} from './api.ts'
import { messages } from './i18n.ts'

type T = TFunction<MessageKey<typeof messages>>

const MONTHS = [6, 12, 24, 60] as const
const BASKETS: readonly Basket[] = ['everyday', 'other', 'services']
const TABS: readonly Tab[] = ['up', 'down', 'all']
const SORTS: readonly Sort[] = ['impact', 'change', 'last', 'count']

// PAGE is how many products the list shows before «Показать ещё»: a long receipt history has
// thousands of products, and rendering them all at once makes a page tens of thousands of px tall.
export const PAGE = 50

// «История цен» (§9.44): everyday purchases first (groceries, drugstore, household), «Прочее» and
// the services apart; per basket what got dearer or cheaper over the period, a summary (with the
// personal inflation for the everyday basket), then one compact row per product; a row opens every
// purchase.
export function PricesPage() {
  const t = useT(messages)
  const errorText = useDescribeError()
  const ids = useId()
  const [q, setQ] = useState('')
  const [debounced, setDebounced] = useState('')
  const [months, setMonths] = useState<number>(24)
  const [singles, setSingles] = useState(false)
  // null: the basket, tab and order follow the data (what moved) until the user picks one.
  const [basketChoice, setBasket] = useState<Basket | null>(null)
  const [tabChoice, setTab] = useState<Tab | null>(null)
  const [sortChoice, setSort] = useState<Sort | null>(null)
  const [open, setOpen] = useState<string | null>(null)
  const [shown, setShown] = useState(PAGE)
  useEffect(() => {
    const h = setTimeout(() => setDebounced(q), 300)
    return () => clearTimeout(h)
  }, [q])
  const min = singles ? 1 : 2
  // A new search, filter, tab or order starts from the first page again.
  // biome-ignore lint/correctness/useExhaustiveDependencies: reset on filter change only.
  useEffect(() => setShown(PAGE), [debounced, months, min, basketChoice, tabChoice, sortChoice])
  const list = useQuery(PriceService.method.listPriceProducts, {
    months,
    minPurchases: min,
    q: debounced.trim() || undefined,
  })
  const items = list.data?.items ?? []
  const sizes = useMemo(() => {
    const c: Record<Basket, number> = { everyday: 0, other: 0, services: 0 }
    for (const p of items) c[basketOf(p)]++
    return c
  }, [items])
  // A basket a search or period empties is hidden (except the everyday one): a choice of it falls
  // back to the default rather than to a basket with no button.
  const basket =
    basketChoice && (basketChoice === 'everyday' || sizes[basketChoice] > 0)
      ? basketChoice
      : defaultBasket(items)
  const inBasket = useMemo(() => items.filter((p) => basketOf(p) === basket), [items, basket])
  const counts = useMemo(() => {
    const c: Record<Tab, number> = { up: 0, down: 0, all: 0 }
    for (const p of inBasket) for (const k of TABS) if (inTab(p, k)) c[k]++
    return c
  }, [inBasket])
  // Services have no tabs: their prices are not a shelf's.
  const goods = basket !== 'services'
  const tab: Tab = goods ? (tabChoice ?? defaultTab(inBasket)) : 'all'
  const sort = sortChoice ?? defaultSort(basket)
  const rows = useMemo(
    () =>
      sortProducts(
        inBasket.filter((p) => inTab(p, tab)),
        sort,
      ),
    [inBasket, tab, sort],
  )
  const summary =
    basket === 'everyday'
      ? list.data?.summaries?.everyday
      : basket === 'other'
        ? list.data?.summaries?.other
        : undefined

  const sortSelect = (
    <select
      className="fld"
      aria-label={t('filter.sort')}
      value={sort}
      onChange={(e) => setSort(e.target.value as Sort)}
      data-testid="prices-sort"
    >
      {SORTS.map((k) => (
        <option key={k} value={k}>
          {t(`sort.${k}`)}
        </option>
      ))}
    </select>
  )
  const listBody = (
    <>
      {(!goods || sort === 'impact' || basket === 'other') && (
        <p className="muted xsmall price-note" data-testid="prices-note">
          {t(!goods ? 'note.services' : basket === 'other' ? 'note.other' : 'note.impact')}
        </p>
      )}
      {rows.length === 0 ? (
        <p className="muted small" data-testid="prices-empty-tab">
          {t('empty.tab')}
        </p>
      ) : (
        <div className="price-table">
          <div className="price-row price-head muted xsmall" aria-hidden="true">
            <span className="price-cell-name">{t('col.product')}</span>
            <span className="price-cell-shop">{t('col.shop')}</span>
            <span className="price-cell-last num">{t('col.last')}</span>
            <span className="price-cell-change">{t('col.change')}</span>
            <span className="price-cell-count num">{t('col.count')}</span>
            <span className="price-cell-hist" />
          </div>
          <ul className="price-list">
            {rows.slice(0, shown).map((p) => (
              <ProductRow
                key={p.key}
                t={t}
                p={p}
                months={months}
                open={open === p.key}
                toggle={() => setOpen(open === p.key ? null : p.key)}
              />
            ))}
          </ul>
        </div>
      )}
      {rows.length > shown && (
        <div className="price-more">
          <span className="muted small">
            {t('list.shown', { shown: Math.min(shown, rows.length), total: rows.length })}
          </span>
          <button
            type="button"
            className="btn"
            onClick={() => setShown(shown + PAGE)}
            data-testid="prices-more"
          >
            {t('list.more')}
          </button>
        </div>
      )}
    </>
  )
  return (
    <div className="price-page" data-testid="prices-page">
      <PageHeader title={t('page.title')} />
      <p className="muted small price-lead">{t('page.lead')}</p>
      <div className="price-filters">
        <input
          id={`${ids}-q`}
          className="fld"
          type="search"
          aria-label={t('filter.search')}
          placeholder={t('filter.searchHint')}
          value={q}
          maxLength={100}
          onChange={(e) => setQ(e.target.value)}
          data-testid="prices-search"
        />
        <select
          className="fld"
          aria-label={t('filter.months')}
          value={months}
          onChange={(e) => setMonths(Number(e.target.value))}
          data-testid="prices-months"
        >
          {MONTHS.map((m) => (
            <option key={m} value={m}>
              {t(`filter.months.${m}`)}
            </option>
          ))}
        </select>
        <label className="row xsmall price-singles">
          <input type="checkbox" checked={singles} onChange={(e) => setSingles(e.target.checked)} />
          {t('filter.singles')}
        </label>
      </div>
      {list.isPending ? (
        <p className="muted small">{t('loading')}</p>
      ) : list.isError ? (
        <div className="notice error" role="alert">
          <span className="price-error-text">{t('error', { reason: errorText(list.error) })}</span>
          <button type="button" className="btn" onClick={() => void list.refetch()}>
            {t('retry')}
          </button>
        </div>
      ) : items.length === 0 ? (
        <p className="muted small" data-testid="prices-empty">
          {t('empty')}
        </p>
      ) : (
        <>
          <div className="price-baskets">
            <SegmentedControl
              label={t('baskets.label')}
              testId="prices-baskets"
              options={BASKETS.filter((k) => k === 'everyday' || sizes[k] > 0).map((k) => ({
                value: k,
                label: t(`basket.${k}`),
                count: sizes[k],
                testId: `prices-basket-${k}`,
              }))}
              value={basket}
              onChange={(k) => {
                setBasket(k)
                setTab(null)
                setSort(null)
              }}
            />
          </div>
          {summary && <SummaryTiles t={t} s={summary} everyday={basket === 'everyday'} />}
          {goods ? (
            <div className="price-tabs" data-testid="prices-tabs">
              <Tabs
                label={t('tabs.label')}
                size="sm"
                items={TABS.map((k) => ({ id: k, label: t(`tab.${k}`), count: counts[k] }))}
                selectedKey={tab}
                onSelectionChange={setTab}
                end={sortSelect}
              >
                <TabPanel id={tab}>{listBody}</TabPanel>
              </Tabs>
            </div>
          ) : (
            <>
              <div className="price-toolbar">{sortSelect}</div>
              {listBody}
            </>
          )}
        </>
      )}
    </div>
  )
}

// The basket's period at a glance: how many goods moved which way and, for the everyday basket, the
// personal inflation — «мало данных» with the count while too few products qualify — with one
// short line saying how that number is made.
function SummaryTiles({ t, s, everyday }: { t: T; s: Summary; everyday: boolean }) {
  const { fmt } = useLocale()
  const total = s.up + s.down + s.same
  const infl = s.inflationPct == null ? null : Number(s.inflationPct)
  return (
    <section className="price-summary" data-testid="prices-summary">
      <div className="price-kpis">
        <div className="kpi" data-testid="prices-sum-up">
          <div className="label">{t('sum.up')}</div>
          <div className="v num price-up">{s.up}</div>
          <div className="sub">{t('sum.of', { total })}</div>
        </div>
        <div className="kpi" data-testid="prices-sum-down">
          <div className="label">{t('sum.down')}</div>
          <div className="v num price-down">{s.down}</div>
        </div>
        <div className="kpi" data-testid="prices-sum-same">
          <div className="label">{t('sum.same')}</div>
          <div className="v num">{s.same}</div>
        </div>
        {everyday && (
          <div className="kpi" data-testid="prices-sum-inflation">
            <div className="label">{t('sum.inflation')}</div>
            <div className={`v${infl == null ? ' price-few' : ' num'}`}>
              {infl == null ? t('sum.inflationNone') : `${signed(fmt, infl)} %`}
            </div>
            <div className="sub">
              {infl == null
                ? t('sum.basketFew', { count: s.basket, min: s.minBasket })
                : t('sum.basket', { count: s.basket, spend: fmt.money(amountOf(s.basketSpend)) })}
            </div>
          </div>
        )}
      </div>
      {everyday && (
        <p className="muted xsmall price-note">{t('sum.how', { from: fmt.date(s.from) })}</p>
      )}
    </section>
  )
}

function signed(fmt: ReturnType<typeof useLocale>['fmt'], v: number): string {
  return `${v > 0 ? '+' : ''}${fmt.number(v, 1)}`
}

function unitPrice(fmt: ReturnType<typeof useLocale>['fmt'], t: T, o: Purchase): string {
  const unit = unitOf(o.baseUnit)
  const base =
    o.basePrice && unit ? ` · ${fmt.money(amountOf(o.basePrice))}${t(`per.${unit}`)}` : ''
  return `${fmt.money(amountOf(o.unitPrice))}${base}`
}

function BasePrice({ t, p }: { t: T; p: Purchase }) {
  const { fmt } = useLocale()
  const unit = unitOf(p.baseUnit)
  return p.basePrice && unit ? `${fmt.money(amountOf(p.basePrice))}${t(`per.${unit}`)}` : ''
}

// ChangeChip shows a change as a signed percent («+15,1 %»), coloured; a screen reader and the
// tooltip get it in words.
export function ChangeChip({ t, pct }: { t: T; pct: string | null | undefined }) {
  const { fmt } = useLocale()
  if (pct == null) return null
  const v = Number(pct)
  const tone = changeTone(pct)
  // Within ±1 % the chip is grey, but a change it rounds away is still shown as it is: «±0 %»
  // only when the price did not move at all.
  const words =
    tone === 'red'
      ? t('change.up', { pct: fmt.number(v, 1) })
      : tone === 'teal'
        ? t('change.down', { pct: fmt.number(Math.abs(v), 1) })
        : v === 0
          ? t('change.same')
          : t('change.flat', { pct: signed(fmt, v) })
  return (
    <span className={`chip ${tone}`} title={words} data-testid="price-change">
      <span aria-hidden="true">{v === 0 ? '±0 %' : `${signed(fmt, v)} %`}</span>
      <span className="visually-hidden">{words}</span>
    </span>
  )
}

function ProductRow({
  t,
  p,
  months,
  open,
  toggle,
}: {
  t: T
  p: Product
  months: number
  open: boolean
  toggle: () => void
}) {
  const { fmt } = useLocale()
  const impact = Number(p.impact?.amount || 0)
  // «к прошлой» only when the last step says something the period change does not.
  const prev =
    p.changePct != null && changeTone(p.changePct) !== 'gray' && p.changePct !== p.periodChangePct
      ? Number(p.changePct)
      : null
  const shops = p.shops.join(', ')
  const last = p.last
  return (
    <li className="price-item" data-testid="price-product">
      <div className="price-row">
        <span className="price-cell-name">
          <span className="price-name" title={last?.desc}>
            {p.name}
          </span>
          {p.private && <span className="price-sub muted xsmall">{t('private')}</span>}
        </span>
        <span className="price-cell-shop small" title={shops}>
          {shops}
        </span>
        <span className="price-cell-last num">
          {last && (
            <>
              <span className="price-sub">{unitPrice(fmt, t, last)}</span>
              <span
                className="price-sub price-last-meta muted xsmall"
                title={`${fmt.date(last.date)} · ${last.merchant}`}
              >
                {fmt.date(last.date)} · {last.shop}
              </span>
            </>
          )}
        </span>
        <span className="price-cell-change">
          {p.periodChangePct != null && <ChangeChip t={t} pct={p.periodChangePct} />}
          {Math.abs(impact) >= 0.01 && (
            <span className="price-sub muted xsmall" data-testid="price-impact">
              {t('change.impact', { amount: `${impact > 0 ? '+' : ''}${fmt.money(impact)}` })}
            </span>
          )}
          {prev != null && (
            <span className="price-sub muted xsmall">
              {t('change.prev', { pct: signed(fmt, prev) })}
            </span>
          )}
        </span>
        <span className="price-cell-count num small">
          <span className="price-count-label">{t('count.label', { count: p.purchases })}</span>
          <span className="price-count-num">{p.purchases}</span>
        </span>
        <button
          type="button"
          className="btn ghost price-cell-hist"
          onClick={toggle}
          aria-expanded={open}
          data-testid="price-open"
        >
          {open ? t('hist.close') : t('hist.open')}
        </button>
      </div>
      {open && <History t={t} productKey={p.key} months={months} />}
    </li>
  )
}

// The prices the sparkline draws: per kg/l when every purchase has one (one unit), else per piece
// — a line that mixes the two jumps between them. `unit` is the base unit the values are in, null
// for per-piece prices, so the caption names what it plots.
export function sparkValues(rows: readonly Purchase[]): {
  values: number[]
  unit: Unit | null
} {
  const unit = unitOf(rows[0]?.baseUnit)
  const base = !!unit && rows.every((r) => r.basePrice && unitOf(r.baseUnit) === unit)
  return {
    values: rows.map((r) => Number(amountOf(base ? r.basePrice : r.unitPrice))),
    unit: base ? unit : null,
  }
}

// Sparkline of the prices over time (equal steps; the table has the dates), with its lowest and
// highest price as a caption. A price that never changed is said in words: a flat line alone looks
// like a stray divider.
function Spark({ t, values, unit }: { t: T; values: number[]; unit: Unit | null }) {
  const { fmt } = useLocale()
  if (values.length < 2) return null
  // Per kg/l prices carry their unit, the same way the table's «per kg/l» column writes them.
  const money = (v: number) => `${fmt.money(v)}${unit ? t(`per.${unit}`) : ''}`
  const lo = Math.min(...values)
  const hi = Math.max(...values)
  if (hi === lo)
    return (
      <p className="muted xsmall price-spark-flat" data-testid="price-spark-flat">
        {t('hist.flat', { price: money(lo) })}
      </p>
    )
  const pts = values
    .map((v, i) => `${(i / (values.length - 1)) * 100},${36 - ((v - lo) / (hi - lo)) * 32}`)
    .join(' ')
  return (
    <figure className="price-spark-wrap" data-testid="price-spark">
      <svg
        className="price-spark"
        viewBox="0 0 100 40"
        preserveAspectRatio="none"
        aria-hidden="true"
      >
        <polyline
          points={pts}
          fill="none"
          stroke="currentColor"
          strokeWidth="1.5"
          vectorEffect="non-scaling-stroke"
        />
      </svg>
      <figcaption className="muted xsmall">
        {t('hist.range', { lo: money(lo), hi: money(hi) })}
      </figcaption>
    </figure>
  )
}

// lastByShop answers «где дешевле»: each shop's latest price, cheapest first — per kg/l when every
// purchase states one of the same unit (as the sparkline), else per piece.
export function lastByShop(
  rows: readonly Purchase[],
): { shop: string; value: number; unit: Unit | null }[] {
  const { unit } = sparkValues(rows)
  const last = new Map<string, Purchase>()
  for (const r of rows) last.set(r.shop, r) // oldest first: the last write is the latest
  return [...last.entries()]
    .map(([shop, r]) => ({
      shop,
      value: Number(amountOf(unit ? r.basePrice : r.unitPrice)),
      unit,
    }))
    .sort((a, b) => a.value - b.value)
}

function History({ t, productKey, months }: { t: T; productKey: string; months: number }) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const q = useQuery(PriceService.method.getPriceProduct, { key: productKey, months })
  if (q.isPending) return <p className="muted small">{t('loading')}</p>
  if (q.isError)
    return (
      <div className="notice error" role="alert">
        {t('error', { reason: errorText(q.error) })}
      </div>
    )
  const rows = q.data.product?.purchasesList ?? []
  // The «per kg/l» column only when a purchase has such a price.
  const withBase = rows.some((r) => r.basePrice && unitOf(r.baseUnit))
  const shops = lastByShop(rows)
  return (
    <div className="price-hist" data-testid="price-history">
      <Spark t={t} {...sparkValues(rows)} />
      {shops.length > 1 && (
        <p className="small price-best" data-testid="price-by-shop">
          {t('hist.byShop')}{' '}
          {shops
            .map((s) => `${s.shop} ${fmt.money(s.value)}${s.unit ? t(`per.${s.unit}`) : ''}`)
            .join(' · ')}
        </p>
      )}
      <table className="table">
        <thead>
          <tr>
            <th>{t('hist.date')}</th>
            <th>{t('hist.merchant')}</th>
            <th className="num">{t('hist.qty')}</th>
            <th className="num">{t('hist.unit')}</th>
            {withBase && <th className="num">{t('hist.base')}</th>}
          </tr>
        </thead>
        <tbody>
          {rows.map((r, i) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: one receipt may list a product twice.
            <tr key={`${r.sourceId}:${i}`}>
              <td>{fmt.date(r.date)}</td>
              <td title={r.merchant}>
                {r.shop}
                <span className="muted xsmall"> · {t(`hist.source.${sourceOf(r)}`)}</span>
              </td>
              <td className="num">{fmt.number(Number(r.qty))}</td>
              <td className="num">{fmt.money(amountOf(r.unitPrice))}</td>
              {withBase && (
                <td className="num">
                  <BasePrice t={t} p={r} />
                </td>
              )}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}
