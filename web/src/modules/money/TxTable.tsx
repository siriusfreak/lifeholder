import { type Ref, useMemo } from 'react'
import { useAgentChanges } from '../../app/agentRuns.tsx'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { INTL_LOCALE } from '../../i18n/format.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { type Account, type Transaction, tagName } from './financeApi.ts'
import { Amount, accountShort, type Categories, type T, TagChip } from './shared.tsx'

const INTL = INTL_LOCALE

function categoryText(tx: Transaction, t: T, cats: Categories): string {
  if (tx.isTransfer && !tx.category) return t('cat.transfer')
  if (tx.category) return cats.name(tx.category)
  if (tx.needsReview) return t('cat.none')
  return t('cat.pending')
}

function CategoryCell({ tx, t, cats }: { tx: Transaction; t: T; cats: Categories }) {
  if (tx.isTransfer && !tx.category) return <span className="chip gray">{t('cat.transfer')}</span>
  if (tx.category) {
    const name = cats.name(tx.category)
    return (
      <span className="cat-name" title={`${name} (${cats.german(tx.category)})`}>
        {name}
      </span>
    )
  }
  if (tx.needsReview) {
    const guess = tx.suggestedCategory
      ? cats.name(tx.suggestedCategory).split(' · ').pop()
      : undefined
    // The cell is narrow: the whole text, with the full category path, also as a tooltip.
    const full = tx.suggestedCategory
      ? `${t('cat.none')} · ${t('cat.suggestedShort', { name: cats.name(tx.suggestedCategory) })}`
      : t('cat.none')
    return (
      <span className="cat-name" title={full}>
        <span className="chip amber">{t('cat.none')}</span>
        {guess && (
          <span className="muted cat-guess"> {t('cat.suggestedShort', { name: guess })}</span>
        )}
      </span>
    )
  }
  return <span className="muted small">{t('cat.pending')}</span>
}

// The transactions table (Money.dc.html): one line per column, ellipsis instead of wrapping, the
// counterparty cell carries the purpose as a second line. Columns drop out by container width
// (money.css); what they showed moves into that second line. The whole row opens the drawer; the
// counterparty button is the row's single tab stop (roving tabindex), so Tab does not walk 200 rows.
export function TxTable({
  t,
  cats,
  items,
  accounts,
  selectedId,
  focusId,
  withYear,
  onOpen,
  onFocusRow,
  tableRef,
  selected,
  onToggleSelect,
  onToggleAll,
}: {
  t: T
  cats: Categories
  items: Transaction[]
  accounts: ReadonlyMap<string, Account>
  selectedId: string | null
  focusId: string | null
  withYear: boolean
  onOpen: (id: string) => void
  onFocusRow: (id: string) => void
  tableRef?: Ref<HTMLTableElement>
  // Bulk selection (§9.57): with these the table gets a checkbox column.
  selected?: ReadonlySet<string> | undefined
  onToggleSelect?: ((id: string) => void) | undefined
  onToggleAll?: (() => void) | undefined
}) {
  const { fmt, locale } = useLocale()
  // Rows an agent changed just now (the «Агент изменил…» toast) stay marked for a while.
  const changed = useAgentChanges().records
  const shortDate = useMemo(
    () =>
      new Intl.DateTimeFormat(INTL[locale], {
        day: '2-digit',
        month: '2-digit',
        // With the year it is the app's full date (fmt.date): «17.11.2026», as on every other page.
        ...(withYear ? { year: 'numeric' as const } : {}),
      }),
    [locale, withYear],
  )
  const tabStop = items.some((x) => x.id === focusId) ? focusId : (items[0]?.id ?? null)
  return (
    <div className="tblwrap">
      <table className={`table tx-table${withYear ? ' y' : ''}`} ref={tableRef}>
        <thead>
          <tr>
            {selected && (
              <th className="ops-check">
                <input
                  type="checkbox"
                  aria-label={t('list.selectAll')}
                  data-testid="tx-select-all"
                  checked={items.length > 0 && items.every((x) => selected.has(x.id))}
                  onChange={() => onToggleAll?.()}
                />
              </th>
            )}
            <th className="c-date">{t('col.date')}</th>
            <th className="c-who">{t('col.counterparty')}</th>
            <th className="c-cat">{t('col.category')}</th>
            <th className="c-tag">{t('col.tag')}</th>
            <th className="c-acc">{t('col.account')}</th>
            <th className="c-amt amt">{t('col.amount')}</th>
          </tr>
        </thead>
        <tbody>
          {items.map((x) => {
            const sel = x.id === selectedId
            const acc = accounts.get(x.accountId)
            const accLabel = acc ? accountShort(acc) : x.accountName
            const date = shortDate.format(new Date(`${x.bookingDate}T00:00:00`))
            const who = x.merchant || x.displayName || x.counterparty || x.purpose
            const tag = tagName(x.taxTag)
            const purpose = who === x.purpose ? '' : x.purpose
            return (
              // The row is a pointer shortcut; its counterparty button is the keyboard target.
              <tr
                key={x.id}
                data-id={x.id}
                data-agent-changed={changed.has(`transaction:${x.id}`) ? '' : undefined}
                className={`${sel ? 'sel' : ''}${purpose ? '' : ' one'}`}
                aria-current={sel ? 'true' : undefined}
                onClick={() => onOpen(x.id)}
              >
                {selected && (
                  // biome-ignore lint/a11y/useKeyWithClickEvents: the click only keeps the row from opening; the checkbox handles keys.
                  <td className="ops-check" onClick={(e) => e.stopPropagation()}>
                    <input
                      type="checkbox"
                      aria-label={t('list.select')}
                      data-testid="tx-select"
                      data-id={x.id}
                      checked={selected.has(x.id)}
                      onChange={() => onToggleSelect?.(x.id)}
                    />
                  </td>
                )}
                <td className="c-date num" title={fmt.date(x.bookingDate)}>
                  {date}
                </td>
                <td className="c-who">
                  <button
                    type="button"
                    className="tx-pick"
                    data-testid="tx-row"
                    data-id={x.id}
                    // Both lines are ellipsised: a long purpose is readable on hover.
                    title={purpose ? `${who}\n${purpose}` : who}
                    tabIndex={x.id === tabStop ? 0 : -1}
                    onFocus={() => onFocusRow(x.id)}
                    onClick={(e) => {
                      e.stopPropagation()
                      onOpen(x.id)
                    }}
                  >
                    <span className="who">
                      {who}
                      {x.receiptCount > 0 && (
                        <span className="chip gray tx-receipt-chip" data-testid="tx-has-receipt">
                          {t('list.hasReceipt')}
                        </span>
                      )}
                    </span>
                    <span className="tx-sub">
                      {purpose && <span className="tx-purpose">{purpose}</span>}
                      <span className="tx-extra-med">
                        {purpose ? ' · ' : ''}
                        {accLabel}
                        {tag ? ` · ${t(`tag.${tag}`)}` : ''}
                      </span>
                      <span className="tx-extra-narrow">
                        {categoryText(x, t, cats)} · {date} · {accLabel}
                      </span>
                    </span>
                  </button>
                </td>
                <td className="c-cat">
                  <CategoryCell tx={x} t={t} cats={cats} />
                </td>
                <td className="c-tag">
                  <TagChip tag={tag} t={t} />
                </td>
                <td className="c-acc">
                  {x.visibility === Visibility.HOUSEHOLD ? (
                    <span className="chip gray tx-account" title={x.accountName}>
                      {accLabel}
                    </span>
                  ) : (
                    <span className="tx-account" title={x.accountName}>
                      {accLabel}
                    </span>
                  )}
                </td>
                <td className="c-amt amt">
                  <Amount
                    amount={x.amount?.amount ?? '0'}
                    currency={x.amount?.currency ?? 'EUR'}
                    transfer={x.isTransfer}
                  />
                </td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}
