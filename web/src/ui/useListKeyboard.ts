import { useEffect, useRef } from 'react'

export interface ListKeyboardOptions {
  ids: readonly string[]
  activeId: string | null
  onMove: (id: string, index: number) => void
  onOpen: (id: string) => void
  // x: select (or unselect) the row under the cursor for a bulk action.
  onToggle?: (id: string) => void
  onPrevPeriod?: () => void
  onNextPeriod?: () => void
  focusSearch?: () => void
  openHelp?: () => void
  // g then a letter: go to another section (g t, g r, …).
  goTo?: Readonly<Record<string, () => void>>
  // The element ↓/↑ belong to (table, drawer); j/k work anywhere on the page.
  arrowScope?: () => readonly (HTMLElement | null)[]
  enabled?: boolean
}

const SYMBOLS = new Set(['/', '?', '[', ']'])
const LETTER_CODES: Record<string, string> = {
  KeyJ: 'j',
  KeyK: 'k',
  KeyO: 'o',
  KeyG: 'g',
  KeyT: 't',
  KeyR: 'r',
  KeyA: 'a',
  KeyC: 'c',
  KeyX: 'x',
}

// Symbol keys by physical key, for layouts that put a letter there: Russian gives «.» on the "/"
// key and «х»/«ъ» on "[" and "]". Only applied when the layout's character is not the symbol
// itself and is a letter (or that «.»), so a German "-" on the same key stays "-".
const SYMBOL_CODES: Record<string, string> = {
  Slash: '/',
  BracketLeft: '[',
  BracketRight: ']',
}

function physicalSymbol(e: KeyboardEvent): string | undefined {
  const sym = SYMBOL_CODES[e.code]
  if (!sym || e.shiftKey || e.altKey) return undefined
  if (/^\p{L}$/u.test(e.key) && !/^[a-z]$/i.test(e.key)) return sym
  if (e.code === 'Slash' && e.key === '.') return sym
  return undefined
}

function typing(el: EventTarget | null): boolean {
  if (!(el instanceof HTMLElement)) return false
  if (el.isContentEditable) return true
  const tag = el.tagName
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT'
}

// Single-key shortcuts of a list page (j/k, Enter/o, x, [ ], /, ?). Ignored while typing, with a
// modifier held, during IME composition, inside a popover or menu, and while another modal (⌘K)
// is open. Esc belongs to the drawer and popovers themselves.
export function useListKeyboard(opts: ListKeyboardOptions) {
  const ref = useRef(opts)
  ref.current = opts
  const gAt = useRef(0)
  // The row the last j/k asked for, until activeId catches up: the move goes out through the URL
  // or state, so a second key before the re-render would start again from the old row (J then K
  // on B ended on A). seen is every row of that run, so an activeId that is still one of them (the
  // old one, or a step in between) counts as not caught up yet; any other row starts afresh.
  const moved = useRef<{ id: string; seen: Set<string | null> } | null>(null)

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const o = ref.current
      if (o.enabled === false || e.defaultPrevented || e.isComposing) return
      if (e.metaKey || e.ctrlKey) return
      // Symbols need Shift or Option on some layouts (German "/" is Shift+7, "[" is Option+5).
      const symbol = SYMBOLS.has(e.key)
      if (e.altKey && !symbol) return
      if (typing(e.target)) return
      const target = e.target instanceof Element ? e.target : null
      if (target?.closest('[data-popover], [role="menu"]')) return
      if (document.querySelector('[aria-modal="true"]:not([data-drawer-root])')) return
      if (e.shiftKey && !symbol) return
      // Letters (and [ ] /) by physical key too, so they work with the Russian layout active.
      const key = (!e.shiftKey && LETTER_CODES[e.code]) || physicalSymbol(e) || e.key
      // A modal drawer keeps focus inside: no jumping to the search or help behind it.
      const modalDrawer = document.querySelector('[data-drawer-root][aria-modal="true"]') !== null

      const now = Date.now()
      if (gAt.current && now - gAt.current < 1200 && o.goTo?.[key]) {
        gAt.current = 0
        e.preventDefault()
        o.goTo[key]?.()
        return
      }
      gAt.current = 0

      const ids = o.ids
      const m = moved.current
      const pending = m && m.id !== o.activeId && m.seen.has(o.activeId) && ids.includes(m.id)
      if (!pending) moved.current = null
      const activeId = pending ? m.id : o.activeId
      const i = activeId ? ids.indexOf(activeId) : -1
      const move = (delta: 1 | -1) => {
        if (ids.length === 0) return
        const j = i < 0 ? (delta === 1 ? 0 : ids.length - 1) : i + delta
        if (j < 0 || j >= ids.length) return
        e.preventDefault()
        const id = ids[j] as string
        const seen = new Set(moved.current?.seen ?? [o.activeId])
        seen.add(id)
        moved.current = { id, seen }
        o.onMove(id, j)
      }
      const inArrowScope = () =>
        (o.arrowScope?.() ?? []).some((el) => el && target && el.contains(target))

      switch (key) {
        case 'j':
          move(1)
          return
        case 'k':
          move(-1)
          return
        case 'ArrowDown':
          if (inArrowScope()) move(1)
          return
        case 'ArrowUp':
          if (inArrowScope()) move(-1)
          return
        case 'o':
        case 'Enter':
          // Enter on a button or link already activates it.
          if (key === 'Enter' && target?.closest('button, a')) return
          if (activeId) {
            e.preventDefault()
            o.onOpen(activeId)
          }
          return
        case 'x':
          if (o.onToggle && activeId) {
            e.preventDefault()
            o.onToggle(activeId)
          }
          return
        case '[':
          if (o.onPrevPeriod) {
            e.preventDefault()
            o.onPrevPeriod()
          }
          return
        case ']':
          if (o.onNextPeriod) {
            e.preventDefault()
            o.onNextPeriod()
          }
          return
        case '/':
          if (o.focusSearch && !modalDrawer) {
            e.preventDefault()
            o.focusSearch()
          }
          return
        case '?':
          if (o.openHelp && !modalDrawer) {
            e.preventDefault()
            o.openHelp()
          }
          return
        case 'g':
          if (o.goTo) gAt.current = now
          return
      }
    }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [])
}
