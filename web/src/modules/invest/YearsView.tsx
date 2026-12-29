import './YearsView.css'
import type { UseQueryResult } from '@tanstack/react-query'
import { useLayoutEffect, useRef } from 'react'
import type { Money } from '../../gen/lifeholder/common/v1/money_pb.ts'
import type {
  GetInvestYearsResponse,
  InvestYear,
} from '../../gen/lifeholder/invest/v1/invest_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { messages } from './i18n.ts'
import { num } from './queries.ts'

const n = (v: Money | undefined) => num(v)

// What came into the depot in a year: money for buys less what sales brought in, the value of
// shares that arrived by transfer less those that left, and the shares a share plan vested (wage
// paid in shares) less those sold or withheld for the tax at vest — the net vest. The
// sell-to-cover sales are not in sold (their proceeds paid the wage tax), only under the vest.
function newMoney(r: InvestYear): number {
  return (
    n(r.bought) -
    n(r.sold) +
    n(r.transfersIn) -
    n(r.transfersOut) +
    n(r.vested) -
    n(r.vestSoldToCover) -
    n(r.vestWithheld)
  )
}

// The change of a year's value: against the previous year end (zero before the first year), only
// when both ends are fully priced — a value at cost says nothing about the market. gain is the
// change without what was put in that year (newMoney: buys − sales + transfers in − out + the net
// vests); null when a transfer of the year has no known value.
function changeOf(rows: InvestYear[], i: number): { change: number; gain: number | null } | null {
  const row = rows[i]
  if (!row || row.atCost > 0) return null
  const prev = rows[i + 1]
  if (prev && prev.atCost > 0) return null
  const change = n(row.valueEur) - (prev ? n(prev.valueEur) : 0)
  return { change, gain: row.transfersUnpriced > 0 ? null : change - newMoney(row) }
}

// «По годам»: one row per calendar year since the first transaction, newest first, with a totals
// row. A year opens the income view of that year. On a phone the table scrolls sideways with the
// year column pinned.
export function YearsView({
  years,
  selected,
  onOpen,
}: {
  years: UseQueryResult<GetInvestYearsResponse>
  selected: number
  onOpen: (year: number) => void
}) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const errorText = useDescribeError(messages)
  // Narrower than the table (a phone, a laptop beside the aside), each year is a card whose
  // figures carry their column's name (invest.css): every cell gets its header as data-label.
  const table = useRef<HTMLTableElement>(null)
  useLayoutEffect(() => {
    const tb = table.current
    if (!tb) return
    const heads = [...(tb.tHead?.rows[0]?.cells ?? [])].map((c) => c.textContent ?? '')
    for (const sec of [...tb.tBodies, ...(tb.tFoot ? [tb.tFoot] : [])]) {
      for (const row of sec.rows) {
        ;[...row.cells].forEach((c, i) => {
          if (i > 0) c.dataset.label = heads[i] ?? ''
        })
      }
    }
  })
  if (years.isPending) {
    return (
      <div className="card empty" role="status">
        {t('years.loading')}
      </div>
    )
  }
  if (years.isError) {
    return (
      <div className="notice error" role="alert" data-testid="years-error">
        <span className="iyv-error-text">
          {t('years.error', { reason: errorText(years.error) })}
        </span>
        <button type="button" className="btn" onClick={() => void years.refetch()}>
          {t('retry')}
        </button>
      </div>
    )
  }
  const rows = years.data.items
  if (rows.length === 0) {
    return (
      <div className="card empty" data-testid="years-empty">
        {t('years.empty')}
      </div>
    )
  }
  const withheldKnown = years.data.withholding
  // The Vorabpauschale has its own column only without the withheld one (it then sits under the
  // tax withheld) and when some year has one.
  const vpColumn = !withheldKnown && rows.some((r) => n(r.vorabpauschale) !== 0)
  const money = (v: number | Money | undefined) =>
    fmt.money(typeof v === 'number' ? v.toFixed(2) : (v?.amount ?? '0'))
  const signed = (v: number) => `${v > 0 ? '+' : ''}${money(v)}`
  const sum = (f: (r: InvestYear) => Money | undefined) => rows.reduce((acc, r) => acc + n(f(r)), 0)
  const total = {
    bought: sum((r) => r.bought),
    sold: sum((r) => r.sold),
    tin: sum((r) => r.transfersIn),
    tout: sum((r) => r.transfersOut),
    vested: sum((r) => r.vested),
    vestSold: sum((r) => r.vestSoldToCover),
    vestHeld: sum((r) => r.vestWithheld),
    vests: rows.reduce((acc, r) => acc + r.vestedCount, 0),
    transfers: rows.reduce((acc, r) => acc + r.transfersInCount + r.transfersOutCount, 0),
    unpriced: rows.reduce((acc, r) => acc + r.transfersUnpriced, 0),
    dividends: sum((r) => r.dividends),
    wht: sum((r) => r.foreignTaxPaid),
    realized: sum((r) => r.realized),
    vp: sum((r) => r.vorabpauschale),
    withheld: sum((r) => r.withheld),
  }
  // «куплено X», «продано Y»: the parts of the net invested, under it.
  const flows = (bought: number, sold: number) => (
    <>
      {bought !== 0 && (
        <div className="muted xsmall inv-sub">
          {t('years.boughtSub', { amount: money(bought) })}
        </div>
      )}
      {sold !== 0 && (
        <div className="muted xsmall inv-sub">{t('years.soldSub', { amount: money(sold) })}</div>
      )}
    </>
  )
  const transfers = (
    tin: number,
    tout: number,
    count: number,
    unpriced: number,
    atMarket: number,
    testid?: string,
  ) =>
    count === 0 ? (
      <td className="r num" data-testid={testid}>
        <span className="muted">—</span>
      </td>
    ) : (
      <td className="r num" data-testid={testid}>
        {money(tin)}
        {tout !== 0 && (
          <div className="muted xsmall inv-sub">
            {t('years.transferOut', { amount: money(tout) })}
          </div>
        )}
        {unpriced > 0 && (
          <div className="muted xsmall inv-sub" title={t('years.unpricedHint')}>
            {t('years.unpriced', { n: unpriced })}
          </div>
        )}
        {atMarket > 0 && (
          <div className="muted xsmall inv-sub" title={t('years.atMarketHint')}>
            {t('years.atMarket', { n: atMarket })}
          </div>
        )}
      </td>
    )
  // The share plan's column only when some year has a vest or a sale or withholding for its tax (the
  // plan may sell to cover in the January after a December vest: those proceeds are in no other
  // column).
  const vestColumn = rows.some(
    (r) => r.vestedCount > 0 || n(r.vestSoldToCover) !== 0 || n(r.vestWithheld) !== 0,
  )
  const vests = (value: number, sold: number, held: number, count: number, testid?: string) => (
    <td className="r num" data-testid={testid}>
      {count === 0 && sold === 0 && held === 0 ? (
        <span className="muted">—</span>
      ) : (
        <>
          {money(value)}
          {sold !== 0 && (
            <div className="muted xsmall inv-sub" title={t('years.vestSoldHint')}>
              {t('years.vestSold', { amount: money(sold) })}
            </div>
          )}
          {held !== 0 && (
            <div className="muted xsmall inv-sub">
              {t('years.vestHeld', { amount: money(held) })}
            </div>
          )}
        </>
      )}
    </td>
  )
  return (
    <section className="card" aria-label={t('view.years')} data-testid="years-card">
      <p className="muted small iyv-intro">{t('years.intro')}</p>
      <div className="tblwrap inv-years-wrap">
        <table className="table inv-years" data-testid="years-table" ref={table}>
          <thead>
            <tr>
              <th>{t('years.year')}</th>
              <th className="r" title={vestColumn ? t('years.netHint') : undefined}>
                {t('years.net')}
              </th>
              {vestColumn && (
                <th className="r" title={t('years.vestedHint')}>
                  {t('years.vested')}
                </th>
              )}
              <th className="r">{t('years.transfers')}</th>
              <th className="r">{t('years.dividends')}</th>
              <th className="r">{t('years.realized')}</th>
              {withheldKnown && <th className="r">{t('years.withheld')}</th>}
              {vpColumn && <th className="r">Vorabpauschale</th>}
              <th className="r">{t('years.exemption')}</th>
              <th className="r">{t('years.value')}</th>
              <th className="r">{t('years.change')}</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r, i) => {
              const net = n(r.bought) - n(r.sold)
              const ch = changeOf(rows, i)
              const allAtCost = r.positions > 0 && r.atCost === r.positions
              return (
                <tr
                  key={r.year}
                  className={r.year === selected ? 'sel' : undefined}
                  data-testid={`years-row-${r.year}`}
                >
                  <th scope="row">
                    <button
                      type="button"
                      className="btn link iyv-inline-link"
                      title={t('years.open', { year: r.year })}
                      aria-label={t('years.open', { year: r.year })}
                      data-testid={`years-open-${r.year}`}
                      onClick={() => onOpen(r.year)}
                    >
                      {r.year}
                    </button>
                    {r.current && <div className="muted xsmall">{t('years.current')}</div>}
                  </th>
                  <td className="r num" data-testid={`years-net-${r.year}`}>
                    {money(net)}
                    {flows(n(r.bought), n(r.sold))}
                  </td>
                  {vestColumn &&
                    vests(
                      n(r.vested),
                      n(r.vestSoldToCover),
                      n(r.vestWithheld),
                      r.vestedCount,
                      `years-vested-${r.year}`,
                    )}
                  {transfers(
                    n(r.transfersIn),
                    n(r.transfersOut),
                    r.transfersInCount + r.transfersOutCount,
                    r.transfersUnpriced,
                    r.transfersAtMarket,
                    `years-transfers-${r.year}`,
                  )}
                  <td className="r num">
                    {money(r.dividends)}
                    {n(r.foreignTaxPaid) !== 0 && (
                      <div className="muted xsmall inv-sub">
                        {t('years.wht', { amount: money(r.foreignTaxPaid) })}
                      </div>
                    )}
                  </td>
                  <td className={`r num ${n(r.realized) < 0 ? 'neg' : ''}`}>
                    {signed(n(r.realized))}
                  </td>
                  {withheldKnown && (
                    <td className="r num">
                      {money(r.withheld)}
                      {n(r.vorabpauschale) !== 0 && (
                        <div className="muted xsmall inv-sub">
                          {t('years.vp', { amount: money(r.vorabpauschale) })}
                        </div>
                      )}
                    </td>
                  )}
                  {vpColumn && <td className="r num">{money(r.vorabpauschale)}</td>}
                  <td className="r num">
                    {fmt.amount(n(r.exemptionUsed), 0)} €
                    <div className="muted xsmall inv-sub">
                      {t('years.exemptionOf', { amount: fmt.amount(n(r.exemptionAllowance), 0) })}
                    </div>
                  </td>
                  <td className="r num" data-testid={`years-value-${r.year}`}>
                    {r.positions === 0 && n(r.valueEur) === 0 ? (
                      <span className="muted">—</span>
                    ) : (
                      money(r.valueEur)
                    )}
                    {allAtCost ? (
                      <div className="muted xsmall inv-sub" title={t('years.atCostAllHint')}>
                        {t('years.atCostAll')}
                      </div>
                    ) : r.atCost > 0 ? (
                      <div className="muted xsmall inv-sub" title={t('years.atCostAllHint')}>
                        {t('years.atCostSome', { n: r.atCost })}
                      </div>
                    ) : null}
                  </td>
                  <td className="r num" data-testid={`years-change-${r.year}`}>
                    {ch ? (
                      <>
                        <span className={ch.change < 0 ? 'neg' : ''}>{signed(ch.change)}</span>
                        <div
                          className="muted xsmall inv-sub"
                          title={ch.gain === null ? t('years.gainUnpriced') : t('years.gainHint')}
                        >
                          {t('years.gain', { amount: ch.gain === null ? '—' : signed(ch.gain) })}
                        </div>
                      </>
                    ) : (
                      <span className="muted" title={t('years.noChange')}>
                        —
                      </span>
                    )}
                  </td>
                </tr>
              )
            })}
          </tbody>
          <tfoot>
            <tr data-testid="years-total">
              <th scope="row">{t('years.total')}</th>
              <td className="r num">
                {money(total.bought - total.sold)}
                {flows(total.bought, total.sold)}
              </td>
              {vestColumn && vests(total.vested, total.vestSold, total.vestHeld, total.vests)}
              {transfers(total.tin, total.tout, total.transfers, total.unpriced, 0)}
              <td className="r num">
                {money(total.dividends)}
                {total.wht !== 0 && (
                  <div className="muted xsmall inv-sub">
                    {t('years.wht', { amount: money(total.wht) })}
                  </div>
                )}
              </td>
              <td className={`r num ${total.realized < 0 ? 'neg' : ''}`}>
                {signed(total.realized)}
              </td>
              {withheldKnown && (
                <td className="r num">
                  {money(total.withheld)}
                  {total.vp !== 0 && (
                    <div className="muted xsmall inv-sub">
                      {t('years.vp', { amount: money(total.vp) })}
                    </div>
                  )}
                </td>
              )}
              {vpColumn && <td className="r num">{money(total.vp)}</td>}
              <td className="r">
                <span className="muted" title={t('years.exemptionTotal')}>
                  —
                </span>
              </td>
              <td />
              <td />
            </tr>
          </tfoot>
        </table>
      </div>
      <p className="muted xsmall iyv-note">{t('years.note')}</p>
    </section>
  )
}
