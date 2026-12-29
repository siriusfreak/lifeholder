import { useEffect, useRef, useState } from 'react'
import { isBatchable } from '../../../components/decisions/queries.ts'
import type { Item } from '../queries.ts'

// The queue's keys (shell/shell-home.html hints): J/K move the cursor, X selects the plan under it,
// ⌘↵ approves the selection (or the plan under the cursor), E edits it. Not while typing or while
// a dialog is open.
export function isTyping(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false
  return (
    target.isContentEditable ||
    ['INPUT', 'TEXTAREA', 'SELECT'].includes(target.tagName) ||
    target.closest('[role="dialog"],[role="alertdialog"]') !== null
  )
}

// The queue element of an item (a card, a row): it takes keyboard focus with the cursor.
function queueElement(key: string): HTMLElement | null {
  return document.querySelector<HTMLElement>(`[data-queue-key="${key.replaceAll('"', '')}"]`)
}

export function useQueueKeys({
  order,
  selected,
  onToggle,
  onAccept,
  onOpen,
  compact,
}: {
  order: readonly Item[]
  selected: ReadonlySet<string>
  onToggle: (id: string) => void
  onAccept: (ids: readonly string[]) => void
  onOpen: (id: string) => void
  compact: boolean
}) {
  const [focused, setFocused] = useState<string | null>(null)
  const [edit, setEdit] = useState<{ id: string; seq: number } | null>(null)
  const state = useRef({ order, selected, focused, onToggle, onAccept, onOpen, compact })
  state.current = { order, selected, focused, onToggle, onAccept, onOpen, compact }

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || isTyping(e.target) || document.querySelector('[aria-modal="true"]'))
        return
      const { order, selected, focused, onToggle, onAccept, onOpen, compact } = state.current
      const i = order.findIndex((x) => x.key === focused)
      const cur = i >= 0 ? order[i] : undefined
      const decision = cur?.kind === 'decision' ? cur.decision : undefined
      const key = e.key.toLowerCase()
      const plain = !e.metaKey && !e.ctrlKey && !e.altKey
      const move = (to: number) => {
        const next = order[Math.max(0, Math.min(order.length - 1, to))]
        if (!next) return
        setFocused(next.key)
        // Focus follows the cursor, so a screen reader reads the item and Tab goes on from it.
        const el = queueElement(next.key)
        el?.focus({ preventScroll: true })
        el?.scrollIntoView?.({ block: 'nearest' })
      }
      if (plain && (key === 'j' || e.code === 'KeyJ')) {
        e.preventDefault()
        move(i + 1)
      } else if (plain && (key === 'k' || e.code === 'KeyK')) {
        e.preventDefault()
        move(i < 0 ? 0 : i - 1)
      } else if (plain && (key === 'x' || e.code === 'KeyX') && decision && isBatchable(decision)) {
        e.preventDefault()
        onToggle(decision.id)
      } else if (plain && (key === 'e' || e.code === 'KeyE') && decision) {
        e.preventDefault()
        if (compact) onOpen(decision.id)
        else setEdit((x) => ({ id: decision.id, seq: (x?.seq ?? 0) + 1 }))
      } else if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
        const ids =
          selected.size > 0 ? [...selected] : decision && isBatchable(decision) ? [decision.id] : []
        if (ids.length === 0) return
        e.preventDefault()
        onAccept(ids)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])

  // The item that held the keyboard focus (a card or a button in it), so when it leaves the queue
  // (approved, rejected) the focus goes to the item that took its place, not to <body>.
  const holder = useRef<string | null>(null)
  useEffect(() => {
    const onFocusIn = (e: FocusEvent) => {
      const el = e.target instanceof HTMLElement ? e.target.closest('[data-queue-key]') : null
      holder.current = el?.getAttribute('data-queue-key') ?? null
    }
    document.addEventListener('focusin', onFocusIn)
    return () => document.removeEventListener('focusin', onFocusIn)
  }, [])
  const before = useRef(order)
  useEffect(() => {
    const prev = before.current
    before.current = order
    const key = holder.current
    if (!key || order.some((x) => x.key === key)) return
    const at = prev.findIndex((x) => x.key === key)
    const active = document.activeElement
    if (at < 0 || (active && active !== document.body && document.contains(active))) return
    const next = order[Math.min(at, order.length - 1)]
    if (!next) return
    setFocused(next.key)
    queueElement(next.key)?.focus({ preventScroll: true })
  }, [order])

  return { focused, edit }
}
