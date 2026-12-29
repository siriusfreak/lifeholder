import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useDescribeError } from '../../i18n/errors.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { countMatches, highlightDivs } from './highlight.ts'
import { useBoxSize, useDragPan, useViewerKeys, useZoomGestures } from './hooks.ts'
import { viewerMessages } from './i18n.ts'
import {
  type CommonToolProps,
  FindBox,
  Glyph,
  PageNav,
  TailTools,
  ToolButton,
  ZoomControls,
} from './parts.tsx'
import {
  loadPdfJs,
  openPdf,
  type PdfDocument,
  type PdfJsModule,
  type PdfLoadingTask,
  type PdfPage,
} from './pdfjs.ts'
import { fitScale, outputRatio, rotate, stepZoom } from './zoom.ts'

interface Size {
  width: number
  height: number
}

function viewportFor(page: PdfPage, scale: number, rotation: number) {
  return page.getViewport({ scale, rotation: (page.rotate + rotation) % 360 })
}

// Strings of a page's text items (cached per document): the find counter and "copy text" use them.
function usePageText(doc: PdfDocument | null) {
  const cache = useRef(new Map<number, Promise<string[]>>())
  // biome-ignore lint/correctness/useExhaustiveDependencies: a new document starts a new cache.
  useEffect(() => {
    cache.current = new Map()
  }, [doc])
  return useCallback(
    (n: number): Promise<string[]> => {
      if (!doc) return Promise.resolve([])
      let p = cache.current.get(n)
      if (!p) {
        p = doc
          .getPage(n)
          .then((page) => page.getTextContent())
          .then((tc) =>
            tc.items.map((it) =>
              'str' in it ? (it.str as string) + ('hasEOL' in it && it.hasEOL ? '\n' : '') : '',
            ),
          )
        cache.current.set(n, p)
      }
      return p
    },
    [doc],
  )
}

// A PDF drawn by pdf.js on a canvas, one page at a time (large scans render only the page shown
// plus visible thumbnails), with a selectable text layer for search highlights and copying.
export function PdfViewer({
  src,
  view,
  onView,
  downloadUrl,
  filename,
  fullscreen,
  query,
}: CommonToolProps & { src: string; query?: string | undefined }) {
  const t = useT(viewerMessages)
  const errorText = useDescribeError()
  const [pdfjs, setPdfjs] = useState<PdfJsModule | null>(null)
  const [doc, setDoc] = useState<PdfDocument | null>(null)
  const [error, setError] = useState<unknown>(null)
  const [pct, setPct] = useState<number | null>(null)

  useEffect(() => {
    let off = false
    let task: PdfLoadingTask | null = null
    setDoc(null)
    setError(null)
    setPct(null)
    loadPdfJs()
      .then((m) => {
        if (off) return null
        setPdfjs(m)
        task = openPdf(m, src)
        task.onProgress = ({ loaded, total }: { loaded: number; total: number }) => {
          if (total > 0) setPct(Math.min(100, Math.round((loaded / total) * 100)))
        }
        return task.promise
      })
      .then((d) => {
        if (!off && d) setDoc(d)
      })
      .catch((e: unknown) => {
        if (!off) setError(e)
      })
    return () => {
      off = true
      void task?.destroy()
    }
  }, [src])

  const pages = doc?.numPages ?? 0
  const page = Math.min(Math.max(1, view.page), Math.max(1, pages))
  const go = useCallback(
    (p: number) => {
      if (pages > 0 && p >= 1 && p <= pages && p !== view.page) onView({ page: p })
    },
    [pages, view.page, onView],
  )

  // Page size at scale 1 (rotated) decides the fit scales.
  const [size, setSize] = useState<Size | null>(null)
  useEffect(() => {
    if (!doc) return
    let off = false
    doc
      .getPage(page)
      .then((p) => {
        if (off) return
        const vp = viewportFor(p, 1, view.rotation)
        setSize({ width: vp.width, height: vp.height })
      })
      .catch(() => {})
    return () => {
      off = true
    }
  }, [doc, page, view.rotation])

  const scrollRef = useRef<HTMLDivElement>(null)
  const stageRef = useRef<HTMLDivElement>(null)
  const box = useBoxSize(scrollRef)
  const scale =
    typeof view.zoom === 'number'
      ? view.zoom
      : size && box.width > 0
        ? fitScale(view.zoom, size, box)
        : 1
  const setZoom = useCallback((z: CommonToolProps['view']['zoom']) => onView({ zoom: z }), [onView])

  useZoomGestures(scrollRef, stageRef, {
    scale,
    onZoom: (s) => setZoom(s),
    onSwipe: (dir) => go(page + dir),
  })
  useDragPan(scrollRef)

  // Find in document.
  const pageText = usePageText(doc)
  const findRef = useRef<HTMLInputElement>(null)
  const [find, setFind] = useState(query ?? '')
  const [needle, setNeedle] = useState(query ?? '')
  useEffect(() => {
    const h = setTimeout(() => setNeedle(find.trim()), 250)
    return () => clearTimeout(h)
  }, [find])
  const [counts, setCounts] = useState<number[] | null>(null)
  const [hit, setHit] = useState<{ page: number; index: number } | null>(null)
  const pageRef = useRef(page)
  pageRef.current = page
  const onViewRef = useRef(onView)
  onViewRef.current = onView
  useEffect(() => {
    setCounts(null)
    setHit(null)
    if (!doc || !needle) return
    let off = false
    ;(async () => {
      const out: number[] = []
      for (let p = 1; p <= doc.numPages; p++) {
        const items = await pageText(p)
        if (off) return
        out.push(countMatches(items, needle))
      }
      setCounts(out)
      // First match on or after the page being read (wrapping around).
      const from = pageRef.current
      for (let i = 0; i < out.length; i++) {
        const p = ((from - 1 + i) % out.length) + 1
        if ((out[p - 1] ?? 0) > 0) {
          setHit({ page: p, index: 0 })
          if (p !== from) onViewRef.current({ page: p })
          return
        }
      }
    })().catch(() => setCounts([]))
    return () => {
      off = true
    }
  }, [doc, needle, pageText])
  const total = counts?.reduce((a, b) => a + b, 0) ?? 0
  const ordinal =
    hit && counts ? counts.slice(0, hit.page - 1).reduce((a, b) => a + b, 0) + hit.index + 1 : 0
  const stepHit = (dir: 1 | -1) => {
    if (!counts || total === 0) return
    let p = hit?.page ?? page
    let i = (hit?.index ?? -1) + dir
    for (let guard = 0; guard <= counts.length; guard++) {
      const n = counts[p - 1] ?? 0
      if (i >= 0 && i < n) {
        setHit({ page: p, index: i })
        go(p)
        return
      }
      p = dir === 1 ? (p % counts.length) + 1 : ((p - 2 + counts.length) % counts.length) + 1
      i = dir === 1 ? 0 : (counts[p - 1] ?? 0) - 1
    }
  }
  const findStatus = !needle
    ? ''
    : counts === null
      ? t('viewer.searching')
      : total === 0
        ? t('viewer.noMatches')
        : t('viewer.matches', { n: ordinal || 1, total })

  const [thumbs, setThumbs] = useState(false)
  const [copied, setCopied] = useState<'ok' | 'fail' | null>(null)
  const copyPage = async () => {
    try {
      const items = await pageText(page)
      await navigator.clipboard.writeText(items.join('').trim())
      setCopied('ok')
    } catch {
      setCopied('fail')
    }
    setTimeout(() => setCopied(null), 2000)
  }

  useViewerKeys({
    prev: () => go(page - 1),
    next: () => go(page + 1),
    first: () => go(1),
    last: () => go(pages),
    zoomIn: () => setZoom(stepZoom(scale, 1)),
    zoomOut: () => setZoom(stepZoom(scale, -1)),
    fitWidth: () => setZoom('fit-width'),
    rotate: () => onView({ rotation: rotate(view.rotation) }),
    fullscreen: fullscreen.toggle,
    find: () => {
      findRef.current?.focus()
      findRef.current?.select()
    },
    canArrowPage: () => {
      const el = scrollRef.current
      return !el || el.scrollWidth <= el.clientWidth + 2
    },
  })

  return (
    <>
      <div className="pv-toolbar" role="toolbar" aria-label={t('viewer.toolbar')}>
        {pages > 1 && (
          <ToolButton
            label={t('viewer.thumbs')}
            pressed={thumbs}
            onClick={() => setThumbs((v) => !v)}
            testId="viewer-thumbs-toggle"
          >
            <Glyph name="thumbs" />
          </ToolButton>
        )}
        {pages > 0 && <PageNav page={page} pages={pages} onPage={go} />}
        <ZoomControls zoom={view.zoom} scale={scale} onZoom={setZoom} />
        <ToolButton
          label={t('viewer.rotate')}
          onClick={() => onView({ rotation: rotate(view.rotation) })}
          testId="viewer-rotate"
        >
          <Glyph name="rotate" />
        </ToolButton>
        <FindBox
          value={find}
          onChange={setFind}
          onStep={stepHit}
          status={findStatus}
          inputRef={findRef}
        />
        <TailTools downloadUrl={downloadUrl} filename={filename} fullscreen={fullscreen}>
          <ToolButton
            label={copied === 'ok' ? t('viewer.copied') : t('viewer.copy')}
            onClick={() => void copyPage()}
            disabled={!doc}
            testId="viewer-copy"
          >
            <Glyph name="copy" />
          </ToolButton>
        </TailTools>
      </div>
      {copied && (
        <div className="pv-toast" role="status" data-testid="viewer-copied">
          {copied === 'ok' ? t('viewer.copied') : t('viewer.copyFailed')}
        </div>
      )}
      <div className="pv-body">
        {thumbs && pdfjs && doc && (
          <PdfThumbs doc={doc} current={page} rotation={view.rotation} onPick={go} />
        )}
        <div className="pv-scroll" ref={scrollRef} data-testid="viewer-scroll">
          {error ? (
            <div className="notice error pv-msg" role="alert" data-testid="viewer-error">
              {t('viewer.error', { reason: errorText(error) })}
            </div>
          ) : !doc || !pdfjs ? (
            <div className="pv-msg muted" role="status" data-testid="viewer-loading">
              <span className="spinner" aria-hidden="true" />{' '}
              {pct === null ? t('viewer.loading') : t('viewer.loadingPct', { pct })}
            </div>
          ) : (
            <div className="pv-stage" ref={stageRef}>
              <PdfPageView
                pdfjs={pdfjs}
                doc={doc}
                page={page}
                scale={scale}
                rotation={view.rotation}
                estimate={size ? { width: size.width * scale, height: size.height * scale } : null}
                query={counts && total > 0 ? needle : ''}
                active={hit && hit.page === page ? hit.index : null}
                onError={setError}
              />
            </div>
          )}
        </div>
      </div>
    </>
  )
}

function PdfPageView({
  pdfjs,
  doc,
  page,
  scale,
  rotation,
  estimate,
  query,
  active,
  onError,
}: {
  pdfjs: PdfJsModule
  doc: PdfDocument
  page: number
  scale: number
  rotation: number
  estimate: Size | null
  query: string
  active: number | null
  onError: (e: unknown) => void
}) {
  const holderRef = useRef<HTMLDivElement>(null)
  const textRef = useRef<HTMLDivElement>(null)
  const divs = useRef<HTMLElement[]>([])
  const [dims, setDims] = useState<Size | null>(null)
  const [textVersion, setTextVersion] = useState(0)
  const [rendering, setRendering] = useState(true)

  useEffect(() => {
    let off = false
    let task: { cancel: () => void } | null = null
    let layer: { cancel: () => void } | null = null
    setRendering(true)
    ;(async () => {
      const p = await doc.getPage(page)
      if (off) return
      const vp = viewportFor(p, scale, rotation)
      const ratio = outputRatio(vp.width, vp.height, window.devicePixelRatio)
      // A fresh canvas per render: the previous one stays on screen until this one is done.
      const canvas = document.createElement('canvas')
      canvas.width = Math.floor(vp.width * ratio)
      canvas.height = Math.floor(vp.height * ratio)
      canvas.style.width = `${Math.floor(vp.width)}px`
      canvas.style.height = `${Math.floor(vp.height)}px`
      canvas.className = 'pv-canvas'
      canvas.dataset.testid = 'viewer-canvas'
      const render = p.render({
        canvas,
        viewport: vp,
        ...(ratio !== 1 ? { transform: [ratio, 0, 0, ratio, 0, 0] } : {}),
      })
      task = render
      await render.promise
      if (off) return
      holderRef.current?.replaceChildren(canvas)
      setDims({ width: Math.floor(vp.width), height: Math.floor(vp.height) })
      setRendering(false)
      const text = textRef.current
      if (!text) return
      text.replaceChildren()
      text.style.setProperty('--total-scale-factor', String(vp.scale))
      const tl = new pdfjs.TextLayer({
        textContentSource: p.streamTextContent(),
        container: text,
        viewport: vp,
      })
      layer = tl
      await tl.render()
      if (off) return
      divs.current = tl.textDivs
      setTextVersion((v) => v + 1)
    })().catch((e: unknown) => {
      if (off || (e instanceof Error && e.name === 'RenderingCancelledException')) return
      onError(e)
    })
    return () => {
      off = true
      task?.cancel()
      layer?.cancel()
    }
  }, [pdfjs, doc, page, scale, rotation, onError])

  // biome-ignore lint/correctness/useExhaustiveDependencies: textVersion re-applies marks to a new text layer.
  useEffect(() => {
    const sel = highlightDivs(divs.current, query, active)
    sel?.scrollIntoView?.({ block: 'center', inline: 'nearest' })
  }, [query, active, textVersion])

  const w = dims?.width ?? estimate?.width
  const h = dims?.height ?? estimate?.height
  return (
    <div
      className="pv-page"
      style={w && h ? { width: w, height: h } : undefined}
      data-testid="viewer-page"
      data-page={page}
      data-rendering={rendering}
    >
      <div ref={holderRef} className="pv-canvas-holder" />
      <div ref={textRef} className="pv-text" />
    </div>
  )
}

// Page thumbnails, rendered only while visible.
function PdfThumbs({
  doc,
  current,
  rotation,
  onPick,
}: {
  doc: PdfDocument
  current: number
  rotation: number
  onPick: (p: number) => void
}) {
  const t = useT(viewerMessages)
  const list = useMemo(() => Array.from({ length: doc.numPages }, (_, i) => i + 1), [doc])
  const rootRef = useRef<HTMLElement>(null)
  // biome-ignore lint/correctness/useExhaustiveDependencies: keep the current page's thumbnail in view.
  useEffect(() => {
    rootRef.current?.querySelector('[aria-current="page"]')?.scrollIntoView?.({ block: 'nearest' })
  }, [current])
  return (
    <nav
      className="pv-thumbs"
      aria-label={t('viewer.thumbs')}
      ref={rootRef}
      data-testid="viewer-thumbs"
    >
      {list.map((n) => (
        <PdfThumb
          key={n}
          doc={doc}
          page={n}
          rotation={rotation}
          current={n === current}
          label={t('viewer.thumb', { page: n })}
          onPick={() => onPick(n)}
        />
      ))}
    </nav>
  )
}

const THUMB_WIDTH = 96

function PdfThumb({
  doc,
  page,
  rotation,
  current,
  label,
  onPick,
}: {
  doc: PdfDocument
  page: number
  rotation: number
  current: boolean
  label: string
  onPick: () => void
}) {
  const ref = useRef<HTMLButtonElement>(null)
  const [visible, setVisible] = useState(typeof IntersectionObserver === 'undefined')
  useEffect(() => {
    const el = ref.current
    if (!el || visible || typeof IntersectionObserver === 'undefined') return
    const io = new IntersectionObserver((entries) => {
      if (entries.some((e) => e.isIntersecting)) setVisible(true)
    })
    io.observe(el)
    return () => io.disconnect()
  }, [visible])
  useEffect(() => {
    if (!visible) return
    let off = false
    let task: { cancel: () => void } | null = null
    ;(async () => {
      const p = await doc.getPage(page)
      if (off) return
      const base = viewportFor(p, 1, rotation)
      const vp = viewportFor(p, THUMB_WIDTH / base.width, rotation)
      const ratio = outputRatio(vp.width, vp.height, window.devicePixelRatio)
      const canvas = document.createElement('canvas')
      canvas.width = Math.floor(vp.width * ratio)
      canvas.height = Math.floor(vp.height * ratio)
      canvas.style.width = `${Math.floor(vp.width)}px`
      const r = p.render({
        canvas,
        viewport: vp,
        ...(ratio !== 1 ? { transform: [ratio, 0, 0, ratio, 0, 0] } : {}),
      })
      task = r
      await r.promise
      if (!off) ref.current?.querySelector('.pv-thumb-img')?.replaceChildren(canvas)
    })().catch(() => {})
    return () => {
      off = true
      task?.cancel()
    }
  }, [visible, doc, page, rotation])
  return (
    <button
      ref={ref}
      type="button"
      className="pv-thumb"
      aria-label={label}
      aria-current={current ? 'page' : undefined}
      data-testid="viewer-thumb"
      onClick={onPick}
    >
      <span className="pv-thumb-img" />
      <span>{page}</span>
    </button>
  )
}
