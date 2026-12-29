import { useEffect, useRef, useState } from 'react'
import { loadPdfJs, openPdf, type PdfDocument } from '../../ui/viewer/pdfjs.ts'

// Page previews for the page editor (§9.50): the PDF is opened once with pdf.js and each page is
// drawn on its own small canvas. Nothing is cached beyond the component (private documents).

const THUMB_WIDTH = 96

export type PdfState =
  | { status: 'loading' }
  | { status: 'failed' }
  | { status: 'ready'; doc: PdfDocument; pages: number }

// usePdf opens url (a same-origin inline content URL); a new url (a changed file) reopens it.
export function usePdf(url: string, enabled: boolean): PdfState {
  const [state, setState] = useState<PdfState>({ status: 'loading' })
  useEffect(() => {
    if (!enabled) return
    let live = true
    let destroy: (() => void) | null = null
    setState({ status: 'loading' })
    void (async () => {
      try {
        const pdfjs = await loadPdfJs()
        const task = openPdf(pdfjs, url)
        destroy = () => void task.destroy()
        const doc = await task.promise
        if (live) setState({ status: 'ready', doc, pages: doc.numPages })
      } catch {
        if (live) setState({ status: 'failed' })
      }
    })()
    return () => {
      live = false
      destroy?.()
    }
  }, [url, enabled])
  return state
}

export function PageThumb({ doc, page, label }: { doc: PdfDocument; page: number; label: string }) {
  const host = useRef<HTMLSpanElement>(null)
  useEffect(() => {
    let live = true
    let cancel: (() => void) | null = null
    void (async () => {
      try {
        const p = await doc.getPage(page)
        if (!live) return
        const base = p.getViewport({ scale: 1, rotation: p.rotate })
        const vp = p.getViewport({ scale: THUMB_WIDTH / base.width, rotation: p.rotate })
        const canvas = document.createElement('canvas')
        canvas.width = Math.floor(vp.width)
        canvas.height = Math.floor(vp.height)
        canvas.className = 'pg-canvas'
        canvas.setAttribute('aria-hidden', 'true')
        const task = p.render({ canvas, viewport: vp })
        cancel = () => task.cancel()
        await task.promise
        if (live && host.current) host.current.replaceChildren(canvas)
      } catch {
        // A page that cannot be drawn keeps its placeholder.
      }
    })()
    return () => {
      live = false
      cancel?.()
    }
  }, [doc, page])
  return (
    <span ref={host} className="pg-img" role="img" aria-label={label}>
      <span className="pg-ph">{page}</span>
    </span>
  )
}
