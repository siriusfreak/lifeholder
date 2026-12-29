import {
  type CSSProperties,
  type KeyboardEvent,
  type ReactNode,
  useEffect,
  useRef,
  useSyncExternalStore,
} from 'react'
import { createPortal } from 'react-dom'
import { useT } from '../i18n/I18nProvider.tsx'
import { shellMessages } from '../i18n/shell.ts'
import './Drawer.css'

function subscribeResize(cb: () => void) {
  window.addEventListener('resize', cb)
  return () => window.removeEventListener('resize', cb)
}

export function useViewportWidth(): number {
  return useSyncExternalStore(
    subscribeResize,
    () => window.innerWidth,
    () => 1280,
  )
}

export type DrawerMode = 'docked' | 'overlay' | 'sheet'

// auto: docked beside the page from 1280px (the page narrows, nothing is covered), an overlay with
// a scrim down to 761px, a full-screen sheet below.
export function drawerMode(width: number, mode: 'auto' | 'overlay'): DrawerMode {
  if (width <= 760) return 'sheet'
  if (mode === 'overlay' || width < 1280) return 'overlay'
  return 'docked'
}

// Open drawers, oldest first. A drawer can open another one over itself (a record's «История» over
// its detail view, §9.55): Esc closes only the top one, and closing it hands the docked layout
// back to the drawer below instead of clearing it.
interface Open {
  docked: boolean
  width: number
}
const openDrawers: Open[] = []

function applyDocked(app: HTMLElement | null) {
  const top = openDrawers.findLast((d) => d.docked)
  if (top) {
    app?.setAttribute('data-drawer', 'docked')
    app?.style.setProperty('--drawer-w', `${top.width}px`)
  } else {
    app?.removeAttribute('data-drawer')
    app?.style.removeProperty('--drawer-w')
  }
}

const FOCUSABLE =
  'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'

export interface DrawerProps {
  open: boolean
  onClose: () => void
  labelledBy: string
  side?: 'right' | 'bottom'
  width?: number
  mode?: 'auto' | 'overlay'
  header?: ReactNode
  footer?: ReactNode
  children: ReactNode
  returnFocusTo?: () => HTMLElement | null
  testId?: string
  closeTestId?: string
}

export function Drawer({
  open,
  onClose,
  labelledBy,
  side = 'right',
  width = 420,
  mode = 'auto',
  header,
  footer,
  children,
  returnFocusTo,
  testId,
  closeTestId,
}: DrawerProps) {
  const t = useT(shellMessages)
  const vw = useViewportWidth()
  const m = side === 'bottom' ? 'sheet' : drawerMode(vw, mode)
  const modal = m !== 'docked'
  const panelRef = useRef<HTMLDivElement>(null)
  const closeRef = useRef(onClose)
  closeRef.current = onClose
  const returnRef = useRef(returnFocusTo)
  returnRef.current = returnFocusTo
  const self = useRef<Open>({ docked: false, width })

  // Esc closes (a popover inside takes it first: it stops the event before it reaches document).
  useEffect(() => {
    if (!open) return
    const me = self.current
    openDrawers.push(me)
    const onKey = (e: globalThis.KeyboardEvent) => {
      if (e.key !== 'Escape' || e.defaultPrevented || e.isComposing) return
      if (openDrawers.at(-1) !== me) return
      const other = document.querySelector('[aria-modal="true"]:not([data-drawer-root])')
      if (other) return
      e.preventDefault()
      closeRef.current()
    }
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('keydown', onKey)
      const i = openDrawers.lastIndexOf(me)
      if (i >= 0) openDrawers.splice(i, 1)
    }
  }, [open])

  // Focus goes into a modal drawer on open (and when a resize makes it modal)…
  useEffect(() => {
    if (!open || !modal) return
    const panel = panelRef.current
    if (panel && !panel.contains(document.activeElement)) panel.focus()
  }, [open, modal])

  // …and back to the row on close. Only on close: crossing 1280px while it stays open switches
  // docked/modal and must not move focus out of it.
  useEffect(() => {
    if (!open) return
    const panel = panelRef.current
    return () => {
      const active = document.activeElement
      if (!active || active === document.body || panel?.contains(active) || !active.isConnected) {
        returnRef.current?.()?.focus()
      }
    }
  }, [open])

  // Docked: the page makes room (base.css .app[data-drawer]); modal: the page behind stays put.
  useEffect(() => {
    if (!open) return
    const app = document.querySelector<HTMLElement>('.app')
    if (m === 'docked') {
      const me = self.current
      me.docked = true
      me.width = width
      applyDocked(app)
      return () => {
        me.docked = false
        applyDocked(app)
      }
    }
    const prev = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    return () => {
      document.body.style.overflow = prev
    }
  }, [open, m, width])

  if (!open) return null

  function trap(e: KeyboardEvent<HTMLDivElement>) {
    if (!modal || e.key !== 'Tab') return
    const items = [...e.currentTarget.querySelectorAll<HTMLElement>(FOCUSABLE)]
    const first = items[0]
    const last = items.at(-1)
    if (!first || !last) return
    if (
      e.shiftKey &&
      (document.activeElement === first || document.activeElement === e.currentTarget)
    ) {
      e.preventDefault()
      last.focus()
    } else if (!e.shiftKey && document.activeElement === last) {
      e.preventDefault()
      first.focus()
    }
  }

  const close = (
    <button
      type="button"
      className={m === 'sheet' ? 'btn ghost' : 'btn icon ghost'}
      aria-label={m === 'sheet' ? undefined : t('ui.drawer.close')}
      title={t('ui.drawer.close')}
      data-testid={closeTestId}
      onClick={onClose}
    >
      {m === 'sheet' ? `‹ ${t('ui.drawer.back')}` : '✕'}
    </button>
  )

  // Portalled to <body>: the page is a size container, and fixed positioning must not depend on
  // whether an engine treats a container as the containing block.
  return createPortal(
    <>
      {/* The scrim is a pointer shortcut; Esc and the close button cover the keyboard. */}
      {modal && <div className="ui-drawer-scrim" aria-hidden="true" onClick={onClose} />}
      <div
        ref={panelRef}
        role="dialog"
        aria-modal={modal}
        aria-labelledby={labelledBy}
        tabIndex={-1}
        className="ui-drawer"
        style={{ '--drawer-w': `${width}px` } as CSSProperties}
        data-drawer-root=""
        data-mode={m}
        data-side={side}
        data-testid={testId}
        onKeyDown={trap}
      >
        <div className="ui-drawer-head">
          {m === 'sheet' && close}
          <div className="ui-drawer-head-main">{header}</div>
          {m !== 'sheet' && close}
        </div>
        <div className="ui-drawer-body">{children}</div>
        {footer && <div className="ui-drawer-foot">{footer}</div>}
      </div>
    </>,
    document.body,
  )
}
