import { type RefObject, useCallback, useEffect, useRef, useState } from 'react'
import { clampScale } from './zoom.ts'

// Size of an element's content box, kept current with a ResizeObserver.
export function useBoxSize(ref: RefObject<HTMLElement | null>): { width: number; height: number } {
  const [size, setSize] = useState({ width: 0, height: 0 })
  useEffect(() => {
    const el = ref.current
    if (!el) return
    const read = () => {
      const cs = getComputedStyle(el)
      const px = (v: string) => Number.parseFloat(v) || 0
      setSize({
        width: Math.max(0, el.clientWidth - px(cs.paddingLeft) - px(cs.paddingRight)),
        height: Math.max(0, el.clientHeight - px(cs.paddingTop) - px(cs.paddingBottom)),
      })
    }
    read()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(read)
    ro.observe(el)
    return () => ro.disconnect()
  }, [ref])
  return size
}

// Fullscreen of the viewer element; where the API is missing (iPhone Safari) or refused, a CSS
// overlay stands in.
export function useFullscreen(ref: RefObject<HTMLElement | null>) {
  const [native, setNative] = useState(false)
  const [css, setCss] = useState(false)
  useEffect(() => {
    const on = () => setNative(document.fullscreenElement === ref.current && ref.current !== null)
    document.addEventListener('fullscreenchange', on)
    return () => document.removeEventListener('fullscreenchange', on)
  }, [ref])
  const toggle = useCallback(() => {
    if (document.fullscreenElement) {
      void document.exitFullscreen?.()
      return
    }
    if (css) {
      setCss(false)
      return
    }
    const el = ref.current
    if (el && typeof el.requestFullscreen === 'function') {
      el.requestFullscreen().catch(() => setCss(true))
    } else {
      setCss(true)
    }
  }, [css, ref])
  // Esc leaves the CSS overlay like it leaves the native one.
  useEffect(() => {
    if (!css) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault()
        e.stopPropagation()
        setCss(false)
      }
    }
    document.addEventListener('keydown', onKey, true)
    return () => document.removeEventListener('keydown', onKey, true)
  }, [css])
  return { active: native || css, overlay: css, toggle }
}

function typing(el: EventTarget | null): boolean {
  if (!(el instanceof HTMLElement)) return false
  const tag = el.tagName
  return el.isContentEditable || tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT'
}

export interface ViewerKeys {
  prev?: () => void
  next?: () => void
  first?: () => void
  last?: () => void
  zoomIn?: () => void
  zoomOut?: () => void
  fitWidth?: () => void
  rotate?: () => void
  fullscreen?: () => void
  find?: () => void
  // ←/→ turn pages only while the page fits the width (otherwise they scroll it).
  canArrowPage?: () => boolean
}

// Viewer shortcuts: ←/→ and PageUp/PageDown pages, Home/End, + / − / 0 zoom, r rotate,
// f full screen, Ctrl/⌘+F find. Ignored while typing (Ctrl/⌘+F excepted), inside popovers and
// menus, and while another dialog is open.
export function useViewerKeys(keys: ViewerKeys, enabled = true) {
  const ref = useRef(keys)
  ref.current = keys
  useEffect(() => {
    if (!enabled) return
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.isComposing) return
      const k = ref.current
      const mod = e.ctrlKey || e.metaKey
      // A modal dialog over the viewer (a delete question) takes every key, find included.
      if (document.querySelector('[aria-modal="true"]')) return
      if (mod && !e.altKey && (e.key === 'f' || e.key === 'F' || e.code === 'KeyF') && k.find) {
        e.preventDefault()
        k.find()
        return
      }
      if (typing(e.target)) return
      const target = e.target instanceof Element ? e.target : null
      if (target?.closest('[data-popover], [role="menu"]')) return
      if (e.altKey) return
      const run = (fn: (() => void) | undefined) => {
        if (!fn) return
        e.preventDefault()
        fn()
      }
      if (mod) {
        // Ctrl/⌘ + / − / 0 would zoom the whole app; inside the viewer they zoom the document.
        if (e.key === '+' || e.key === '=') run(k.zoomIn)
        else if (e.key === '-') run(k.zoomOut)
        else if (e.key === '0') run(k.fitWidth)
        return
      }
      switch (e.key) {
        case 'ArrowLeft':
          if (k.canArrowPage?.() ?? true) run(k.prev)
          return
        case 'ArrowRight':
          if (k.canArrowPage?.() ?? true) run(k.next)
          return
        case 'PageUp':
          run(k.prev)
          return
        case 'PageDown':
          run(k.next)
          return
        case 'Home':
          run(k.first)
          return
        case 'End':
          run(k.last)
          return
        case '+':
        case '=':
          run(k.zoomIn)
          return
        case '-':
          run(k.zoomOut)
          return
        case '0':
          run(k.fitWidth)
          return
      }
      if (e.shiftKey) return
      if (e.code === 'KeyR' || e.key === 'r') run(k.rotate)
      else if (e.code === 'KeyF' || e.key === 'f') run(k.fullscreen)
    }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [enabled])
}

export interface GestureOptions {
  scale: number
  // Commits a new scale once a pinch or Ctrl+wheel burst ends.
  onZoom: (scale: number) => void
  onSwipe?: (dir: 1 | -1) => void
}

// Ctrl/⌘+wheel and trackpad pinch (which browsers report as Ctrl+wheel), two-finger pinch on touch
// screens and a horizontal swipe. During a gesture the stage is scaled with a CSS transform; the
// page is re-rendered sharp once, at the end.
export function useZoomGestures(
  scrollRef: RefObject<HTMLElement | null>,
  stageRef: RefObject<HTMLElement | null>,
  opts: GestureOptions,
) {
  const ref = useRef(opts)
  ref.current = opts
  useEffect(() => {
    const el = scrollRef.current
    if (!el) return
    let preview = 1
    let timer: ReturnType<typeof setTimeout> | undefined
    const apply = () => {
      const stage = stageRef.current
      if (stage) stage.style.transform = preview === 1 ? '' : `scale(${preview})`
    }
    const commit = () => {
      const next = clampScale(ref.current.scale * preview)
      preview = 1
      apply()
      if (Math.abs(next - ref.current.scale) > 0.001) ref.current.onZoom(next)
    }
    const onWheel = (e: WheelEvent) => {
      if (!e.ctrlKey && !e.metaKey) return
      e.preventDefault()
      const factor = Math.exp(-e.deltaY * (e.deltaMode === 1 ? 0.05 : 0.0025))
      preview = clampScale(ref.current.scale * preview * factor) / ref.current.scale
      apply()
      clearTimeout(timer)
      timer = setTimeout(commit, 180)
    }
    let pinch: { dist: number } | null = null
    let swipe: { x: number; y: number; t: number } | null = null
    const dist = (t: TouchList) => {
      const a = t[0]
      const b = t[1]
      return a && b ? Math.hypot(a.clientX - b.clientX, a.clientY - b.clientY) : 0
    }
    const onStart = (e: TouchEvent) => {
      if (e.touches.length === 2) {
        pinch = { dist: dist(e.touches) }
        swipe = null
      } else if (e.touches.length === 1) {
        const t = e.touches[0]
        swipe = t ? { x: t.clientX, y: t.clientY, t: Date.now() } : null
      }
    }
    const onMove = (e: TouchEvent) => {
      if (!pinch || e.touches.length !== 2 || pinch.dist <= 0) return
      e.preventDefault()
      preview = clampScale(ref.current.scale * (dist(e.touches) / pinch.dist)) / ref.current.scale
      apply()
    }
    const onEnd = (e: TouchEvent) => {
      if (pinch && e.touches.length < 2) {
        pinch = null
        commit()
        return
      }
      const s = swipe
      swipe = null
      const t = e.changedTouches[0]
      if (!s || !t || !ref.current.onSwipe) return
      const dx = t.clientX - s.x
      const dy = t.clientY - s.y
      // A quick, mostly horizontal flick while the page is not wider than the screen.
      const fits = el.scrollWidth <= el.clientWidth + 2
      if (fits && Math.abs(dx) > 60 && Math.abs(dy) < 50 && Date.now() - s.t < 600) {
        ref.current.onSwipe(dx < 0 ? 1 : -1)
      }
    }
    el.addEventListener('wheel', onWheel, { passive: false })
    el.addEventListener('touchstart', onStart, { passive: true })
    el.addEventListener('touchmove', onMove, { passive: false })
    el.addEventListener('touchend', onEnd)
    el.addEventListener('touchcancel', onEnd)
    return () => {
      clearTimeout(timer)
      el.removeEventListener('wheel', onWheel)
      el.removeEventListener('touchstart', onStart)
      el.removeEventListener('touchmove', onMove)
      el.removeEventListener('touchend', onEnd)
      el.removeEventListener('touchcancel', onEnd)
    }
  }, [scrollRef, stageRef])
}

// Drag to pan a zoomed page with the mouse (touch pans natively).
export function useDragPan(scrollRef: RefObject<HTMLElement | null>) {
  useEffect(() => {
    const el = scrollRef.current
    if (!el) return
    let drag: { x: number; y: number; left: number; top: number } | null = null
    const down = (e: PointerEvent) => {
      if (e.pointerType !== 'mouse' || e.button !== 0) return
      if (el.scrollWidth <= el.clientWidth && el.scrollHeight <= el.clientHeight) return
      // Selecting text in the PDF text layer wins over panning.
      if (e.target instanceof Element && e.target.closest('.pv-text span')) return
      drag = { x: e.clientX, y: e.clientY, left: el.scrollLeft, top: el.scrollTop }
      el.classList.add('pv-grabbing')
    }
    const move = (e: PointerEvent) => {
      if (!drag) return
      el.scrollLeft = drag.left - (e.clientX - drag.x)
      el.scrollTop = drag.top - (e.clientY - drag.y)
    }
    const up = () => {
      drag = null
      el.classList.remove('pv-grabbing')
    }
    el.addEventListener('pointerdown', down)
    window.addEventListener('pointermove', move)
    window.addEventListener('pointerup', up)
    return () => {
      el.removeEventListener('pointerdown', down)
      window.removeEventListener('pointermove', move)
      window.removeEventListener('pointerup', up)
    }
  }, [scrollRef])
}
