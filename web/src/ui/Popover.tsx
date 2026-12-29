import {
  type FocusEvent,
  type KeyboardEvent,
  type ReactNode,
  useCallback,
  useEffect,
  useId,
  useRef,
  useState,
} from 'react'
import { useT } from '../i18n/I18nProvider.tsx'
import { shellMessages } from '../i18n/shell.ts'
import './Popover.css'

export interface PopoverTriggerProps {
  ref: (el: HTMLElement | null) => void
  onClick: () => void
  'aria-expanded': boolean
  'aria-haspopup': 'dialog' | 'menu'
  'aria-controls': string | undefined
}

export interface PopoverProps {
  trigger: (props: PopoverTriggerProps, open: boolean) => ReactNode
  children: ReactNode | ((close: (returnFocus?: boolean) => void) => ReactNode)
  label: string
  align?: 'start' | 'end'
  role?: 'dialog' | 'menu'
  // Controlled use (a global shortcut opens the help popover); uncontrolled otherwise.
  open?: boolean
  onOpenChange?: (open: boolean) => void
  // Element focused on open (CSS selector inside the panel); the first focusable one otherwise.
  initialFocus?: string
  className?: string
  panelClassName?: string
  testId?: string
  // Phones show the popover as a bottom sheet with a title row and a close button; a panel that
  // has its own title (help) turns that row off.
  sheetHead?: boolean
}

const FOCUSABLE =
  'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'

// A small floating panel anchored to its trigger: closes on Esc (taking it before a drawer does),
// on a pointer press outside and when focus leaves it. Focus moves in on open and back to the
// trigger on close. Below 620px CSS turns it into a bottom sheet (Popover.css).
export function Popover({
  trigger,
  children,
  label,
  align = 'start',
  role = 'dialog',
  open: openProp,
  onOpenChange,
  initialFocus,
  className,
  panelClassName,
  testId,
  sheetHead = true,
}: PopoverProps) {
  const t = useT(shellMessages)
  const [openState, setOpenState] = useState(false)
  const open = openProp ?? openState
  const wrapRef = useRef<HTMLSpanElement>(null)
  const panelRef = useRef<HTMLDivElement>(null)
  const triggerRef = useRef<HTMLElement | null>(null)
  const id = useId()

  const setOpen = useCallback(
    (v: boolean) => {
      if (openProp === undefined) setOpenState(v)
      onOpenChange?.(v)
    },
    [openProp, onOpenChange],
  )
  const close = useCallback(
    (returnFocus = true) => {
      setOpen(false)
      if (returnFocus) triggerRef.current?.focus()
    },
    [setOpen],
  )

  const closeRef = useRef(close)
  closeRef.current = close
  const focusRef = useRef(initialFocus)
  focusRef.current = initialFocus

  useEffect(() => {
    if (!open) return
    const panel = panelRef.current
    if (panel) {
      const sel = focusRef.current
      const target =
        (sel ? panel.querySelector<HTMLElement>(sel) : null) ??
        [...panel.querySelectorAll<HTMLElement>(FOCUSABLE)].find(
          (el) => !el.closest('[data-sheet-head]'),
        ) ??
        panel
      target.focus()
    }
    const onPointer = (e: PointerEvent) => {
      if (!wrapRef.current?.contains(e.target as Node)) closeRef.current(false)
    }
    document.addEventListener('pointerdown', onPointer)
    return () => document.removeEventListener('pointerdown', onPointer)
  }, [open])

  function onKeyDown(e: KeyboardEvent) {
    if (e.key === 'Escape' && open) {
      e.preventDefault()
      e.stopPropagation()
      close()
    }
  }

  function onBlur(e: FocusEvent) {
    const next = e.relatedTarget as Node | null
    if (open && next && !wrapRef.current?.contains(next)) close(false)
  }

  const triggerProps: PopoverTriggerProps = {
    ref: (el) => {
      triggerRef.current = el
    },
    onClick: () => setOpen(!open),
    'aria-expanded': open,
    'aria-haspopup': role,
    'aria-controls': open ? id : undefined,
  }

  return (
    // biome-ignore lint/a11y/noStaticElementInteractions: the wrapper only routes Esc and focus-out of its children.
    <span
      ref={wrapRef}
      className={className ? `ui-popover-wrap ${className}` : 'ui-popover-wrap'}
      onKeyDown={onKeyDown}
      onBlur={onBlur}
      data-popover-open={open ? '' : undefined}
    >
      {trigger(triggerProps, open)}
      {open && (
        // Phones only (CSS): dims the page behind the bottom sheet; a tap closes it.
        <span className="ui-popover-scrim" aria-hidden="true" onClick={() => close(false)} />
      )}
      {open && (
        // biome-ignore lint/a11y/useAriaPropsSupportedByRole: role is dialog or menu, both take a label.
        <div
          ref={panelRef}
          id={id}
          role={role}
          aria-label={label}
          tabIndex={-1}
          data-popover=""
          data-testid={testId}
          data-align={align}
          className={panelClassName ? `ui-popover-panel ${panelClassName}` : 'ui-popover-panel'}
        >
          {sheetHead && (
            <div className="ui-popover-sheet-head" role="presentation" data-sheet-head="">
              <span className="ui-popover-sheet-title">{label}</span>
              <button
                type="button"
                className="btn icon ghost"
                aria-label={t('ui.drawer.close')}
                tabIndex={-1}
                onClick={() => close()}
              >
                ✕
              </button>
            </div>
          )}
          {typeof children === 'function' ? children(close) : children}
        </div>
      )}
    </span>
  )
}
