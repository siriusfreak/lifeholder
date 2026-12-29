import { Fragment, type ReactNode, useCallback, useId, useMemo, useRef, useState } from 'react'
import { INTL_LOCALE } from '../../i18n/format.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../icons.tsx'
import { useListKeyboard } from '../useListKeyboard.ts'
import { Button, IconButton } from './Button.tsx'
import { Chip, type ChipTone } from './Chip.tsx'
import { KbdHints } from './Kbd.tsx'
import { kitMessages } from './messages.ts'
import { SegmentedControl } from './SegmentedControl.tsx'
import { Checkbox } from './Toggle.tsx'
import './RecordTracker.css'

// The record tracker (PLAN §2.3 template 5, obligations/obligations-subscriptions.html,
// mobile/mobile-money.html): «требует действия» on top, the key figures, the agent's proposals for
// the hub, then the records themselves, with an optional column at the right (a calendar). The
// parts are separate so a page leaves out what it has none of; RecordTracker only lays them out.

export interface RecordTrackerProps {
  // ActionStrip: what needs a decision now.
  actions?: ReactNode
  // KpiStrip.
  kpis?: ReactNode
  // ProposalsInbox: the agent's open plans of this hub.
  proposals?: ReactNode
  // RecordList (with its toolbar).
  list: ReactNode
  // The right column (320px from a wide page, under the list below that).
  aside?: ReactNode
  testId?: string
}

export function RecordTracker({
  actions,
  kpis,
  proposals,
  list,
  aside,
  testId,
}: RecordTrackerProps) {
  return (
    // The outer box is the size container the layout reads (an element cannot query itself).
    <div className="kit-record-tracker-frame" data-testid={testId}>
      <div className="kit-record-tracker" data-aside={aside ? '' : undefined}>
        <div className="kit-record-tracker-main">
          {actions}
          {kpis}
          {proposals}
          {list}
        </div>
        {aside && <div className="kit-record-tracker-aside">{aside}</div>}
      </div>
    </div>
  )
}

// ---- «Требует действия» ----

export interface ActionItem {
  id: string
  // What kind of thing it is, or how soon («до 5 дек.», «Складчина», «Цена»).
  chip: { label: string; tone: ChipTone }
  text: ReactNode
  amount?: ReactNode
  // A deadline that is close: the red bar at the left.
  urgent?: boolean
  // The one thing to do («Решить», «Напомнить», «Открыть»).
  action: { label: string; onPress: () => void; isDisabled?: boolean }
  // A second, quieter one («Скрыть»).
  dismiss?: { label: string; onPress: () => void; isDisabled?: boolean }
}

export interface ActionStripProps {
  title?: string
  items: readonly ActionItem[]
  // When the checks last ran («проверено в 06:00»).
  stamp?: ReactNode
  // «Проверить сейчас»: runs the module's checks.
  onCheck?: () => void
  checking?: boolean
  checkLabel?: string
  testId?: string
}

// The compact rows of what needs a decision (ds.css .astrip): a chip, one line of text, the amount
// and one button. Nothing to do: the strip is not shown at all.
export function ActionStrip({
  title,
  items,
  stamp,
  onCheck,
  checking,
  checkLabel,
  testId,
}: ActionStripProps) {
  const t = useT(kitMessages)
  const id = useId()
  // Nothing to do: no strip, unless it runs the checks (then its head says all is done).
  if (items.length === 0 && !onCheck) return null
  return (
    <section className="kit-record-tracker-strip" aria-labelledby={id} data-testid={testId}>
      <header className="kit-record-tracker-strip-head">
        <h2 id={id} className="kit-record-tracker-h">
          {title ?? t('kit.tracker.actions')}
        </h2>
        {items.length > 0 ? (
          <span className="kit-record-tracker-count">{items.length}</span>
        ) : (
          <span className="kit-record-tracker-hint">{t('kit.tracker.nothing')}</span>
        )}
        <span className="kit-record-tracker-end">
          {stamp && (
            <span className="kit-record-tracker-stamp">
              <Icon name="clock" size={14} />
              {stamp}
            </span>
          )}
          {onCheck && (
            <Button
              size="sm"
              variant="ghost"
              isDisabled={checking === true}
              onPress={onCheck}
              data-testid={testId ? `${testId}-check` : undefined}
            >
              <Icon name="refresh" size={14} />
              {checkLabel ?? t('kit.tracker.check')}
            </Button>
          )}
        </span>
      </header>
      {items.length > 0 && (
        <ul className="kit-record-tracker-strip-rows">
          {items.map((a) => (
            <li
              key={a.id}
              className="kit-record-tracker-strip-row"
              data-urgent={a.urgent ? '' : undefined}
              data-testid="action-item"
            >
              <Chip tone={a.chip.tone}>{a.chip.label}</Chip>
              <span className="kit-record-tracker-strip-text">{a.text}</span>
              {a.amount && <span className="kit-record-tracker-amount">{a.amount}</span>}
              <span className="kit-record-tracker-strip-act">
                {a.dismiss && (
                  <Button
                    size="sm"
                    variant="ghost"
                    isDisabled={a.dismiss.isDisabled === true}
                    onPress={a.dismiss.onPress}
                  >
                    {a.dismiss.label}
                  </Button>
                )}
                <Button
                  size="sm"
                  isDisabled={a.action.isDisabled === true}
                  onPress={a.action.onPress}
                >
                  {a.action.label}
                </Button>
              </span>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

// ---- the agent's proposals ----

export interface ProposalsInboxProps {
  count: number
  title?: string
  // What a batch approval leaves out («C3 принимается только по одному»).
  hint?: ReactNode
  // «Принять все C1 и C2 (1)»: absent when nothing can go in one batch.
  batch?: { label: string; onPress: () => void; isDisabled?: boolean }
  // The plan cards (DecisionCard).
  children: ReactNode
  testId?: string
}

// The agent's open plans for the records of this hub (ds.css .decision-group): a heading with the
// count, what a batch takes, and the cards. No plans: nothing is shown.
export function ProposalsInbox({
  count,
  title,
  hint,
  batch,
  children,
  testId,
}: ProposalsInboxProps) {
  const t = useT(kitMessages)
  const id = useId()
  if (count === 0) return null
  return (
    <section className="kit-record-tracker-proposals" aria-labelledby={id} data-testid={testId}>
      <header className="kit-record-tracker-proposals-head">
        <h2 id={id} className="kit-record-tracker-h">
          {title ?? t('kit.tracker.proposals')}
        </h2>
        <span className="kit-record-tracker-badge">{count}</span>
        {hint && <span className="kit-record-tracker-hint">{hint}</span>}
        {batch && (
          <span className="kit-record-tracker-end">
            <Button
              size="sm"
              isDisabled={batch.isDisabled === true}
              onPress={batch.onPress}
              data-testid={testId ? `${testId}-batch` : undefined}
            >
              {batch.label}
            </Button>
          </span>
        )}
      </header>
      <div className="kit-record-tracker-proposals-cards">{children}</div>
    </section>
  )
}

// ---- the records ----

export interface RecordColumn<T> {
  id: string
  label: string
  render: (row: T) => ReactNode
  // Right-aligned figures (an amount).
  align?: 'end'
  // The share of the row it takes: a figure, a date, a chip (default md).
  width?: 'xs' | 'sm' | 'md' | 'lg'
  // A column that matters less goes first when the list narrows (beside a docked drawer); on a
  // phone every column but the amount folds into the card's lines.
  priority?: 'low'
  // The header sorts by it (the page sorts the rows).
  sortable?: boolean
}

// A row's decision buttons: small at the row's end on a wide list, big under the card on a phone.
export interface RecordDecision {
  label: string
  onPress: () => void
  primary?: boolean
  isDisabled?: boolean
  testId?: string
}

export interface RecordGroup<T> {
  id: string
  // No label: the rows come without a header (the main group above «Завершаются»).
  label?: ReactNode
  // Its count or sum, at the header's end.
  meta?: ReactNode
  rows: readonly T[]
}

export type GroupUnit = 'day' | 'month'

export interface RecordSort {
  column: string
  dir: 'asc' | 'desc'
}

export type ListDensity = 'comfortable' | 'compact'

export interface RecordListProps<T> {
  label: string
  rows: readonly T[]
  rowKey: (row: T) => string
  // The title column: its header, the name, the line under it and the icon before it.
  titleLabel: string
  title: (row: T) => ReactNode
  sub?: (row: T) => ReactNode
  lead?: (row: T) => ReactNode
  // The record's name in words, for its checkbox («Выбрать: Netflix»); the open button is named
  // by what it shows (the title and the line under it).
  rowName: (row: T) => string
  columns?: readonly RecordColumn<T>[]
  // Explicit groups, or rows grouped by a date (the next charge, a deadline) per day or month.
  groups?: readonly RecordGroup<T>[]
  groupBy?: {
    date: (row: T) => string | undefined
    unit: GroupUnit
    meta?: (rows: readonly T[]) => ReactNode
  }
  // The record open in the drawer; onOpen opens one (a click, ↵, J/K while one is open).
  openId?: string | null
  onOpen: (id: string) => void
  // X selects rows for a bulk action; without onToggle there are no checkboxes.
  selected?: ReadonlySet<string>
  onToggle?: (id: string) => void
  onToggleAll?: () => void
  decisions?: (row: T) => readonly RecordDecision[] | undefined
  // A row's details unfolded under it (the shares of a pooled subscription).
  expand?: (row: T) => ReactNode | null
  menu?: (row: T) => ReactNode
  tone?: (row: T) => 'agent' | 'attn' | 'dim' | undefined
  // More data-* attributes of a row ({ decision: 'pending' } → data-decision), for a check that
  // reads a record's state off its row.
  rowData?: (row: T) => Readonly<Record<string, string | undefined>>
  sort?: RecordSort
  onSort?: (sort: RecordSort) => void
  // Search, filters and the like above the list; density adds «Комфортно / Плотно».
  toolbar?: ReactNode
  density?: { value: ListDensity; onChange: (d: ListDensity) => void }
  // Shown instead of the rows (loading, an error, empty).
  status?: ReactNode
  // The summary line under the list («8 активных · итог в месяц 229,53 €»).
  foot?: ReactNode
  keyboard?: boolean
  testId?: string
  rowTestId?: string
}

function dataAttrs(
  d: Readonly<Record<string, string | undefined>> | undefined,
): Record<string, string | undefined> {
  const out: Record<string, string | undefined> = {}
  for (const [k, v] of Object.entries(d ?? {})) out[`data-${k}`] = v
  return out
}

// isoGroupKey is the day or month an ISO date falls in ('' without a date).
export function isoGroupKey(date: string | undefined, unit: GroupUnit): string {
  if (!date) return ''
  return unit === 'month' ? date.slice(0, 7) : date.slice(0, 10)
}

// groupRows puts the rows into day or month groups, in the order the rows come in; the rows
// without a date form the last group.
export function groupRows<T>(
  rows: readonly T[],
  date: (row: T) => string | undefined,
  unit: GroupUnit,
): { key: string; rows: T[] }[] {
  const out: { key: string; rows: T[] }[] = []
  const byKey = new Map<string, { key: string; rows: T[] }>()
  for (const r of rows) {
    const key = isoGroupKey(date(r), unit)
    let g = byKey.get(key)
    if (!g) {
      g = { key, rows: [] }
      byKey.set(key, g)
      if (key !== '') out.push(g)
    }
    g.rows.push(r)
  }
  const none = byKey.get('')
  if (none) out.push(none)
  return out
}

function useGroupLabel(unit: GroupUnit | undefined) {
  const { locale } = useLocale()
  const t = useT(kitMessages)
  return useMemo(() => {
    const lang = INTL_LOCALE[locale]
    // «Декабрь 2026», not «декабрь 2026 г.»: the month on its own is in the nominative.
    const month = new Intl.DateTimeFormat(lang, { month: 'long' })
    const day = new Intl.DateTimeFormat(lang, { weekday: 'short', day: 'numeric', month: 'long' })
    return (key: string): string => {
      if (key === '') return t('kit.tracker.noDate')
      if (unit === 'month') {
        const s = month.format(new Date(`${key}-01T00:00:00`))
        return `${s.charAt(0).toLocaleUpperCase(lang)}${s.slice(1)} ${key.slice(0, 4)}`
      }
      return day.format(new Date(`${key}T00:00:00`))
    }
  }, [locale, t, unit])
}

const rowSelector = (id: string) => `[data-record-open="${CSS.escape(id)}"]`

// The list of records (ds.css .dt with the tracker's rows, obligations-subscriptions.html): a
// table whose title cell is the row's one tab stop (a button that opens the record), J/K move a
// cursor (or the open record), ↵ opens, X selects. It folds into cards by its own width: beside a
// docked drawer the low-priority columns go, on a phone each row is a card of 44px and more with
// its decisions as big buttons under it.
export function RecordList<T>({
  label,
  rows,
  rowKey,
  titleLabel,
  title,
  sub,
  lead,
  rowName,
  columns = [],
  groups,
  groupBy,
  openId = null,
  onOpen,
  selected,
  onToggle,
  onToggleAll,
  decisions,
  expand,
  menu,
  tone,
  rowData,
  sort,
  onSort,
  toolbar,
  density,
  status,
  foot,
  keyboard = true,
  testId,
  rowTestId,
}: RecordListProps<T>) {
  const t = useT(kitMessages)
  const tableRef = useRef<HTMLTableElement>(null)
  const [cursor, setCursor] = useState<string | null>(null)
  const [open, setOpen] = useState<ReadonlySet<string>>(new Set())
  const groupLabel = useGroupLabel(groupBy?.unit)

  const shown: readonly RecordGroup<T>[] = useMemo(() => {
    if (groups) return groups
    if (groupBy) {
      return groupRows(rows, groupBy.date, groupBy.unit).map((g) => ({
        id: g.key || 'none',
        label: groupLabel(g.key),
        ...(groupBy.meta ? { meta: groupBy.meta(g.rows) } : {}),
        rows: g.rows,
      }))
    }
    return [{ id: 'all', rows }]
  }, [groups, groupBy, rows, groupLabel])
  const ordered = useMemo(() => shown.flatMap((g) => g.rows), [shown])
  const ids = useMemo(() => ordered.map(rowKey), [ordered, rowKey])

  const button = useCallback(
    (id: string | null) =>
      id ? (tableRef.current?.querySelector<HTMLElement>(rowSelector(id)) ?? null) : null,
    [],
  )
  const formOpen = () => document.querySelector('[data-form-drawer]') !== null
  const move = useCallback(
    (id: string) => {
      if (openId) onOpen(id)
      else setCursor(id)
      const b = button(id)
      b?.scrollIntoView?.({ block: 'nearest' })
      if (!openId) b?.focus()
    },
    [openId, onOpen, button],
  )
  useListKeyboard({
    ids,
    activeId: openId ?? cursor,
    enabled: keyboard && status === undefined,
    onMove: (id) => !formOpen() && move(id),
    onOpen: (id) => !formOpen() && onOpen(id),
    ...(onToggle ? { onToggle: (id: string) => !formOpen() && onToggle(id) } : {}),
    arrowScope: () => [tableRef.current],
  })

  const tabStop = ids.includes(openId ?? cursor ?? '') ? (openId ?? cursor) : (ids[0] ?? null)
  const all = ids.length > 0 && ids.every((id) => selected?.has(id))
  const some = !all && ids.some((id) => selected?.has(id))
  // The actions column is there for a menu or when some row has decisions (wide then).
  // The most decisions a row has: one button needs a narrower column than two.
  const most = decisions ? Math.max(0, ...ordered.map((r) => decisions(r)?.length ?? 0)) : 0
  const decided = most > 0
  const actionsCol = !!menu || decided
  const span = columns.length + 1 + (onToggle ? 1 : 0) + (actionsCol ? 1 : 0) + (expand ? 1 : 0)
  // On a phone card only the first figure sits at the name's right; the others get a line of
  // their own under it, named by their column (two amounts in one cell would draw over each other).
  const cardLead = columns.findIndex((c) => c.align === 'end' && c.priority !== 'low')
  const headers = (
    <tr>
      {onToggle && (
        <th className="kit-record-tracker-c-select">
          <Checkbox
            aria-label={t('kit.tracker.selectAll')}
            isSelected={all}
            isIndeterminate={some}
            onChange={() => onToggleAll?.()}
          />
        </th>
      )}
      {expand && (
        <th className="kit-record-tracker-c-expand">
          <span className="visually-hidden">{t('kit.tracker.details')}</span>
        </th>
      )}
      <th className="kit-record-tracker-c-title">
        <SortHeader id="title" label={titleLabel} sortable={!!onSort} sort={sort} onSort={onSort} />
      </th>
      {columns.map((c) => (
        <th
          key={c.id}
          className="kit-record-tracker-c"
          data-width={c.width ?? 'md'}
          data-align={c.align}
          data-priority={c.priority}
          aria-sort={
            sort?.column === c.id ? (sort.dir === 'asc' ? 'ascending' : 'descending') : undefined
          }
        >
          <SortHeader
            id={c.id}
            label={c.label}
            sortable={!!onSort && c.sortable === true}
            sort={sort}
            onSort={onSort}
          />
        </th>
      ))}
      {actionsCol && (
        <th
          className="kit-record-tracker-c-actions"
          data-wide={decided ? (most === 1 ? 'one' : 'many') : undefined}
        >
          <span className="visually-hidden">{t('kit.tracker.rowActions')}</span>
        </th>
      )}
    </tr>
  )

  return (
    <section className="kit-record-tracker-list" aria-label={label} data-testid={testId}>
      {(toolbar || density) && (
        <div className="kit-record-tracker-toolbar">
          {toolbar}
          {density && (
            <span className="kit-record-tracker-density">
              <SegmentedControl
                label={t('kit.tracker.density')}
                size="sm"
                value={density.value}
                onChange={density.onChange}
                options={[
                  { value: 'comfortable', label: t('kit.tracker.comfortable') },
                  { value: 'compact', label: t('kit.tracker.compact') },
                ]}
              />
            </span>
          )}
        </div>
      )}
      <div className="kit-record-tracker-box">
        {status ?? (
          <table className="kit-record-tracker-table" ref={tableRef}>
            <thead>{headers}</thead>
            {shown.map((g) => (
              <tbody key={g.id} data-group={g.id}>
                {g.label !== undefined && (
                  <tr className="kit-record-tracker-group">
                    <th colSpan={span} scope="rowgroup">
                      <span className="kit-record-tracker-group-inner">
                        <span>{g.label}</span>
                        <span className="kit-record-tracker-group-count">{g.rows.length}</span>
                        {g.meta && <span className="kit-record-tracker-group-meta">{g.meta}</span>}
                      </span>
                    </th>
                  </tr>
                )}
                {g.rows.map((r) => {
                  const id = rowKey(r)
                  const detail = expand?.(r) ?? null
                  const isOpen = open.has(id)
                  const ds = decisions?.(r) ?? []
                  const isSel = selected?.has(id) === true
                  return (
                    <Fragment key={id}>
                      <tr
                        className="kit-record-tracker-row"
                        data-id={id}
                        data-testid={rowTestId}
                        data-open={id === openId ? '' : undefined}
                        data-cursor={id === (openId ?? cursor) ? '' : undefined}
                        data-selected={isSel ? '' : undefined}
                        data-tone={tone?.(r)}
                        data-expanded={isOpen && detail ? '' : undefined}
                        {...dataAttrs(rowData?.(r))}
                        aria-current={id === openId ? 'true' : undefined}
                        onClick={() => onOpen(id)}
                      >
                        {onToggle && (
                          // biome-ignore lint/a11y/useKeyWithClickEvents: the click only keeps the row from opening; the checkbox handles keys.
                          <td
                            className="kit-record-tracker-c-select"
                            onClick={(e) => e.stopPropagation()}
                          >
                            <Checkbox
                              aria-label={`${t('kit.tracker.select')}: ${rowName(r)}`}
                              isSelected={isSel}
                              onChange={() => onToggle(id)}
                            />
                          </td>
                        )}
                        {expand && (
                          // biome-ignore lint/a11y/useKeyWithClickEvents: the click only keeps the row from opening; the button handles keys.
                          <td
                            className="kit-record-tracker-c-expand"
                            onClick={(e) => e.stopPropagation()}
                          >
                            {detail && (
                              <IconButton
                                size="sm"
                                label={isOpen ? t('kit.tracker.collapse') : t('kit.tracker.expand')}
                                aria-expanded={isOpen}
                                icon={<Icon name={isOpen ? 'chevronDown' : 'chevron'} size={16} />}
                                onPress={() =>
                                  setOpen((prev) => {
                                    const next = new Set(prev)
                                    if (next.has(id)) next.delete(id)
                                    else next.add(id)
                                    return next
                                  })
                                }
                              />
                            )}
                          </td>
                        )}
                        <td className="kit-record-tracker-c-title">
                          <div className="kit-record-tracker-title-cell">
                            {lead && <span className="kit-record-tracker-lead">{lead(r)}</span>}
                            <button
                              type="button"
                              className="kit-record-tracker-open"
                              data-record-open={id}
                              tabIndex={id === tabStop ? 0 : -1}
                              onFocus={() => setCursor(id)}
                              onClick={(e) => {
                                e.stopPropagation()
                                onOpen(id)
                              }}
                            >
                              <span className="kit-record-tracker-title">{title(r)}</span>
                              {sub && <span className="kit-record-tracker-sub">{sub(r)}</span>}
                            </button>
                          </div>
                        </td>
                        {columns.map((c, i) => (
                          <td
                            key={c.id}
                            className="kit-record-tracker-c"
                            data-width={c.width ?? 'md'}
                            data-align={c.align}
                            data-priority={c.priority}
                            data-col={c.id}
                            data-card={
                              i === cardLead ? 'lead' : c.align === 'end' ? 'line' : undefined
                            }
                            data-label={c.align === 'end' && i !== cardLead ? c.label : undefined}
                          >
                            {c.render(r)}
                          </td>
                        ))}
                        {actionsCol && (
                          // biome-ignore lint/a11y/useKeyWithClickEvents: the click only keeps the row from opening; the buttons handle keys.
                          <td
                            className="kit-record-tracker-c-actions"
                            onClick={(e) => e.stopPropagation()}
                          >
                            <span className="kit-record-tracker-decisions" data-count={ds.length}>
                              {ds.map((d) => (
                                <Button
                                  key={d.label}
                                  size="sm"
                                  variant={d.primary ? 'pri' : 'default'}
                                  isDisabled={d.isDisabled === true}
                                  onPress={d.onPress}
                                  data-testid={d.testId}
                                >
                                  {d.label}
                                </Button>
                              ))}
                              {menu?.(r)}
                            </span>
                          </td>
                        )}
                      </tr>
                      {isOpen && detail && (
                        <tr className="kit-record-tracker-detail">
                          <td colSpan={span}>{detail}</td>
                        </tr>
                      )}
                    </Fragment>
                  )
                })}
              </tbody>
            ))}
          </table>
        )}
        {foot !== undefined && status === undefined && (
          <div className="kit-record-tracker-foot">
            <span className="kit-record-tracker-foot-text">{foot}</span>
            {keyboard && (
              <span className="kit-record-tracker-hints">
                <KbdHints
                  items={[
                    { keys: ['J', 'K'], text: t('kit.tracker.hint.move') },
                    { keys: '↵', text: t('kit.tracker.hint.open') },
                    ...(onToggle ? [{ keys: 'X', text: t('kit.tracker.hint.select') }] : []),
                  ]}
                />
              </span>
            )}
          </div>
        )}
      </div>
    </section>
  )
}

function SortHeader({
  id,
  label,
  sortable,
  sort,
  onSort,
}: {
  id: string
  label: string
  sortable: boolean
  sort: RecordSort | undefined
  onSort: ((s: RecordSort) => void) | undefined
}) {
  if (!sortable || !onSort) return <>{label}</>
  const active = sort?.column === id
  return (
    <button
      type="button"
      className="kit-record-tracker-sort"
      data-active={active ? '' : undefined}
      onClick={() => onSort({ column: id, dir: active && sort?.dir === 'asc' ? 'desc' : 'asc' })}
    >
      {label}
      <span className="kit-record-tracker-sort-mark" aria-hidden="true">
        {active ? (sort?.dir === 'desc' ? '↓' : '↑') : '↕'}
      </span>
    </button>
  )
}
