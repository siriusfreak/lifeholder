import { type RefObject, useEffect, useState } from 'react'
import { loadPdfJs, openPdf } from './pdfjs.ts'

// First-page thumbnails of PDFs for document lists. The server has no PDF rasteriser, so the
// browser renders them with pdf.js: only for cards that scroll into view, two at a time, once per
// file version (id + sha256). Results are kept in this page's memory only: a preview of a private
// document (mail ones included) must not outlive the session in the browser profile, where the
// other person on a shared computer could read it, so nothing goes to IndexedDB or other storage
// and logging out (a full page load) drops them. A file that fails, or is too big to fetch for a
// preview, shows the placeholder.

export interface ThumbSource {
  id: string
  sha256: string
  mimeType: string
  sizeBytes: number
  url: string // inline content URL
}

export type ThumbState = { status: 'idle' | 'loading' | 'none' } | { status: 'ready'; url: string }

// Bigger PDFs (long multi-page scans) are not downloaded just for a preview.
export const MAX_THUMB_SOURCE_BYTES = 15 << 20
const THUMB_WIDTH = 320
const CONCURRENCY = 2
// Bounds the memory cache; the oldest previews are released first.
export const MAX_CACHED_THUMBS = 400
// Earlier builds kept previews in this IndexedDB database; it is removed once per page load.
export const LEGACY_DB_NAME = 'lh-doc-thumbs'

const memory = new Map<string, string | null>()
const inflight = new Map<string, Promise<string | null>>()
let running = 0
const queue: (() => void)[] = []

function key(s: ThumbSource) {
  return `${s.id}:${s.sha256}`
}

function schedule<T>(fn: () => Promise<T>): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    const run = () => {
      running++
      fn()
        .then(resolve, reject)
        .finally(() => {
          running--
          queue.shift()?.()
        })
    }
    if (running < CONCURRENCY) run()
    else queue.push(run)
  })
}

let legacyDropped = false
function dropLegacyStore() {
  if (legacyDropped) return
  legacyDropped = true
  try {
    if (typeof indexedDB !== 'undefined') indexedDB.deleteDatabase(LEGACY_DB_NAME)
  } catch {
    // Blocked storage: there is nothing to remove either.
  }
}

function remember(k: string, url: string | null) {
  memory.delete(k)
  memory.set(k, url)
  while (memory.size > MAX_CACHED_THUMBS) {
    const oldest = memory.keys().next().value as string
    const u = memory.get(oldest)
    memory.delete(oldest)
    if (u) URL.revokeObjectURL(u)
  }
}

async function renderPdfThumb(url: string): Promise<Blob | null> {
  const pdfjs = await loadPdfJs()
  const task = openPdf(pdfjs, url)
  try {
    const doc = await task.promise
    const page = await doc.getPage(1)
    const base = page.getViewport({ scale: 1 })
    const vp = page.getViewport({ scale: THUMB_WIDTH / base.width })
    const canvas = document.createElement('canvas')
    canvas.width = Math.floor(vp.width)
    canvas.height = Math.floor(vp.height)
    await page.render({ canvas, viewport: vp }).promise
    return await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, 'image/jpeg', 0.8))
  } finally {
    void task.destroy()
  }
}

// The thumbnail's object URL, or null when there is none to show.
export function thumbnail(s: ThumbSource): Promise<string | null> {
  const k = key(s)
  if (memory.has(k)) return Promise.resolve(memory.get(k) ?? null)
  let p = inflight.get(k)
  if (!p) {
    dropLegacyStore()
    p = (async () => {
      const blob = (await schedule(() => renderPdfThumb(s.url)).catch(() => null)) ?? null
      const url = blob ? URL.createObjectURL(blob) : null
      remember(k, url)
      return url
    })().finally(() => inflight.delete(k))
    inflight.set(k, p)
  }
  return p
}

export function canThumbnail(s: Pick<ThumbSource, 'mimeType' | 'sizeBytes'>): boolean {
  return (
    s.mimeType === 'application/pdf' && s.sizeBytes > 0 && s.sizeBytes <= MAX_THUMB_SOURCE_BYTES
  )
}

// The thumbnail of a card once it is on screen (IntersectionObserver); without one (old browsers,
// tests) nothing is generated and the placeholder stays.
export function useThumbnail(
  source: ThumbSource | null,
  ref: RefObject<HTMLElement | null>,
): ThumbState {
  const [state, setState] = useState<ThumbState>(() => {
    if (!source) return { status: 'none' }
    const cached = memory.get(key(source))
    if (cached) return { status: 'ready', url: cached }
    return { status: memory.has(key(source)) ? 'none' : 'idle' }
  })
  const k = source ? key(source) : ''
  // biome-ignore lint/correctness/useExhaustiveDependencies: the key stands for the source.
  useEffect(() => {
    if (!source || !canThumbnail(source)) {
      setState({ status: 'none' })
      return
    }
    const cached = memory.get(k)
    if (cached !== undefined) {
      setState(cached ? { status: 'ready', url: cached } : { status: 'none' })
      return
    }
    const el = ref.current
    if (!el || typeof IntersectionObserver === 'undefined') return
    let off = false
    const io = new IntersectionObserver(
      (entries) => {
        if (!entries.some((e) => e.isIntersecting)) return
        io.disconnect()
        setState({ status: 'loading' })
        thumbnail(source).then((url) => {
          if (!off) setState(url ? { status: 'ready', url } : { status: 'none' })
        })
      },
      { rootMargin: '200px' },
    )
    io.observe(el)
    return () => {
      off = true
      io.disconnect()
    }
  }, [k])
  return state
}

// For tests.
export function resetThumbnailCache() {
  memory.clear()
  inflight.clear()
  legacyDropped = false
}
