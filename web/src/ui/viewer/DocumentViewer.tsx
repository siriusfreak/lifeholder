import './viewer.css'
import { useCallback, useEffect, useRef, useState } from 'react'
import { useDescribeError } from '../../i18n/errors.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { useBoxSize, useDragPan, useFullscreen, useViewerKeys, useZoomGestures } from './hooks.ts'
import { viewerMessages } from './i18n.ts'
import { PdfViewer } from './PdfViewer.tsx'
import { type CommonToolProps, Glyph, TailTools, ToolButton, ZoomControls } from './parts.tsx'
import { fitScale, rotate, stepZoom, type ViewState, viewerKind, type ZoomValue } from './zoom.ts'

export type { ViewState, ZoomValue } from './zoom.ts'

export interface DocumentViewerProps {
  // Same-origin URL of the file (served inline); fetched with the session cookie.
  src: string
  // Same-origin URL that downloads the file (Content-Disposition: attachment).
  downloadUrl: string
  mimeType: string
  filename: string
  view: ViewState
  onViewChange: (patch: Partial<ViewState>) => void
  // Words to find right away (the list's search).
  query?: string | undefined
  testId?: string
}

// Reusable in-app viewer: PDFs through pdf.js on a canvas (never an iframe: the app keeps
// frame-ancestors 'none'), images with zoom/rotate/pan, plain text; anything else offers a
// download. Page, zoom and rotation are controlled by the caller (the documents route keeps them in
// the URL).
export function DocumentViewer({
  src,
  downloadUrl,
  mimeType,
  filename,
  view,
  onViewChange,
  query,
  testId = 'document-viewer',
}: DocumentViewerProps) {
  const t = useT(viewerMessages)
  const rootRef = useRef<HTMLElement>(null)
  const fullscreen = useFullscreen(rootRef)
  const kind = viewerKind(mimeType)
  const common: CommonToolProps = { view, onView: onViewChange, downloadUrl, filename, fullscreen }
  return (
    <section
      ref={rootRef}
      className={`pv${fullscreen.overlay ? ' pv-overlay' : ''}${fullscreen.active ? ' pv-is-full' : ''}`}
      aria-label={t('viewer.label')}
      data-testid={testId}
      data-kind={kind}
    >
      {kind === 'pdf' ? (
        <PdfViewer src={src} query={query} {...common} />
      ) : kind === 'image' ? (
        <ImageViewer src={src} {...common} />
      ) : kind === 'text' ? (
        <TextViewer src={src} {...common} />
      ) : (
        <>
          <div className="pv-toolbar" role="toolbar" aria-label={t('viewer.toolbar')}>
            <TailTools downloadUrl={downloadUrl} filename={filename} fullscreen={fullscreen} />
          </div>
          <div className="pv-msg" data-testid="viewer-unsupported">
            <p className="muted">{t('viewer.cannotShow')}</p>
            <a className="btn pri" href={downloadUrl} download={filename}>
              {t('viewer.download')}
            </a>
          </div>
        </>
      )}
    </section>
  )
}

function ImageViewer({
  src,
  view,
  onView,
  downloadUrl,
  filename,
  fullscreen,
}: CommonToolProps & { src: string }) {
  const t = useT(viewerMessages)
  const scrollRef = useRef<HTMLDivElement>(null)
  const stageRef = useRef<HTMLDivElement>(null)
  const box = useBoxSize(scrollRef)
  const [natural, setNatural] = useState<{ width: number; height: number } | null>(null)
  const [failed, setFailed] = useState(false)
  // biome-ignore lint/correctness/useExhaustiveDependencies: a new file is measured again.
  useEffect(() => {
    setNatural(null)
    setFailed(false)
  }, [src])
  const sideways = view.rotation === 90 || view.rotation === 270
  const rotated = natural
    ? sideways
      ? { width: natural.height, height: natural.width }
      : natural
    : null
  const scale =
    typeof view.zoom === 'number'
      ? view.zoom
      : rotated && box.width > 0
        ? Math.min(fitScale(view.zoom, rotated, box), 1.5)
        : 1
  const setZoom = useCallback((z: ZoomValue) => onView({ zoom: z }), [onView])
  useZoomGestures(scrollRef, stageRef, { scale, onZoom: setZoom })
  useDragPan(scrollRef)
  useViewerKeys({
    zoomIn: () => setZoom(stepZoom(scale, 1)),
    zoomOut: () => setZoom(stepZoom(scale, -1)),
    fitWidth: () => setZoom('fit-width'),
    rotate: () => onView({ rotation: rotate(view.rotation) }),
    fullscreen: fullscreen.toggle,
  })
  return (
    <>
      <div className="pv-toolbar" role="toolbar" aria-label={t('viewer.toolbar')}>
        <ZoomControls zoom={view.zoom} scale={scale} onZoom={setZoom} />
        <ToolButton
          label={t('viewer.rotate')}
          onClick={() => onView({ rotation: rotate(view.rotation) })}
          testId="viewer-rotate"
        >
          <Glyph name="rotate" />
        </ToolButton>
        <TailTools downloadUrl={downloadUrl} filename={filename} fullscreen={fullscreen} />
      </div>
      <div className="pv-body">
        <div className="pv-scroll" ref={scrollRef} data-testid="viewer-scroll">
          {failed ? (
            <div className="pv-msg" data-testid="viewer-image-error">
              <p className="muted">{t('viewer.imageError')}</p>
              <a className="btn pri" href={downloadUrl} download={filename}>
                {t('viewer.download')}
              </a>
            </div>
          ) : (
            <div
              className="pv-stage pv-image-stage"
              ref={stageRef}
              style={
                rotated
                  ? { width: rotated.width * scale, height: rotated.height * scale }
                  : undefined
              }
            >
              <img
                src={src}
                alt={filename}
                className="pv-image"
                data-testid="viewer-image"
                draggable={false}
                style={
                  natural
                    ? {
                        width: natural.width * scale,
                        height: natural.height * scale,
                        transform: `translate(-50%, -50%) rotate(${view.rotation}deg)`,
                      }
                    : { visibility: 'hidden' }
                }
                onLoad={(e) =>
                  setNatural({
                    width: e.currentTarget.naturalWidth || 1,
                    height: e.currentTarget.naturalHeight || 1,
                  })
                }
                onError={() => setFailed(true)}
              />
            </div>
          )}
        </div>
      </div>
    </>
  )
}

// Text, CSV and XML files: the first megabyte as plain text.
const MAX_TEXT = 1 << 20

function TextViewer({ src, downloadUrl, filename, fullscreen }: CommonToolProps & { src: string }) {
  const t = useT(viewerMessages)
  const errorText = useDescribeError()
  const [text, setText] = useState<string | null>(null)
  const [error, setError] = useState<unknown>(null)
  useEffect(() => {
    const ctl = new AbortController()
    setText(null)
    setError(null)
    fetch(src, { credentials: 'same-origin', signal: ctl.signal })
      .then((r) => {
        if (!r.ok) throw new Error(`HTTP ${r.status}`)
        return r.text()
      })
      .then(setText)
      .catch((e: unknown) => {
        if (!ctl.signal.aborted) setError(e)
      })
    return () => ctl.abort()
  }, [src])
  useViewerKeys({ fullscreen: fullscreen.toggle })
  return (
    <>
      <div className="pv-toolbar" role="toolbar" aria-label={t('viewer.toolbar')}>
        <TailTools downloadUrl={downloadUrl} filename={filename} fullscreen={fullscreen} />
      </div>
      <div className="pv-body">
        <div className="pv-scroll pv-text-scroll" data-testid="viewer-scroll">
          {error ? (
            <div className="notice error pv-msg" role="alert">
              {t('viewer.error', { reason: errorText(error) })}
            </div>
          ) : text === null ? (
            <div className="pv-msg muted" role="status">
              {t('viewer.loading')}
            </div>
          ) : (
            <>
              {text.length > MAX_TEXT && <p className="muted small">{t('viewer.textTruncated')}</p>}
              <pre className="pv-plain" data-testid="viewer-text">
                {text.slice(0, MAX_TEXT)}
              </pre>
            </>
          )}
        </div>
      </div>
    </>
  )
}
