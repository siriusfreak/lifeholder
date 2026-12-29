import { type ReactNode, type Ref, useEffect, useState } from 'react'
import { useT } from '../../i18n/I18nProvider.tsx'
import { viewerMessages } from './i18n.ts'
import { stepZoom, type ViewState, type ZoomValue } from './zoom.ts'

const GLYPHS = {
  rotate: <path d="M20 11a8 8 0 1 0-2.3 5.7M20 4v7h-7" />,
  full: <path d="M4 9V4h5M20 9V4h-5M4 15v5h5M20 15v5h-5" />,
  exitFull: <path d="M9 4v5H4M15 4v5h5M9 20v-5H4M15 20v-5h5" />,
  thumbs: <path d="M4 4h6v7H4zM4 14h6v6H4zM14 4h6v16h-6z" />,
  copy: <path d="M8 8h11v12H8zM5 16V4h11" />,
  download: <path d="M12 4v12M7 11l5 5 5-5M4 20h16" />,
  fitWidth: <path d="M3 12h18M6 9l-3 3 3 3M18 9l3 3-3 3M3 4v16M21 4v16" />,
  fitPage: <path d="M6 3h12v18H6zM9 8h6M9 12h6M9 16h4" />,
} as const

export function Glyph({ name }: { name: keyof typeof GLYPHS }) {
  return (
    <svg
      width="18"
      height="18"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      {GLYPHS[name]}
    </svg>
  )
}

export function ToolButton({
  label,
  onClick,
  disabled,
  pressed,
  children,
  testId,
}: {
  label: string
  onClick: () => void
  disabled?: boolean
  pressed?: boolean
  children: ReactNode
  testId?: string
}) {
  return (
    <button
      type="button"
      className="btn icon pv-tool"
      aria-label={label}
      title={label}
      disabled={disabled}
      aria-pressed={pressed}
      data-testid={testId}
      onClick={onClick}
    >
      {children}
    </button>
  )
}

// ‹ [ 3 ] / 12 › — the field accepts a page number (Enter or blur).
export function PageNav({
  page,
  pages,
  onPage,
}: {
  page: number
  pages: number
  onPage: (p: number) => void
}) {
  const t = useT(viewerMessages)
  const [text, setText] = useState(String(page))
  useEffect(() => setText(String(page)), [page])
  const commit = () => {
    const n = Number(text)
    if (Number.isInteger(n) && n >= 1 && n <= pages) onPage(n)
    else setText(String(page))
  }
  return (
    // biome-ignore lint/a11y/useSemanticElements: an inline control group, not a form section.
    <div className="pv-pages" role="group" aria-label={t('viewer.pageOf', { page, pages })}>
      <ToolButton
        label={t('viewer.prev')}
        disabled={page <= 1}
        onClick={() => onPage(page - 1)}
        testId="viewer-prev"
      >
        ‹
      </ToolButton>
      <input
        className="fld pv-page-input"
        inputMode="numeric"
        aria-label={t('viewer.pageInput')}
        value={text}
        data-testid="viewer-page-input"
        onChange={(e) => setText(e.target.value.replace(/\D/g, '').slice(0, 5))}
        onBlur={commit}
        onKeyDown={(e) => {
          if (e.key === 'Enter') {
            e.preventDefault()
            commit()
          }
        }}
      />
      <span className="pv-pages-total" data-testid="viewer-page-count">
        / {pages}
      </span>
      <ToolButton
        label={t('viewer.next')}
        disabled={page >= pages}
        onClick={() => onPage(page + 1)}
        testId="viewer-next"
      >
        ›
      </ToolButton>
    </div>
  )
}

export function ZoomControls({
  zoom,
  scale,
  onZoom,
}: {
  zoom: ZoomValue
  scale: number
  onZoom: (z: ZoomValue) => void
}) {
  const t = useT(viewerMessages)
  const pct = Math.round(scale * 100)
  return (
    // biome-ignore lint/a11y/useSemanticElements: an inline control group, not a form section.
    <div className="pv-zoom" role="group" aria-label={t('viewer.zoomLevel', { pct })}>
      <ToolButton
        label={t('viewer.zoomOut')}
        onClick={() => onZoom(stepZoom(scale, -1))}
        testId="viewer-zoom-out"
      >
        −
      </ToolButton>
      <span className="pv-zoom-pct" data-testid="viewer-zoom">
        {pct}%
      </span>
      <ToolButton
        label={t('viewer.zoomIn')}
        onClick={() => onZoom(stepZoom(scale, 1))}
        testId="viewer-zoom-in"
      >
        +
      </ToolButton>
      <ToolButton
        label={t('viewer.fitWidth')}
        pressed={zoom === 'fit-width'}
        onClick={() => onZoom('fit-width')}
        testId="viewer-fit-width"
      >
        <Glyph name="fitWidth" />
      </ToolButton>
      <ToolButton
        label={t('viewer.fitPage')}
        pressed={zoom === 'fit-page'}
        onClick={() => onZoom('fit-page')}
        testId="viewer-fit-page"
      >
        <Glyph name="fitPage" />
      </ToolButton>
    </div>
  )
}

export function FindBox({
  value,
  onChange,
  onStep,
  status,
  inputRef,
}: {
  value: string
  onChange: (q: string) => void
  onStep: (dir: 1 | -1) => void
  status: string
  inputRef: Ref<HTMLInputElement>
}) {
  const t = useT(viewerMessages)
  return (
    <div className="pv-find">
      <input
        ref={inputRef}
        type="search"
        className="fld"
        placeholder={t('viewer.search')}
        aria-label={t('viewer.search')}
        value={value}
        maxLength={100}
        data-testid="viewer-find"
        onChange={(e) => onChange(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Enter') {
            e.preventDefault()
            onStep(e.shiftKey ? -1 : 1)
          } else if (e.key === 'Escape' && value) {
            e.preventDefault()
            e.stopPropagation()
            onChange('')
          }
        }}
      />
      {value && (
        <>
          <span
            className="pv-find-status muted xsmall"
            aria-live="polite"
            data-testid="viewer-find-status"
          >
            {status}
          </span>
          <ToolButton
            label={t('viewer.searchPrev')}
            onClick={() => onStep(-1)}
            testId="viewer-find-prev"
          >
            ↑
          </ToolButton>
          <ToolButton
            label={t('viewer.searchNext')}
            onClick={() => onStep(1)}
            testId="viewer-find-next"
          >
            ↓
          </ToolButton>
        </>
      )}
    </div>
  )
}

export interface CommonToolProps {
  view: ViewState
  onView: (patch: Partial<ViewState>) => void
  downloadUrl: string
  filename: string
  fullscreen: { active: boolean; toggle: () => void }
}

export function TailTools({
  downloadUrl,
  filename,
  fullscreen,
  children,
}: Pick<CommonToolProps, 'downloadUrl' | 'filename' | 'fullscreen'> & { children?: ReactNode }) {
  const t = useT(viewerMessages)
  return (
    <div className="pv-tail">
      {children}
      <ToolButton
        label={fullscreen.active ? t('viewer.exitFullscreen') : t('viewer.fullscreen')}
        pressed={fullscreen.active}
        onClick={fullscreen.toggle}
        testId="viewer-fullscreen"
      >
        <Glyph name={fullscreen.active ? 'exitFull' : 'full'} />
      </ToolButton>
      <a
        className="btn icon pv-tool"
        href={downloadUrl}
        download={filename}
        aria-label={t('viewer.download')}
        title={t('viewer.download')}
        data-testid="viewer-download"
      >
        <Glyph name="download" />
      </a>
    </div>
  )
}
