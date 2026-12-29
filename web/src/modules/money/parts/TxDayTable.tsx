import { type Ref, useMemo } from 'react'
import { useAgentChanges } from '../../../app/agentRuns.tsx'
import type { Account, Transaction } from '../../../gen/lifeholder/finance/v1/finance_pb.ts'
import { INTL_LOCALE } from '../../../i18n/format.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { Amount } from '../../../ui/kit/Amount.tsx'
import { Chip } from '../../../ui/kit/Chip.tsx'
import { Checkbox } from '../../../ui/kit/Toggle.tsx'
import { useHiddenLabel } from '../hideMessages.ts'
import { messages } from '../i18n.ts'
import { amountOf, isShared, tagName, txTitle } from '../queries.ts'
import { accountShort, type Categories } from '../shared.tsx'
import { txMessages } from '../txMessages.ts'
import { useDayLabel } from './dayLabel.ts'
import { groupByDay } from './days.ts'
import s from './TxDayTable.module.css'

export interface TxDayTableProps {
  items: readonly Transaction[]
  cats: Categories
  accounts: ReadonlyMap<string, Account>
  // The booking open in the drawer, and the keyboard cursor (J/K) when the drawer is closed.
  openId: string | null
  cursorId: string | null
  selected: ReadonlySet<string>
  withYear: boolean
  // The list has pages not loaded yet: its last day's count and sum are of the loaded rows.
  hasMore?: boolean
  onOpen: (id: string) => void
  onCursor: (id: string) => void
  onToggle: (id: string) => void
  onToggleAll: () => void
  tableRef?: Ref<HTMLTableElement>
}

// The transactions table of money/money-transactions.html: one <tbody> per booking day under a
// header with the day's count and sum, a checkbox column for the bulk bar, and the row's title
// button as its single tab stop (roving tabindex). Narrow containers (a phone, a page beside a
// docked panel) turn the rows into cards: icon, title with the category under it, amount
// (mobile/mobile-money.html), 44 px or more each.
export function TxDayTable({
  items,
  cats,
  accounts,
  openId,
  cursorId,
  selected,
  withYear,
  hasMore = false,
  onOpen,
  onCursor,
  onToggle,
  onToggleAll,
  tableRef,
}: TxDayTableProps) {
  const t = useT(txMessages)
  const tm = useT(messages)
  const { locale } = useLocale()
  const changed = useAgentChanges().records
  const hiddenLabel = useHiddenLabel()
  const days = useMemo(() => groupByDay(items, hasMore), [items, hasMore])
  const fmtShort = useMemo(
    () =>
      new Intl.DateTimeFormat(INTL_LOCALE[locale], {
        day: '2-digit',
        month: '2-digit',
        ...(withYear ? { year: '2-digit' as const } : {}),
      }),
    [locale, withYear],
  )
  const dayLabel = useDayLabel(withYear)
  const tabStop = items.some((x) => x.id === cursorId) ? cursorId : (items[0]?.id ?? null)
  const all = items.length > 0 && items.every((x) => selected.has(x.id))
  const some = !all && items.some((x) => selected.has(x.id))

  return (
    <div className={s.wrap}>
      <table className={s.table} ref={tableRef} data-testid="tx-table">
        <thead>
          <tr>
            <th className={s.cSelect}>
              <Checkbox
                aria-label={t('col.selectAll')}
                isSelected={all}
                isIndeterminate={some}
                onChange={onToggleAll}
                data-testid="tx-select-all"
              />
            </th>
            <th className={s.cDate}>{t('col.date')}</th>
            <th className={s.cWho}>{t('col.who')}</th>
            <th className={s.cCat}>{t('col.category')}</th>
            <th className={s.cAcct}>{t('col.account')}</th>
            <th className={s.cAmt}>{t('col.amount')}</th>
          </tr>
        </thead>
        {days.map((day) => (
          <tbody key={day.date} data-testid="tx-day" data-date={day.date}>
            <tr className={s.day}>
              <th colSpan={6} scope="rowgroup">
                <span className={s.dayInner}>
                  <span className={s.dayName}>{dayLabel(day.date)}</span>
                  <span className={s.dayCount} title={t('day.count', { n: day.items.length })}>
                    {day.items.length}
                    {day.partial ? '+' : ''}
                  </span>
                  <span
                    className={s.daySum}
                    data-testid="tx-day-sum"
                    title={day.partial ? t('day.partialHint') : t('day.sumHint')}
                  >
                    <Amount value={day.sum} currency={day.currency} sign="always" tone="none" />
                    {day.mixed && <span className={s.dayMixed}> {t('day.mixed')}</span>}
                    {day.partial && <span className={s.dayMixed}> {t('day.partial')}</span>}
                  </span>
                </span>
              </th>
            </tr>
            {day.items.map((x) => {
              const acc = accounts.get(x.accountId)
              const accLabel = acc ? accountShort(acc) : x.accountName
              const who = txTitle(x)
              const purpose = who === x.purpose ? '' : x.purpose
              const a = amountOf(x)
              const isSel = selected.has(x.id)
              const tag = tagName(x.taxTag)
              return (
                <tr
                  key={x.id}
                  data-id={x.id}
                  className={s.row}
                  data-open={x.id === openId ? '' : undefined}
                  data-cursor={x.id === cursorId ? '' : undefined}
                  data-selected={isSel ? '' : undefined}
                  data-agent-changed={changed.has(`transaction:${x.id}`) ? '' : undefined}
                  aria-current={x.id === openId ? 'true' : undefined}
                  onClick={() => onOpen(x.id)}
                >
                  {/* biome-ignore lint/a11y/useKeyWithClickEvents: the click only keeps the row from opening; the checkbox handles keys. */}
                  <td className={s.cSelect} onClick={(e) => e.stopPropagation()}>
                    <Checkbox
                      aria-label={`${t('col.select')}: ${who}`}
                      isSelected={isSel}
                      onChange={() => onToggle(x.id)}
                      data-testid="tx-select"
                      data-id={x.id}
                    />
                  </td>
                  <td className={s.cDate}>
                    {fmtShort.format(new Date(`${x.bookingDate}T00:00:00`))}
                  </td>
                  <td className={s.cWho}>
                    <div className={s.who}>
                      <span className={s.icon} aria-hidden="true">
                        {(who.trim()[0] ?? '·').toLocaleUpperCase(locale)}
                      </span>
                      <button
                        type="button"
                        className={s.pick}
                        data-testid="tx-row"
                        data-id={x.id}
                        title={purpose ? `${who}\n${purpose}` : who}
                        tabIndex={x.id === tabStop ? 0 : -1}
                        onFocus={() => onCursor(x.id)}
                        onClick={(e) => {
                          e.stopPropagation()
                          onOpen(x.id)
                        }}
                      >
                        <span className={s.title}>{who}</span>
                        <span className={s.sub}>
                          {purpose && <span className={s.purpose}>{purpose}</span>}
                          <span className={s.subAcct}>{accLabel}</span>
                        </span>
                        <span className={s.catNarrow}>
                          <CategoryLabel tx={x} cats={cats} />
                        </span>
                      </button>
                    </div>
                  </td>
                  <td className={s.cCat}>
                    <span className={s.catCell}>
                      <CategoryLabel tx={x} cats={cats} />
                      {tag && <Chip tone="outline">{tm(`tag.${tag}`)}</Chip>}
                      {hiddenLabel(x) && (
                        <span data-testid="tx-hidden-mark">
                          <Chip tone="private">{hiddenLabel(x)}</Chip>
                        </span>
                      )}
                      {x.receiptCount > 0 && (
                        <span data-testid="tx-has-receipt">
                          <Chip tone="neutral">{tm('list.hasReceipt')}</Chip>
                        </span>
                      )}
                    </span>
                  </td>
                  <td className={s.cAcct} title={x.accountName}>
                    {isShared(x) ? <Chip tone="neutral">{accLabel}</Chip> : accLabel}
                  </td>
                  <td className={s.cAmt}>
                    <Amount
                      value={a.amount}
                      currency={a.currency}
                      sign="always"
                      tone={x.isTransfer ? 'muted' : 'auto'}
                    />
                  </td>
                </tr>
              )
            })}
          </tbody>
        ))}
      </table>
    </div>
  )
}

// The category of a row: its name, «Перевод», «не задана» with the guess, or «определяется…».
function CategoryLabel({ tx, cats }: { tx: Transaction; cats: Categories }) {
  const tm = useT(messages)
  if (tx.isTransfer && !tx.category) return <Chip tone="neutral">{tm('cat.transfer')}</Chip>
  if (tx.category) {
    const name = cats.name(tx.category)
    return (
      <span className={s.cat} title={`${name} (${cats.german(tx.category)})`}>
        {name.split(' · ').pop()}
      </span>
    )
  }
  if (tx.needsReview) {
    const guess = tx.suggestedCategory ? cats.name(tx.suggestedCategory) : undefined
    return (
      <span className={s.cat} title={guess ? tm('cat.suggestedShort', { name: guess }) : undefined}>
        <Chip tone="warn">{tm('cat.none')}</Chip>
        {guess && (
          <span className={s.guess}>
            {' '}
            {tm('cat.suggestedShort', { name: guess.split(' · ').pop() ?? guess })}
          </span>
        )}
      </span>
    )
  }
  return <span className={s.pending}>{tm('cat.pending')}</span>
}
