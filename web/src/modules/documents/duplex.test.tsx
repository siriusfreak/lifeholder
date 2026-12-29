import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { components } from '../../api/gen/documents.ts'
import { defineModule } from '../../app/module.ts'
import { confirmIn } from '../../test/confirm.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import type { DocumentSummary } from '../../test/restTypes.ts'
import { createFakePdfJs, type FakePdf } from '../../ui/viewer/fakePdfJs.ts'
import { resetThumbnailCache } from '../../ui/viewer/thumbnails.ts'
import { previewOf } from './DuplexEditor.tsx'
import { duplexMessages } from './duplexI18n.ts'
import { ScanProfileSection } from './ScanProfileSection.tsx'

type DuplexPair = components['schemas']['DuplexPair']

import documentsModule from './index.ts'

const pdf = vi.hoisted(() => ({ current: null as FakePdf | null }))
vi.mock('../../ui/viewer/pdfjs.ts', () => ({
  loadPdfJs: async () => pdf.current?.module,
  openPdf: (m: { getDocument: (p: { url: string }) => unknown }, url: string) =>
    m.getDocument({ url }),
}))

setupMswServer()

// Synthetic scans: made-up scanner file names, no real content.
const doc = (over: Partial<DocumentSummary> = {}): DocumentSummary => ({
  id: 'f1',
  owner_id: 'u1',
  is_mine: true,
  title: '20310304091500_001',
  label: '20310304091500_001',
  filename: '20310304091500_001.pdf',
  mime_type: 'application/pdf',
  size_bytes: 1000,
  sha256: 'aa'.repeat(32),
  source: 'drive',
  status: 'extracted',
  visibility: 'household',
  effective_date: '2031-03-04',
  date_source: 'imported',
  copies: 1,
  created_at: '2031-03-04T09:16:00Z',
  updated_at: '2031-03-04T09:16:00Z',
  page_count: 3,
  ...over,
})

const pair = (over: Partial<DuplexPair> = {}): DuplexPair => ({
  id: 'p1',
  fronts: {
    id: 'f1',
    title: 'fronts',
    filename: '20310304091500_001.pdf',
    page_count: 3,
    sha256: 'aa'.repeat(32),
    status: 'extracted',
  },
  backs: {
    id: 'b1',
    title: 'backs',
    filename: '20310304091600_001.pdf',
    page_count: 3,
    sha256: 'bb'.repeat(32),
    status: 'extracted',
  },
  order: 'reversed',
  confidence: 'medium',
  signals: [{ code: 'backs_blank', points: 2 }],
  drop_backs: [2],
  rotate_backs: [],
  sequence: [],
  state: 'proposed',
  origin: 'auto',
  pages: 3,
  pair_score: 6,
  order_score: 2,
  created_at: '2031-03-04T09:20:00Z',
  ...over,
})

type Seen = { method: string; url: string; body?: unknown }

function backend(seen: Seen[], opts: { pairs?: DuplexPair[]; detail?: DocumentSummary } = {}) {
  const record = async (method: string, request: Request) => {
    const text = await request.text()
    seen.push({
      method,
      url: new URL(request.url).pathname,
      body: text ? JSON.parse(text) : undefined,
    })
  }
  const d = opts.detail ?? doc()
  server.use(
    http.get('*/api/documents/duplex', () => HttpResponse.json({ items: opts.pairs ?? [] })),
    http.post('*/api/documents/duplex/accept/:pid', async ({ request }) => {
      await record('POST', request)
      return HttpResponse.json(doc({ id: 'm1', page_count: 5 }), { status: 201 })
    }),
    http.post('*/api/documents/duplex/dismiss/:pid', async ({ request }) => {
      await record('POST', request)
      return HttpResponse.json(pair({ state: 'dismissed' }))
    }),
    http.post('*/api/documents/duplex/undo/:pid', async ({ request }) => {
      await record('POST', request)
      return HttpResponse.json({ items: [doc(), doc({ id: 'b1' })] })
    }),
    http.post('*/api/documents/duplex', async ({ request }) => {
      await record('POST', request)
      return HttpResponse.json(pair({ origin: 'manual' }), { status: 201 })
    }),
    http.get('*/api/documents/:id/related', () => HttpResponse.json({ items: [] })),
    http.get('*/api/documents/:id/versions', () =>
      HttpResponse.json({ chain: [], candidates: [] }),
    ),
    http.get('*/api/documents/:id/lineage', () => HttpResponse.json({ from: [], made: [] })),
    http.get('*/api/documents/:id', () => HttpResponse.json(d)),
    http.get('*/api/cases/for-subject', () => HttpResponse.json({ items: [] })),
    http.get('*/api/cases', () => HttpResponse.json({ items: [] })),
  )
}

beforeEach(() => {
  resetThumbnailCache()
  pdf.current = createFakePdfJs({ pages: [['a'], ['b'], ['c']] })
})

describe('duplex preview order', () => {
  it('puts each back after its front, the last back first when reversed', () => {
    const p = previewOf(3, 'reversed', new Set([2]), new Set([1]))
    expect(p.map((x) => `${x.src}${x.page}${x.dropped ? '-' : ''}${x.rotate ? '@' : ''}`)).toEqual([
      'f1',
      'b3',
      'f2',
      'b2-',
      'f3',
      'b1@',
    ])
    expect(previewOf(2, 'same', new Set(), new Set()).map((x) => `${x.src}${x.page}`)).toEqual([
      'f1',
      'b1',
      'f2',
      'b2',
    ])
  })

  it('has the same keys and placeholders in ru and en', () => {
    const ru = Object.keys(duplexMessages.ru).sort()
    expect(Object.keys(duplexMessages.en).sort()).toEqual(ru)
    const vars = (s: string) => [...s.matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort()
    for (const k of ru) {
      const key = k as keyof typeof duplexMessages.ru
      expect(vars(duplexMessages.en[key]), k).toEqual(vars(duplexMessages.ru[key]))
    }
  })
})

describe('duplex card', () => {
  it('shows an open pair on the fronts’ page; flip, keep a back, turn one and merge', async () => {
    const seen: Seen[] = []
    backend(seen, {
      pairs: [pair()],
      detail: doc({ duplex: { pair_id: 'p1', role: 'fronts', state: 'proposed' } }),
    })
    const { user } = renderApp({ path: '/papers/documents/f1?tab=pages' })
    const card = await screen.findByTestId('duplex-card')
    expect(card).toHaveTextContent('Похоже на двусторонний скан: лицевые и оборотные стороны')
    expect(within(card).getByTestId('duplex-order')).toHaveTextContent(
      'Порядок оборотных: обратный',
    )
    expect(within(card).getByTestId('duplex-drops')).toHaveTextContent(
      'Пустые оборотные стороны будут удалены: 1',
    )
    // Reversed: sheet 1's back is backs page 3.
    const strip = within(card).getByTestId('duplex-strip')
    const cells = within(strip).getAllByRole('listitem')
    expect(cells[1]).toHaveAttribute('data-testid', 'duplex-page-b3')
    await user.click(within(card).getByTestId('duplex-flip'))
    expect(within(card).getByTestId('duplex-order')).toHaveTextContent('прямой')
    expect(within(card).getByTestId('duplex-confidence')).toHaveTextContent('Проверьте порядок')
    expect(within(strip).getAllByRole('listitem')[1]).toHaveAttribute(
      'data-testid',
      'duplex-page-b1',
    )
    // Keep the blank back after all, turn back 3.
    await user.click(within(card).getByTestId('duplex-drop-2'))
    expect(within(card).getByTestId('duplex-drops')).toHaveTextContent(
      'Пустых оборотных сторон нет',
    )
    await user.click(within(card).getByTestId('duplex-rotate-3'))
    await user.click(within(card).getByTestId('duplex-accept'))
    await waitFor(() => expect(seen).toHaveLength(1))
    expect(seen[0]).toEqual({
      method: 'POST',
      url: '/api/documents/duplex/accept/p1',
      body: {
        order: 'same',
        drop_backs: [],
        rotate_backs: [3],
        fronts_sha256: 'aa'.repeat(32),
        backs_sha256: 'bb'.repeat(32),
      },
    })
  })

  it('dismisses a pair', async () => {
    const seen: Seen[] = []
    backend(seen, {
      pairs: [pair()],
      detail: doc({ duplex: { pair_id: 'p1', role: 'fronts', state: 'proposed' } }),
    })
    const { user } = renderApp({ path: '/papers/documents/f1?tab=pages' })
    const card = await screen.findByTestId('duplex-card')
    await user.click(within(card).getByTestId('duplex-dismiss'))
    await waitFor(() => expect(seen[0]?.url).toBe('/api/documents/duplex/dismiss/p1'))
  })

  it('replaces the backs’ blank-pages card while the pair is open', async () => {
    backend([], {
      pairs: [pair()],
      detail: doc({ id: 'b1', duplex: { pair_id: 'p1', role: 'backs', state: 'proposed' } }),
    })
    renderApp({ path: '/documents/b1?tab=pages' })
    expect(await screen.findByTestId('duplex-card')).toBeInTheDocument()
    expect(screen.queryByTestId('document-pages')).not.toBeInTheDocument()
  })

  it('splits a merged document back', async () => {
    const seen: Seen[] = []
    backend(seen, {
      detail: doc({ id: 'm1', duplex: { pair_id: 'p1', role: 'merged', state: 'merged' } }),
    })
    const { user } = renderApp({ path: '/documents/m1?tab=pages' })
    const card = await screen.findByTestId('duplex-lineage')
    expect(card).toHaveTextContent('Собран из двух сканов')
    await user.click(within(card).getByRole('button', { name: 'Разъединить' }))
    await confirmIn(user, 'Разъединить?', 'Разъединить')
    await waitFor(() => expect(seen[0]?.url).toBe('/api/documents/duplex/undo/p1'))
  })

  it('pairs by hand: the nearest scan with the same page count, fronts and backs swapped', async () => {
    const seen: Seen[] = []
    backend(seen)
    server.use(
      http.get('*/api/documents', () =>
        HttpResponse.json({
          items: [
            doc({ id: 'x9', filename: 'far.pdf', created_at: '2031-01-01T00:00:00Z' }),
            doc({
              id: 'b1',
              filename: '20310304091600_001.pdf',
              created_at: '2031-03-04T09:17:00Z',
            }),
            doc({ id: 'x8', filename: 'other-count.pdf', page_count: 5 }),
          ],
          next_cursor: null,
          total: 3,
        }),
      ),
    )
    const { user } = renderApp({ path: '/documents/f1?tab=pages' })
    await user.click(await screen.findByTestId('duplex-manual-open'))
    const box = screen.getByTestId('duplex-manual')
    const select = within(box).getByTestId('duplex-manual-select')
    await waitFor(() => expect(within(select).getAllByRole('option')).toHaveLength(3))
    const options = within(select)
      .getAllByRole('option')
      .map((o) => o.textContent)
    expect(options.slice(1)).toEqual(['20310304091600_001.pdf', 'far.pdf'])
    await user.selectOptions(select, 'b1')
    await user.click(within(box).getByTestId('duplex-manual-swap'))
    await user.click(within(box).getByTestId('duplex-manual-go'))
    await waitFor(() => expect(seen).toHaveLength(1))
    expect(seen[0]).toEqual({
      method: 'POST',
      url: '/api/documents/duplex',
      body: { fronts_id: 'b1', backs_id: 'f1' },
    })
  })
})

const profileModule = defineModule({
  id: 'profiletest',
  messages: duplexMessages,
  navLabelKey: 'profile.title',
  icon: 'doc',
  order: 99,
  hub: 'system',
  scope: 'household',
  path: '/profiletest',
  routes: [{ path: 'profiletest', element: <ScanProfileSection /> }],
  eventKinds: {},
})

describe('scan profile settings', () => {
  it('shows the profile, keeps auto-merge off (not built yet) and saves', async () => {
    let saved: unknown
    server.use(
      http.put('*/api/documents/scan-profile', async ({ request }) => {
        saved = await request.json()
        return HttpResponse.json({
          ...(saved as object),
          accepted: 0,
          flipped: 0,
          auto_merge_ready: false,
          stored: true,
        })
      }),
    )
    const { user } = renderApp({ path: '/profiletest', modules: [documentsModule, profileModule] })
    const form = await screen.findByTestId('scan-profile')
    expect(within(form).getByTestId('scan-profile-auto')).toBeDisabled()
    expect(within(form).getByTestId('scan-profile-auto-hint')).toHaveTextContent('Пока недоступно')
    // The time format reads in words, with an example as its description, not «(Go)».
    const layout = within(form).getByLabelText('Формат времени в имени файла')
    expect(layout).toHaveAccessibleDescription(/20060102150405 — для «scan_20261123143005\.pdf»/)
    expect(form).not.toHaveTextContent('(Go)')
    expect(within(form).getByTestId('scan-profile-auto')).toHaveAccessibleDescription(
      'Пока недоступно: каждую пару вы объединяете сами.',
    )
    const win = within(form).getByTestId('scan-profile-window')
    await user.clear(win)
    await user.type(win, '300')
    await user.selectOptions(within(form).getByTestId('scan-profile-prior'), 'same')
    await user.click(within(form).getByTestId('scan-profile-save'))
    await waitFor(() => expect(saved).toBeDefined())
    // Auto-merge is never stored on: false is the message's default and stays out of the request.
    expect((saved as { auto_merge?: boolean }).auto_merge ?? false).toBe(false)
    expect(saved).toMatchObject({
      window_s: 300,
      order_prior: 'same',
      sources: ['drive'],
    })
  })
})
