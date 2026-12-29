import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { cancelIn, confirmIn } from '../../test/confirm.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import type { DocumentSummary } from '../../test/restTypes.ts'
import { createFakePdfJs, type FakePdf } from '../../ui/viewer/fakePdfJs.ts'
import { resetThumbnailCache } from '../../ui/viewer/thumbnails.ts'
import { planOf } from './pages.ts'

const pdf = vi.hoisted(() => ({ current: null as FakePdf | null }))
vi.mock('../../ui/viewer/pdfjs.ts', () => ({
  loadPdfJs: async () => pdf.current?.module,
  openPdf: (m: { getDocument: (p: { url: string }) => unknown }, url: string) =>
    m.getDocument({ url }),
}))

setupMswServer()

const doc = (over: Partial<DocumentSummary> = {}): DocumentSummary => ({
  id: 'd1',
  owner_id: 'u1',
  is_mine: true,
  title: 'scan_0001',
  label: 'scan_0001',
  filename: 'scan_0001.pdf',
  mime_type: 'application/pdf',
  size_bytes: 1000,
  sha256: 'ab'.repeat(32),
  source: 'drive',
  status: 'extracted',
  visibility: 'household',
  effective_date: '2026-01-01',
  date_source: 'imported',
  copies: 1,
  created_at: '2026-01-02T09:30:00Z',
  updated_at: '2026-01-02T09:30:00Z',
  page_count: 6,
  ...over,
})

type Seen = { method: string; url: string; body?: unknown }

function backend(seen: Seen[], d: DocumentSummary, lineage = { from: [], made: [] }) {
  const record =
    (method: string) =>
    async ({ request }: { request: Request }) => {
      const text = await request.text()
      seen.push({
        method,
        url: new URL(request.url).pathname,
        body: text ? JSON.parse(text) : undefined,
      })
    }
  server.use(
    http.get('*/api/documents/:id/related', () => HttpResponse.json({ items: [] })),
    http.get('*/api/documents/:id/versions', () =>
      HttpResponse.json({ chain: [], candidates: [] }),
    ),
    http.get('*/api/documents/:id/lineage', () => HttpResponse.json(lineage)),
    http.get('*/api/documents/:id', () => HttpResponse.json(d)),
    http.get('*/api/cases/for-subject', () => HttpResponse.json({ items: [] })),
    http.get('*/api/cases', () => HttpResponse.json({ items: [] })),
    http.post('*/api/documents/pdf-passwords', async (r) => {
      await record('POST')(r)
      return HttpResponse.json(
        {
          password: { id: 'p1', label: 'x', used_count: 0, created_at: '2026-01-01T00:00:00Z' },
          retried: 1,
        },
        { status: 201 },
      )
    }),
    http.post('*/api/documents/:id/pages/accept', async (r) => {
      await record('POST')(r)
      return HttpResponse.json({ source: { ...d, status: 'split' }, documents: [] })
    }),
    http.post('*/api/documents/:id/pages/dismiss', async (r) => {
      await record('POST')(r)
      return HttpResponse.json(d)
    }),
    http.post('*/api/documents/:id/pages/rotate', async (r) => {
      await record('POST')(r)
      return HttpResponse.json(d)
    }),
    http.post('*/api/documents/:id/pages/delete', async (r) => {
      await record('POST')(r)
      return HttpResponse.json(d)
    }),
    http.post('*/api/documents/:id/pages/detect', async (r) => {
      await record('POST')(r)
      return HttpResponse.json(d, { status: 202 })
    }),
    http.post('*/api/documents/:id/reactivate', async (r) => {
      await record('POST')(r)
      return HttpResponse.json({ ...d, status: 'extracted' })
    }),
  )
}

beforeEach(() => {
  resetThumbnailCache()
  pdf.current = createFakePdfJs({ pages: [['a'], [], ['b'], [], ['c'], []] })
})

describe('plan editing', () => {
  it('cuts kept pages into parts and leaves dropped pages out', () => {
    const plan = planOf(6, new Set([1, 3, 5]), new Set([2, 4, 6]), new Map([[3, ' Mahnung ']]))
    expect(plan).toEqual({
      parts: [{ pages: [1] }, { pages: [3], title: 'Mahnung' }, { pages: [5] }],
      drop: [2, 4, 6],
    })
    expect(planOf(3, new Set([2]), new Set([1]), new Map()).parts).toEqual([{ pages: [2, 3] }])
  })
})

describe('paper work on a document', () => {
  it('asks for the password of a locked PDF and queues it again', async () => {
    const seen: Seen[] = []
    backend(
      seen,
      doc({ status: 'needs_password', title: 'Entgeltabrechnung', label: 'Entgeltabrechnung' }),
    )
    const { user } = renderApp({ path: '/documents/d1?tab=pages' })
    const card = await screen.findByTestId('document-locked')
    expect(card).toHaveTextContent('PDF защищён паролем')
    await user.type(within(card).getByTestId('document-locked-password'), 'Muster-PDF-42')
    await user.click(within(card).getByTestId('document-locked-save'))
    expect(await within(card).findByTestId('document-locked-done')).toHaveTextContent(
      'отправлено на повторное распознавание: 1',
    )
    expect(seen[0]).toMatchObject({
      url: '/api/documents/pdf-passwords',
      body: { label: 'Entgeltabrechnung', password: 'Muster-PDF-42' },
    })
    // No page tools on a locked PDF.
    expect(screen.queryByTestId('document-pages')).not.toBeInTheDocument()
  })

  it('shows the GiroCode with copy buttons', async () => {
    backend(
      [],
      doc({
        epc: {
          version: '002',
          name: 'Elektro Schmidt GmbH',
          iban: 'DE89370400440532013000',
          amount: '412.37',
          text: 'RE-2026-0815',
          found_in: 'image',
        },
      }),
    )
    const { user } = renderApp({ path: '/documents/d1' })
    // user-event installs its clipboard stub with the user.
    const writeText = vi.spyOn(navigator.clipboard, 'writeText')
    const card = await screen.findByTestId('document-epc')
    expect(within(card).getByTestId('epc-iban')).toHaveTextContent('DE89 3704 0044 0532 0130 00')
    expect(within(card).getByTestId('epc-amount')).toHaveTextContent('412,37')
    expect(within(card).getByTestId('epc-reference')).toHaveTextContent('RE-2026-0815')
    await user.click(within(card).getByRole('button', { name: 'Копировать IBAN' }))
    expect(writeText).toHaveBeenCalledWith('DE89370400440532013000')
    expect(await within(card).findByText('Скопировано')).toBeInTheDocument()
  })

  it('opens a proposed split, lets the owner adjust it and accepts', async () => {
    const seen: Seen[] = []
    backend(
      seen,
      doc({
        pages_state: 'proposed',
        pages_proposal: {
          pages: 6,
          parts: [
            { pages: [1], title: 'Steuerbescheid' },
            { pages: [3], title: 'Mahnung' },
            { pages: [5], title: 'Nebenkosten' },
          ],
          drop: [2, 4, 6],
          blank: [2, 4, 6],
          source: 'llm',
          model: 'claude-haiku',
          created_at: '2026-11-21T08:00:00Z',
        },
      }),
    )
    const { user } = renderApp({ path: '/documents/d1?tab=pages' })
    const plan = await screen.findByTestId('pages-plan')
    expect(within(plan).getByTestId('pages-proposal')).toHaveTextContent(
      'Похоже, это 3 разных писем',
    )
    expect(within(plan).getByTestId('pages-proposal')).toHaveTextContent('пустых страниц: 3')
    await waitFor(() => expect(within(plan).getAllByRole('img')).toHaveLength(6))
    expect(within(plan).getByTestId('pages-accept')).toHaveTextContent('Разделить на 3')
    // Join letters 2 and 3: no cut before page 5.
    await user.click(within(plan).getByTestId('page-cut-5'))
    expect(within(plan).getByTestId('pages-accept')).toHaveTextContent('Разделить на 2')
    // Keep page 6 after all.
    await user.click(within(plan).getByTestId('page-drop-6'))
    await user.clear(within(plan).getByTestId('pages-title-2'))
    await user.type(within(plan).getByTestId('pages-title-2'), 'Mahnung + Anlage')
    await user.click(within(plan).getByTestId('pages-accept'))
    await waitFor(() => expect(seen).toHaveLength(1))
    expect(seen[0]).toMatchObject({
      url: '/api/documents/d1/pages/accept',
      body: {
        parts: [
          { pages: [1], title: 'Steuerbescheid' },
          { pages: [3, 5, 6], title: 'Mahnung + Anlage' },
        ],
        drop: [2, 4],
        sha256: 'ab'.repeat(32),
      },
    })
  })

  it('rotates and deletes selected pages', async () => {
    const seen: Seen[] = []
    backend(seen, doc({ has_original: true }))
    const { user } = renderApp({ path: '/documents/d1?tab=pages' })
    const card = await screen.findByTestId('document-pages')
    expect(within(card).getByTestId('pages-original')).toHaveAttribute(
      'href',
      expect.stringContaining('/documents/d1/original'),
    )
    await user.click(within(card).getByTestId('pages-edit'))
    await user.click(await within(card).findByTestId('page-2'))
    await user.click(within(card).getByTestId('pages-rotate'))
    await waitFor(() => expect(seen).toHaveLength(1))
    expect(seen[0]).toMatchObject({
      url: '/api/documents/d1/pages/rotate',
      body: { pages: [2], degrees: 90 },
    })
    await user.click(within(card).getByTestId('page-4'))
    await user.click(within(card).getByTestId('page-6'))
    await user.click(within(card).getByRole('button', { name: 'Удалить выбранные' }))
    await cancelIn(user, 'Удалить страниц: 2?')
    expect(seen).toHaveLength(1)
    await user.click(within(card).getByRole('button', { name: 'Удалить выбранные' }))
    await confirmIn(
      user,
      'Удалить страниц: 2?',
      'Удалить',
      'Документ будет распознан заново; исходный файл сохранится.',
    )
    await waitFor(() => expect(seen).toHaveLength(2))
    expect(seen[1]).toMatchObject({
      url: '/api/documents/d1/pages/delete',
      body: { pages: [4, 6] },
    })
  })

  it('brings the original file back only after the dialog', async () => {
    const seen: Seen[] = []
    backend(seen, doc({ has_original: true }))
    server.use(
      http.post('*/api/documents/:id/restore-original', ({ params }) => {
        seen.push({ method: 'POST', url: `restore ${params.id}` })
        return HttpResponse.json(doc({ has_original: true }))
      }),
    )
    const { user } = renderApp({ path: '/documents/d1?tab=pages' })
    const card = await screen.findByTestId('document-pages')
    const restore = within(card).getByRole('button', { name: 'Вернуть исходный файл' })
    await user.click(restore)
    await cancelIn(user, 'Вернуть файл, каким он пришёл?')
    expect(seen).toEqual([])
    await user.click(restore)
    await confirmIn(
      user,
      'Вернуть файл, каким он пришёл?',
      'Вернуть исходный файл',
      'Повороты и удаления страниц будут отменены.',
    )
    await waitFor(() => expect(seen).toContainEqual({ method: 'POST', url: 'restore d1' }))
  })

  it('reopens the page grid after pages are deleted', async () => {
    const seen: Seen[] = []
    backend(seen, doc())
    let current = doc()
    server.use(
      http.get('*/api/documents/:id', () => HttpResponse.json(current)),
      http.post('*/api/documents/:id/pages/delete', async ({ request }) => {
        seen.push({
          method: 'POST',
          url: new URL(request.url).pathname,
          body: await request.json(),
        })
        current = doc({ sha256: 'cd'.repeat(32), page_count: 4 })
        // The server's file now has four pages.
        pdf.current = createFakePdfJs({ pages: [['a'], ['b'], [], ['c']] })
        return HttpResponse.json(current)
      }),
    )
    const { user } = renderApp({ path: '/documents/d1?tab=pages' })
    const card = await screen.findByTestId('document-pages')
    await user.click(within(card).getByTestId('pages-edit'))
    await user.click(await within(card).findByTestId('page-2'))
    await user.click(within(card).getByTestId('page-4'))
    await user.click(within(card).getByTestId('pages-delete'))
    await confirmIn(user, 'Удалить страниц: 2?', 'Удалить')
    await waitFor(() => expect(seen).toHaveLength(1))
    // The grid shows the new file: four pages, nothing selected, and the next action sends its hash.
    await waitFor(() =>
      expect(within(card).getByTestId('pages-grid').querySelectorAll('li')).toHaveLength(4),
    )
    expect(within(card).queryByTestId('page-5')).not.toBeInTheDocument()
    expect(pdf.current?.urls.at(-1)).toContain(`v=${'cd'.repeat(32)}`)
    await user.click(within(card).getByTestId('page-3'))
    await user.click(within(card).getByTestId('pages-delete'))
    await confirmIn(user, 'Удалить страниц: 1?', 'Удалить')
    await waitFor(() => expect(seen).toHaveLength(2))
    expect(seen[1]).toMatchObject({ body: { pages: [3], sha256: 'cd'.repeat(32) } })
  })

  it('points a split scan at its documents and lets the owner reactivate it', async () => {
    const seen: Seen[] = []
    backend(seen, doc({ status: 'split' }), {
      from: [],
      // biome-ignore lint/suspicious/noExplicitAny: fixture of the generated type.
      made: [{ id: 'c1', title: 'Mahnung', role: 'split_from', status: 'extracted' }] as any,
    })
    const { user } = renderApp({ path: '/documents/d1?tab=pages' })
    expect(await screen.findByTestId('document-retired')).toHaveTextContent(
      'разделён на отдельные документы',
    )
    expect(await screen.findByTestId('lineage-made')).toHaveTextContent('Mahnung')
    expect(screen.queryByTestId('document-pages')).not.toBeInTheDocument()
    await user.click(screen.getByTestId('document-reactivate'))
    await waitFor(() => expect(seen[0]).toMatchObject({ url: '/api/documents/d1/reactivate' }))
  })
})

describe('PDF passwords in settings', () => {
  it('lists passwords without secrets, adds and deletes', async () => {
    const seen: Seen[] = []
    let items = [
      {
        id: 'p1',
        label: 'AOK',
        sender_match: 'aok.de',
        used_count: 2,
        last_used_at: '2026-11-01T00:00:00Z',
        created_at: '2026-01-01T00:00:00Z',
      },
    ]
    server.use(
      http.get('*/api/documents/pdf-passwords', () =>
        HttpResponse.json({ items, configured: true }),
      ),
      http.post('*/api/documents/pdf-passwords', async ({ request }) => {
        seen.push({ method: 'POST', url: request.url, body: await request.json() })
        return HttpResponse.json(
          {
            password: {
              id: 'p2',
              label: 'Telekom',
              used_count: 0,
              created_at: '2026-01-01T00:00:00Z',
            },
            retried: 0,
          },
          { status: 201 },
        )
      }),
      http.delete('*/api/documents/pdf-passwords/:pid', ({ params }) => {
        seen.push({ method: 'DELETE', url: String(params.pid) })
        items = []
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderApp({ path: '/settings' })
    const card = await screen.findByTestId('pdf-passwords')
    const list = await within(card).findByTestId('pdf-password-list')
    expect(list).toHaveTextContent('AOK')
    expect(list).toHaveTextContent('aok.de')
    expect(list).toHaveTextContent('подошёл 2 раз')
    await user.type(within(card).getByTestId('pdf-password-label'), 'Telekom')
    await user.type(within(card).getByTestId('pdf-password-sender'), 'telekom.de')
    await user.type(within(card).getByTestId('pdf-password-value'), 'geheim')
    await user.click(within(card).getByTestId('pdf-password-add'))
    expect(await within(card).findByTestId('pdf-password-retried')).toBeInTheDocument()
    expect(seen[0]?.body).toEqual({
      label: 'Telekom',
      sender_match: 'telekom.de',
      password: 'geheim',
    })
    expect(within(card).getByTestId('pdf-password-value')).toHaveValue('')
    await user.click(within(card).getByRole('button', { name: 'Удалить' }))
    await confirmIn(user, 'Удалить пароль «AOK»?', 'Удалить')
    await waitFor(() => expect(seen[1]).toEqual({ method: 'DELETE', url: 'p1' }))
  })

  it('says when passwords cannot be stored', async () => {
    server.use(
      http.get('*/api/documents/pdf-passwords', () =>
        HttpResponse.json({ items: [], configured: false }),
      ),
    )
    renderApp({ path: '/settings' })
    expect(await screen.findByTestId('pdf-passwords-off')).toBeInTheDocument()
    expect(screen.queryByTestId('pdf-password-form')).not.toBeInTheDocument()
  })
})
