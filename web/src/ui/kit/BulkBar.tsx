import { type ReactNode, useLayoutEffect, useRef } from 'react'
import { Button } from 'react-aria-components'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../icons.tsx'
import { Kbd } from './Kbd.tsx'
import { kitMessages } from './messages.ts'
import './BulkBar.css'

export interface BulkAction {
  label: string
  onPress: () => void
  // The main action (light accent on the dark bar).
  primary?: boolean
  // Its shortcut, shown as a key cap («⌘↵»).
  shortcut?: string
  isDisabled?: boolean
}

export interface BulkBarProps {
  count: number
  // What the selection holds («C1 · C2 · 16 изм.», «1 план меняет видимость»).
  meta?: ReactNode
  actions: readonly BulkAction[]
  onClear: () => void
}

// The bar of a multiple selection (shell/shell-home.html, queue-dense.html: «Выбрано 3 · Принять
// 3 ⌘↵ · Отклонить… · ×»): it floats at the bottom of its list while something is selected. A
// toolbar: Tab reaches its buttons, × clears the selection.
export function BulkBar({ count, meta, actions, onClear }: BulkBarProps) {
  const t = useT(kitMessages)
  const bar = useRef<HTMLDivElement>(null)
  useToastLift(bar)
  return (
    <div ref={bar} className="kit-bulk-bar" role="toolbar" aria-label={t('kit.bulk.label')}>
      <b className="kit-bulk-bar-count" aria-live="polite">
        {t('kit.bulk.selected', { n: count })}
      </b>
      {meta && <span className="kit-bulk-bar-meta">{meta}</span>}
      <span className="kit-bulk-bar-actions">
        {actions.map((a) => (
          <Button
            key={a.label}
            className="kit-bulk-bar-action"
            data-primary={a.primary ? '' : undefined}
            onPress={a.onPress}
            {...(a.isDisabled === undefined ? {} : { isDisabled: a.isDisabled })}
          >
            {a.label}
            {a.shortcut && <Kbd keys={a.shortcut} />}
          </Button>
        ))}
      </span>
      <Button className="kit-bulk-bar-clear" aria-label={t('kit.bulk.clear')} onPress={onClear}>
        <Icon name="x" size={16} />
      </Button>
    </div>
  )
}

// While a bar is up, toasts rise by its height (Toast.css --kit-bulk-lift): a toast after an
// action («Категория сохранена») must not hide the bar's buttons.
function useToastLift(bar: { current: HTMLElement | null }) {
  useLayoutEffect(() => {
    const el = bar.current
    if (!el) return
    const root = document.documentElement
    const lift = () => root.style.setProperty('--kit-bulk-lift', `${el.offsetHeight}px`)
    lift()
    const ro = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(lift)
    ro?.observe(el)
    return () => {
      ro?.disconnect()
      root.style.removeProperty('--kit-bulk-lift')
    }
  }, [bar])
}
