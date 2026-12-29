import { screen, waitFor, within } from '@testing-library/react'
import type { UserEvent } from '@testing-library/user-event'
import { HttpResponse, http } from 'msw'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import type { DocumentSummary } from '../../test/restTypes.ts'
import { createFakePdfJs, type FakePdf } from '../../ui/viewer/fakePdfJs.ts'
import { resetThumbnailCache } from '../../ui/viewer/thumbnails.ts'

// The main scenario of «Бумаги и дела → Документы», written before the list and the document page
// move to lifeholder.documents.v1 and the mockups (stage 6, papers/documents-list.html,
// papers/document-view.html): the list with the documents' names, searched, a document opened with
// its facts and links, made visible to the household and the way back to the list as it was; the
// old addresses of the list and of a document. The backend is the REST API's MSW handlers and every
// step reads the screen as a person does, so it holds for the old pages and the rewritten ones.

const pdf = vi.hoisted(() => ({ current: null as FakePdf | null }))
vi.mock('../../ui/viewer/pdfjs.ts', () => ({
  loadPdfJs: async () => pdf.current?.module,
  openPdf: (m: { getDocument: (p: { url: string }) => unknown }, url: string) =>
    m.getDocument({ url }),
}))

setupMswServer()

const ID1 = '00000000-0000-4000-8000-0000000000d1'
const ID2 = '00000000-0000-4000-8000-0000000000d2'

const doc = (over: Partial<DocumentSummary>): DocumentSummary => ({
  id: ID1,
  owner_id: 'u1',
  is_mine: true,
  title: 'Nebenkostenabrechnung 2025',
  label: 'Hausverwaltung Nord GmbH',
  filename: 'nk-2025.pdf',
  mime_type: 'application/pdf',
  size_bytes: 204_800,
  sha256: 'ab',
  source: 'drive',
  status: 'extracted',
  visibility: 'household',
  doc_type: 'invoice',
  issuer: 'Hausverwaltung Nord GmbH',
  document_date: '2026-10-30',
  effective_date: '2026-10-30',
  date_source: 'document',
  total: '312.40',
  currency: 'EUR',
  copies: 1,
  summary: 'Abrechnung der Nebenkosten.',
  extraction_model: 'claude-sonnet-5-5',
  created_at: '2026-11-02T09:30:00Z',
  updated_at: '2026-11-02T09:30:00Z',
  ...over,
})

const nk = doc({})
const rewe = doc({
  id: ID2,
  title: 'REWE eBon',
  label: 'REWE Markt GmbH',
  filename: 'REWE-eBon.pdf',
  source: 'gmail',
  visibility: 'private',
  doc_type: 'receipt',
  issuer: 'REWE Markt GmbH',
  document_date: '2026-11-18',
  effective_date: '2026-11-18',
  total: '54.12',
  summary: 'Einkauf bei REWE.',
})

interface Sent {
  method: string
  path: string
  body?: unknown
}

function backend(sent: Sent[]) {
  let current = [nk, rewe]
  server.use(
    http.get('*/api/documents', ({ request }) => {
      const url = new URL(request.url)
      sent.push({ method: 'GET', path: `/documents${url.search}` })
      const q = url.searchParams.get('q')?.toLowerCase()
      const items = q ? current.filter((d) => d.label.toLowerCase().includes(q)) : current
      return HttpResponse.json({ items, total: items.length, next_cursor: null })
    }),
    http.get('*/api/documents/:id/related', ({ params }) =>
      HttpResponse.json({
        items:
          params.id === ID2
            ? [
                {
                  kind: 'transaction',
                  id: 't1',
                  title: 'REWE −54,12 €',
                  url: '/money?open=transaction:t1',
                  visibility: 'household',
                },
              ]
            : [],
      }),
    ),
    http.get('*/api/documents/:id/versions', () =>
      HttpResponse.json({ chain: [], candidates: [] }),
    ),
    http.get('*/api/documents/:id/lineage', () => HttpResponse.json({ parents: [], children: [] })),
    http.get('*/api/documents/:id', ({ params }) => {
      const d = current.find((x) => x.id === params.id)
      return d
        ? HttpResponse.json(d)
        : HttpResponse.json(
            { type: 'about:blank', title: 'Not Found', status: 404 },
            { status: 404 },
          )
    }),
    http.patch('*/api/documents/:id', async ({ request, params }) => {
      const body = (await request.json()) as Partial<DocumentSummary>
      sent.push({ method: 'PATCH', path: `/documents/${String(params.id)}`, body })
      current = current.map((d) => (d.id === params.id ? { ...d, ...body } : d))
      return HttpResponse.json(current.find((d) => d.id === params.id))
    }),
  )
}

// Makes the open document visible to the household, as each page offers it: a button of the old
// page, the edit form's switch on the rewritten one.
async function shareWithHousehold(user: UserEvent) {
  const direct = screen.queryByRole('button', { name: /Сделать общим/ })
  if (direct) {
    await user.click(direct)
    return
  }
  await user.click(await screen.findByRole('button', { name: /^Изменить/ }))
  const form = await screen.findByRole('dialog')
  await user.click(within(form).getByRole('switch', { name: /Видно супругу/ }))
  await user.click(within(form).getByRole('button', { name: /^Сохранить/ }))
}

describe('Бумаги и дела → Документы: main scenario', () => {
  let sent: Sent[]
  beforeEach(() => {
    sent = []
    backend(sent)
    resetThumbnailCache()
    pdf.current = createFakePdfJs({ pages: [['REWE Markt', 'Summe 54,12']] })
  })

  it('searches the list, opens a document with its facts, shares it and goes back to the list', async () => {
    const { user, router } = renderApp({ path: '/papers/documents' })
    expect(await screen.findByText('Hausverwaltung Nord GmbH')).toBeInTheDocument()
    expect(screen.getByText('REWE Markt GmbH')).toBeInTheDocument()

    await user.type(screen.getByRole('searchbox', { name: /Искать|Название/ }), 'rewe{Enter}')
    await waitFor(() =>
      expect(sent.some((s) => s.method === 'GET' && /[?&]q=rewe/.test(s.path))).toBe(true),
    )
    await waitFor(() => expect(screen.queryByText('Hausverwaltung Nord GmbH')).toBeNull())

    await user.click(screen.getByText('REWE Markt GmbH'))
    await waitFor(() => expect(router.state.location.pathname).toBe(`/papers/documents/${ID2}`))
    expect(await screen.findByRole('heading', { level: 1, name: /REWE Markt GmbH/ })).toBeVisible()
    await screen.findByText('Einkauf bei REWE.')
    expect(document.body).toHaveTextContent(/54,12\s€/)
    expect(await screen.findByRole('link', { name: 'REWE −54,12 €' })).toHaveAttribute(
      'href',
      '/money?open=transaction:t1',
    )

    await shareWithHousehold(user)
    await waitFor(() =>
      expect(sent).toContainEqual({
        method: 'PATCH',
        path: `/documents/${ID2}`,
        body: { visibility: 'household' },
      }),
    )

    await user.click(screen.getByRole('link', { name: /К документам|Назад|К списку/ }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/papers/documents'))
    expect(router.state.location.search).toMatch(/q=rewe/)
  })

  it.each([
    ['/documents', '/papers/documents', ''],
    [`/documents/${ID1}`, `/papers/documents/${ID1}`, ''],
    [`/papers/documents?doc=${ID1}`, `/papers/documents/${ID1}`, ''],
    [`/papers/documents?open=document:${ID1}`, `/papers/documents/${ID1}`, ''],
    ['/papers/documents?filter=payroll&year=2025', '/plan/income', '?year=2025'],
  ])('moves the old address %s to %s', async (from, pathname, search) => {
    const { router } = renderApp({ path: from })
    await waitFor(() => expect(router.state.location.pathname).toBe(pathname))
    expect(router.state.location.search).toBe(search)
    if (pathname.startsWith('/papers/documents/')) {
      expect(
        await screen.findByRole('heading', { level: 1, name: /Hausverwaltung Nord GmbH/ }),
      ).toBeVisible()
    }
  })
})
