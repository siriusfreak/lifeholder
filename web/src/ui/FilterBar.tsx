import {
  type KeyboardEvent,
  type ReactNode,
  type Ref,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import { useT } from '../i18n/I18nProvider.tsx'
import { shellMessages } from '../i18n/shell.ts'
import './FilterBar.css'
import { Icon } from './icons.tsx'
import { Popover } from './Popover.tsx'

// One compact row of filters: period, search, filter chips, «Сбросить» and help. Active chips are
// the list of what is applied; each removes itself with its own ×. `end` (the page's view controls,
// .fbar-end of the mockups) follows the help at the row's end and wraps with the filters, so a
// narrow page does not spend a row of its own on it.
export function FilterBar({
  label,
  children,
  activeCount,
  onReset,
  help,
  end,
  testId,
}: {
  label: string
  children: ReactNode
  activeCount: number
  onReset: () => void
  help?: ReactNode
  end?: ReactNode
  testId?: string
}) {
  const t = useT(shellMessages)
  return (
    <fieldset className="ui-filter-bar-bar" aria-label={label} data-testid={testId}>
      {children}
      {activeCount > 0 && (
        <button type="button" className="btn ghost" data-testid="filters-reset" onClick={onReset}>
          {t('ui.filter.reset')}
        </button>
      )}
      {help && <span className="ui-filter-bar-help">{help}</span>}
      {end && <span className="ui-filter-bar-end">{end}</span>}
    </fieldset>
  )
}

// The filter chips of a FilterBar as one group: inline in the bar's row on wide screens; a page
// short of room can give them a row of their own through .ui-filter-bar-chips.
export function FilterChips({ children }: { children: ReactNode }) {
  return <span className="ui-filter-bar-chips">{children}</span>
}

// Search that applies after a 300 ms pause; "/" focuses it (the page's keyboard hook).
export function FilterSearch({
  value,
  onChange,
  placeholder,
  testId,
  ref,
}: {
  value: string
  onChange: (q: string) => void
  placeholder: string
  testId?: string
  ref?: Ref<HTMLInputElement>
}) {
  const t = useT(shellMessages)
  const [text, setText] = useState(value)
  useEffect(() => setText(value), [value])
  useEffect(() => {
    if (text.trim() === value) return
    const h = setTimeout(() => onChange(text.trim()), 300)
    return () => clearTimeout(h)
  }, [text, value, onChange])
  return (
    <div className="ui-filter-bar-search">
      <span aria-hidden="true" className="ui-filter-bar-search-icon">
        ⌕
      </span>
      <input
        ref={ref}
        type="search"
        placeholder={placeholder}
        aria-label={placeholder}
        value={text}
        maxLength={100}
        data-testid={testId}
        onChange={(e) => setText(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Enter') onChange(text.trim())
          // Esc clears the text first, then leaves the field; it does not reach a drawer.
          if (e.key === 'Escape' && !e.nativeEvent.isComposing) {
            e.preventDefault()
            e.stopPropagation()
            if (text) {
              setText('')
              onChange('')
            } else e.currentTarget.blur()
          }
        }}
      />
      {text ? (
        <button
          type="button"
          className="ui-filter-bar-search-clear"
          aria-label={t('ui.filter.clearSearch')}
          onClick={() => {
            setText('')
            onChange('')
          }}
        >
          ×
        </button>
      ) : (
        <kbd>/</kbd>
      )}
    </div>
  )
}

// «Счёт ▾» while inactive, «Счёт: …3000 ▾ ×» once set (valueLabel is the full text).
export function FilterChip({
  label,
  valueLabel,
  onClear,
  children,
  testId,
  align,
}: {
  label: string
  valueLabel?: string | undefined
  onClear: () => void
  children: ReactNode | ((close: (returnFocus?: boolean) => void) => ReactNode)
  testId: string
  align?: 'start' | 'end'
}) {
  const t = useT(shellMessages)
  const active = valueLabel !== undefined
  return (
    <span className="ui-filter-bar-chip" data-active={active || undefined}>
      <Popover
        label={label}
        align={align ?? 'start'}
        initialFocus="[data-option-search] input, [data-option][aria-pressed='true']"
        trigger={(p) => (
          <button {...p} type="button" className="ui-filter-bar-chip-button" data-testid={testId}>
            <span className="ui-filter-bar-chip-text">{active ? valueLabel : label}</span>
            <span aria-hidden="true" className="ui-filter-bar-caret">
              ▾
            </span>
          </button>
        )}
      >
        {children}
      </Popover>
      {active && (
        <button
          type="button"
          className="ui-filter-bar-chip-clear"
          aria-label={t('ui.filter.remove', { name: label })}
          title={t('ui.filter.remove', { name: label })}
          data-testid={`${testId}-clear`}
          onClick={onClear}
        >
          ×
        </button>
      )}
    </span>
  )
}

export interface FilterMenuItem {
  id: string
  label: string
  // The value set, short («Musterbank Giro»); unset shows anyLabel.
  value?: string | undefined
  anyLabel: string
  // The item's options; done closes the menu.
  render: (done: () => void) => ReactNode
}

const MENU_FOCUS = "[data-option-search] input, [data-option][aria-pressed='true'], [data-option]"

// «Фильтры ▾»: the filter chips of a row too narrow for them (a docked drawer beside the page,
// money/money-transactions.html «＋ Фильтр»). The popover lists the filters with their values;
// picking one shows its options, «←» goes back to the list. With filters set it reads
// «Фильтры · 2» and its × clears them.
export function FilterMenu({
  items,
  onClear,
  testId,
  align,
}: {
  items: readonly FilterMenuItem[]
  onClear: () => void
  testId: string
  align?: 'start' | 'end'
}) {
  const t = useT(shellMessages)
  const set = items.filter((i) => i.value !== undefined).length
  const label = set > 0 ? t('ui.filter.moreCount', { n: set }) : t('ui.filter.more')
  const [section, setSection] = useState<string | null>(null)
  const current = items.find((i) => i.id === section)
  // The filter last opened, to return focus to it on «←».
  const last = useRef<string | null>(null)
  // Each view takes focus as it appears: the options of a filter, or the list again on «←».
  const focusIn = (el: HTMLDivElement | null) => {
    if (!el) return
    const back = last.current && el.querySelector<HTMLElement>(`[data-item="${last.current}"]`)
    ;(back || el.querySelector<HTMLElement>(MENU_FOCUS))?.focus()
  }
  return (
    <span className="ui-filter-bar-chip" data-active={set > 0 || undefined}>
      <Popover
        label={t('ui.filter.more')}
        align={align ?? 'start'}
        initialFocus={MENU_FOCUS}
        onOpenChange={(open) => {
          if (!open) {
            setSection(null)
            last.current = null
          }
        }}
        trigger={(p) => (
          <button {...p} type="button" className="ui-filter-bar-chip-button" data-testid={testId}>
            <Icon name="filter" size={14} />
            <span className="ui-filter-bar-chip-text">{label}</span>
            <span aria-hidden="true" className="ui-filter-bar-caret">
              ▾
            </span>
          </button>
        )}
      >
        {(close) => (
          <div key={current?.id ?? ''} ref={focusIn} className="ui-filter-bar-menu">
            {current ? (
              <>
                <button
                  type="button"
                  className="ui-filter-bar-menu-back"
                  data-testid={`${testId}-back`}
                  onClick={() => setSection(null)}
                >
                  <Icon name="back" size={14} />
                  {current.label}
                </button>
                {current.render(() => close())}
              </>
            ) : (
              <ul onKeyDown={(e) => moveFocus(e, e.currentTarget)}>
                {items.map((i) => (
                  <li key={i.id}>
                    <button
                      type="button"
                      className="ui-filter-bar-option"
                      data-option=""
                      data-item={i.id}
                      data-testid={`${testId}-${i.id}`}
                      onClick={() => {
                        last.current = i.id
                        setSection(i.id)
                      }}
                    >
                      <span className="ui-filter-bar-option-label">{i.label}</span>
                      <span
                        className="ui-filter-bar-option-hint"
                        data-set={i.value ? '' : undefined}
                      >
                        {i.value ?? i.anyLabel}
                      </span>
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </div>
        )}
      </Popover>
      {set > 0 && (
        <button
          type="button"
          className="ui-filter-bar-chip-clear"
          aria-label={t('ui.filter.clearAll')}
          title={t('ui.filter.clearAll')}
          data-testid={`${testId}-clear`}
          onClick={onClear}
        >
          ×
        </button>
      )}
    </span>
  )
}

export interface Option<V extends string> {
  value: V
  label: string
  hint?: string | undefined
  depth?: number
}

function moveFocus(e: KeyboardEvent<HTMLElement>, root: HTMLElement | null) {
  if (!root || (e.key !== 'ArrowDown' && e.key !== 'ArrowUp')) return
  const items = [...root.querySelectorAll<HTMLButtonElement>('[data-option]')]
  if (items.length === 0) return
  e.preventDefault()
  const i = items.indexOf(document.activeElement as HTMLButtonElement)
  const j =
    i < 0
      ? e.key === 'ArrowDown'
        ? 0
        : items.length - 1
      : Math.min(items.length - 1, Math.max(0, i + (e.key === 'ArrowDown' ? 1 : -1)))
  items[j]?.focus()
}

// The popover body of a filter chip: «any» first, then the options; optionally searchable
// (categories: a tree with the German name as a hint).
export function OptionList<V extends string>({
  options,
  value,
  onPick,
  anyLabel,
  searchable,
  testIdPrefix = 'option',
}: {
  options: readonly Option<V>[]
  value: V | undefined
  onPick: (v: V | undefined) => void
  anyLabel: string
  searchable?: boolean
  testIdPrefix?: string
}) {
  const t = useT(shellMessages)
  const [query, setQuery] = useState('')
  const [root, setRoot] = useState<HTMLDivElement | null>(null)
  const shown = useMemo(() => {
    const q = query.trim().toLocaleLowerCase()
    if (!q) return options
    return options.filter(
      (o) =>
        o.label.toLocaleLowerCase().includes(q) || (o.hint ?? '').toLocaleLowerCase().includes(q),
    )
  }, [options, query])
  return (
    // biome-ignore lint/a11y/noStaticElementInteractions: ↑/↓ move between the option buttons.
    <div className="ui-filter-bar-option-list" ref={setRoot} onKeyDown={(e) => moveFocus(e, root)}>
      {searchable && (
        <div className="ui-filter-bar-option-search" data-option-search="">
          <input
            className={`fld ui-filter-bar-option-search-input`}
            type="search"
            placeholder={t('ui.filter.searchOptions')}
            aria-label={t('ui.filter.searchOptions')}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && shown[0]) {
                e.preventDefault()
                onPick(shown[0].value)
              }
            }}
          />
        </div>
      )}
      <ul>
        {!query && (
          <li>
            <button
              type="button"
              className="ui-filter-bar-option"
              data-option=""
              aria-pressed={value === undefined}
              data-testid={`${testIdPrefix}-any`}
              onClick={() => onPick(undefined)}
            >
              {anyLabel}
            </button>
          </li>
        )}
        {shown.map((o) => (
          <li key={o.value}>
            <button
              type="button"
              className="ui-filter-bar-option"
              data-option=""
              data-depth={o.depth || undefined}
              aria-pressed={value === o.value}
              title={o.hint}
              data-testid={`${testIdPrefix}-${o.value}`}
              onClick={() => onPick(o.value)}
            >
              <span className="ui-filter-bar-option-label">{o.label}</span>
              {o.hint && <span className="ui-filter-bar-option-hint">{o.hint}</span>}
            </button>
          </li>
        ))}
        {shown.length === 0 && (
          <li className="ui-filter-bar-option-empty">{t('ui.filter.noOptions')}</li>
        )}
      </ul>
    </div>
  )
}
