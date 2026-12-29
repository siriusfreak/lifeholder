import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../../i18n/I18nProvider.tsx'
import { DocumentViewer } from './DocumentViewer.tsx'
import { createFakePdfJs, type FakePdf } from './fakePdfJs.ts'
import { countMatches, findAll, highlightDivs } from './highlight.ts'
import {
  clampScale,
  DEFAULT_VIEW,
  fitScale,
  outputRatio,
  parsePage,
  parseRotation,
  parseZoom,
  rotate,
  stepZoom,
  type ViewState,
  viewerKind,
  zoomParam,
} from './zoom.ts'

const pdf = vi.hoisted(() => ({ current: null as FakePdf | null }))

vi.mock('./pdfjs.ts', () => ({
  loadPdfJs: async () => pdf.current?.module,
  openPdf: (m: { getDocument: (p: { url: string }) => unknown }, url: string) =>
    m.getDocument({ url }),
}))

function Harness({
  mime = 'application/pdf',
  initial = DEFAULT_VIEW,
  query,
  onChange,
}: {
  mime?: string
  initial?: ViewState
  query?: string
  onChange?: (p: Partial<ViewState>) => void
}) {
  const [view, setView] = useState(initial)
  return (
    <DocumentViewer
      src="/api/documents/d1/content?disposition=inline"
      downloadUrl="/api/documents/d1/content"
      mimeType={mime}
      filename="rewe.pdf"
      view={view}
      query={query}
      onViewChange={(p) => {
        onChange?.(p)
        setView((v) => ({ ...v, ...p }))
      }}
    />
  )
}

function renderViewer(props: Parameters<typeof Harness>[0] = {}) {
  const user = userEvent.setup()
  const view = render(
    <I18nProvider initialLocale="ru">
      <Harness {...props} />
    </I18nProvider>,
  )
  return { ...view, user }
}

describe('DocumentViewer (PDF)', () => {
  beforeEach(() => {
    pdf.current = createFakePdfJs({
      pages: [
        ['REWE Markt GmbH', 'Bio Vollmilch 1,29'],
        ['Seite zwei'],
        ['SUMME 54,12', 'rewe dankt'],
      ],
    })
  })

  it('renders the first page on a canvas with a text layer and the page count', async () => {
    renderViewer()
    expect(await screen.findByTestId('viewer-page-count')).toHaveTextContent('/ 3')
    await waitFor(() =>
      expect(pdf.current?.rendered).toContainEqual({ page: 1, scale: 1, rotation: 0 }),
    )
    expect(pdf.current?.urls[0]).toBe('/api/documents/d1/content?disposition=inline')
    expect(await screen.findByText('REWE Markt GmbH')).toBeInTheDocument()
    expect(screen.getByTestId('viewer-page')).toHaveAttribute('data-page', '1')
    expect(screen.getByTestId('viewer-download')).toHaveAttribute(
      'href',
      '/api/documents/d1/content',
    )
  })

  it('turns pages with buttons, ←/→, PageUp/PageDown, Home/End and the page field', async () => {
    const onChange = vi.fn()
    const { user } = renderViewer({ onChange })
    await screen.findByTestId('viewer-page-count')
    await user.click(screen.getByTestId('viewer-next'))
    expect(onChange).toHaveBeenLastCalledWith({ page: 2 })
    await user.keyboard('{ArrowRight}')
    expect(onChange).toHaveBeenLastCalledWith({ page: 3 })
    expect(screen.getByTestId('viewer-next')).toBeDisabled()
    await user.keyboard('{PageUp}')
    expect(onChange).toHaveBeenLastCalledWith({ page: 2 })
    await user.keyboard('{Home}')
    expect(onChange).toHaveBeenLastCalledWith({ page: 1 })
    await user.keyboard('{End}')
    expect(onChange).toHaveBeenLastCalledWith({ page: 3 })
    const field = screen.getByTestId('viewer-page-input')
    await user.clear(field)
    await user.type(field, '2{Enter}')
    expect(onChange).toHaveBeenLastCalledWith({ page: 2 })
    await waitFor(() => expect(pdf.current?.rendered.at(-1)?.page).toBe(2))
  })

  it('zooms with +/−, fit buttons, keys and Ctrl+wheel; rotates by 90°', async () => {
    const onChange = vi.fn()
    const { user } = renderViewer({ onChange })
    await screen.findByTestId('viewer-page-count')
    expect(screen.getByTestId('viewer-zoom')).toHaveTextContent('100%')
    await user.click(screen.getByTestId('viewer-zoom-in'))
    expect(onChange).toHaveBeenLastCalledWith({ zoom: 1.1 })
    expect(screen.getByTestId('viewer-zoom')).toHaveTextContent('110%')
    await user.keyboard('-')
    expect(onChange).toHaveBeenLastCalledWith({ zoom: 1 })
    await user.click(screen.getByTestId('viewer-fit-page'))
    expect(onChange).toHaveBeenLastCalledWith({ zoom: 'fit-page' })
    await user.keyboard('0')
    expect(onChange).toHaveBeenLastCalledWith({ zoom: 'fit-width' })

    vi.useFakeTimers({ shouldAdvanceTime: true })
    fireEvent.wheel(screen.getByTestId('viewer-scroll'), { deltaY: -200, ctrlKey: true })
    act(() => {
      vi.advanceTimersByTime(300)
    })
    vi.useRealTimers()
    const last = onChange.mock.lastCall?.[0] as Partial<ViewState>
    expect(typeof last.zoom).toBe('number')
    expect(last.zoom as number).toBeGreaterThan(1)

    await user.click(screen.getByTestId('viewer-rotate'))
    expect(onChange).toHaveBeenLastCalledWith({ rotation: 90 })
    await user.keyboard('r')
    expect(onChange).toHaveBeenLastCalledWith({ rotation: 180 })
    await waitFor(() => expect(pdf.current?.rendered.at(-1)?.rotation).toBe(180))
  })

  it('finds text across pages, highlights matches and steps through them', async () => {
    const onChange = vi.fn()
    const { user, container } = renderViewer({ onChange, query: 'rewe' })
    // The list's search arrives as the first find.
    await waitFor(() =>
      expect(screen.getByTestId('viewer-find-status')).toHaveTextContent('1 из 2'),
    )
    await waitFor(() => expect(container.querySelectorAll('mark.pv-hit')).toHaveLength(1))
    expect(container.querySelector('mark.pv-hit.sel')).toHaveTextContent('REWE')

    await user.click(screen.getByTestId('viewer-find-next'))
    expect(onChange).toHaveBeenLastCalledWith({ page: 3 })
    expect(screen.getByTestId('viewer-find-status')).toHaveTextContent('2 из 2')
    await waitFor(() =>
      expect(container.querySelector('mark.pv-hit.sel')).toHaveTextContent('rewe'),
    )

    // Ctrl+F focuses the field; a word that is not there says so.
    await user.keyboard('{Control>}f{/Control}')
    expect(screen.getByTestId('viewer-find')).toHaveFocus()
    await user.clear(screen.getByTestId('viewer-find'))
    await user.type(screen.getByTestId('viewer-find'), 'Steuer')
    await waitFor(() =>
      expect(screen.getByTestId('viewer-find-status')).toHaveTextContent('нет совпадений'),
    )
  })

  it('copies the text of the page', async () => {
    const { user } = renderViewer()
    // user-event installs its clipboard in setup; watch that one.
    const writeText = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    await screen.findByTestId('viewer-page-count')
    await user.click(screen.getByTestId('viewer-copy'))
    expect(await screen.findByTestId('viewer-copied')).toHaveTextContent('Текст скопирован')
    expect(writeText).toHaveBeenCalledWith('REWE Markt GmbH\nBio Vollmilch 1,29')
  })

  it('shows page thumbnails and jumps to a page', async () => {
    const onChange = vi.fn()
    const { user } = renderViewer({ onChange })
    await screen.findByTestId('viewer-page-count')
    await user.click(screen.getByTestId('viewer-thumbs-toggle'))
    const thumbs = await screen.findAllByTestId('viewer-thumb')
    expect(thumbs).toHaveLength(3)
    expect(thumbs[0]).toHaveAttribute('aria-current', 'page')
    await user.click(thumbs[2] as HTMLElement)
    expect(onChange).toHaveBeenLastCalledWith({ page: 3 })
  })

  it('falls back to a CSS full-screen overlay where the Fullscreen API is missing', async () => {
    const { user } = renderViewer()
    await screen.findByTestId('viewer-page-count')
    await user.click(screen.getByTestId('viewer-fullscreen'))
    expect(screen.getByTestId('document-viewer')).toHaveClass('pv-overlay')
    await user.keyboard('{Escape}')
    expect(screen.getByTestId('document-viewer')).not.toHaveClass('pv-overlay')
  })

  it('reports a file that cannot be opened', async () => {
    pdf.current = createFakePdfJs({ pages: [], fail: new Error('Invalid PDF structure.') })
    renderViewer()
    expect(await screen.findByTestId('viewer-error')).toHaveTextContent(
      'Не удалось открыть документ',
    )
  })
})

describe('DocumentViewer (other types)', () => {
  it('shows images with zoom and rotate, and a download when the browser cannot decode them', async () => {
    const onChange = vi.fn()
    const { user } = renderViewer({ mime: 'image/jpeg', onChange })
    const img = screen.getByTestId('viewer-image')
    expect(img).toHaveAttribute('src', '/api/documents/d1/content?disposition=inline')
    Object.defineProperty(img, 'naturalWidth', { value: 1000 })
    Object.defineProperty(img, 'naturalHeight', { value: 500 })
    fireEvent.load(img)
    await user.click(screen.getByTestId('viewer-rotate'))
    expect(onChange).toHaveBeenLastCalledWith({ rotation: 90 })
    expect(img.style.transform).toContain('rotate(90deg)')
    await user.click(screen.getByTestId('viewer-zoom-in'))
    expect(onChange).toHaveBeenLastCalledWith({ zoom: 1.1 })
    fireEvent.error(img)
    expect(screen.getByTestId('viewer-image-error')).toHaveTextContent('HEIC')
  })

  it('offers a download for types it cannot show', () => {
    renderViewer({ mime: 'application/zip' })
    expect(screen.getByTestId('viewer-unsupported')).toHaveTextContent('Скачать')
  })
})

describe('viewer helpers', () => {
  it('parses and writes the URL state', () => {
    expect(parseZoom(null)).toBe('fit-width')
    expect(parseZoom('p')).toBe('fit-page')
    expect(parseZoom('150')).toBe(1.5)
    expect(parseZoom('9999')).toBe('fit-width')
    expect(parseZoom('abc')).toBe('fit-width')
    expect(zoomParam('fit-width')).toBeNull()
    expect(zoomParam(1.25)).toBe('125')
    expect(parsePage('3')).toBe(3)
    expect(parsePage('0')).toBe(1)
    expect(parsePage('x')).toBe(1)
    expect(parseRotation('270')).toBe(270)
    expect(parseRotation('45')).toBe(0)
    expect(rotate(270)).toBe(0)
    expect(rotate(0, -90)).toBe(270)
  })

  it('computes fit scales, zoom steps and canvas ratios', () => {
    expect(fitScale('fit-width', { width: 600, height: 800 }, { width: 900, height: 400 })).toBe(
      1.5,
    )
    expect(fitScale('fit-page', { width: 600, height: 800 }, { width: 900, height: 400 })).toBe(0.5)
    expect(stepZoom(1, 1)).toBe(1.1)
    expect(stepZoom(1.05, -1)).toBe(1)
    expect(stepZoom(5, 1)).toBe(5)
    expect(clampScale(100)).toBe(5)
    expect(outputRatio(1000, 1000, 2)).toBe(2)
    expect(outputRatio(4000, 4000, 2)).toBe(1)
    expect(viewerKind('application/pdf')).toBe('pdf')
    expect(viewerKind('image/heic')).toBe('image')
    expect(viewerKind('text/csv')).toBe('text')
    expect(viewerKind('application/zip')).toBe('other')
  })

  it('finds and marks matches per text div', () => {
    expect(findAll('Rewe REWE rewe', 'rewe')).toEqual([0, 5, 10])
    expect(countMatches(['REWE', 'x rewe y', 'none'], 'Rewe')).toBe(2)
    const a = document.createElement('span')
    a.textContent = 'Bio REWE Milch'
    const b = document.createElement('span')
    b.textContent = 'rewe'
    const sel = highlightDivs([a, b], 'rewe', 1)
    expect(a.innerHTML).toBe('Bio <mark class="pv-hit">REWE</mark> Milch')
    expect(sel).toBe(b.querySelector('mark'))
    highlightDivs([a, b], '', null)
    expect(a.innerHTML).toBe('Bio REWE Milch')
  })
})

describe('thumbnails', () => {
  it('keeps previews in memory only and removes the old IndexedDB store', async () => {
    const { thumbnail, resetThumbnailCache, LEGACY_DB_NAME } = await import('./thumbnails.ts')
    resetThumbnailCache()
    pdf.current = createFakePdfJs({ pages: [['REWE']] })
    const idb = { open: vi.fn(), deleteDatabase: vi.fn() }
    vi.stubGlobal('indexedDB', idb)
    const toBlob = vi
      .spyOn(HTMLCanvasElement.prototype, 'toBlob')
      .mockImplementation((cb) => cb(new Blob(['x'], { type: 'image/jpeg' })))
    const created = vi.fn(() => 'blob:thumb')
    const origCreate = URL.createObjectURL
    URL.createObjectURL = created
    try {
      const src = { id: 'd1', sha256: 'abc', mimeType: 'application/pdf', sizeBytes: 10, url: '/c' }
      expect(await thumbnail(src)).toBe('blob:thumb')
      expect(await thumbnail(src)).toBe('blob:thumb')
      expect(created).toHaveBeenCalledTimes(1)
      expect(pdf.current.rendered).toHaveLength(1)
      expect(idb.open).not.toHaveBeenCalled()
      expect(idb.deleteDatabase).toHaveBeenCalledWith(LEGACY_DB_NAME)
    } finally {
      URL.createObjectURL = origCreate
      toBlob.mockRestore()
      vi.unstubAllGlobals()
      resetThumbnailCache()
    }
  })
})
