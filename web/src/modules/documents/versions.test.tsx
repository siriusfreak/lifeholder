import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { components } from '../../api/gen/documents.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import type { DocumentSummary } from '../../test/restTypes.ts'
import { createFakePdfJs, type FakePdf } from '../../ui/viewer/fakePdfJs.ts'
import { resetThumbnailCache } from '../../ui/viewer/thumbnails.ts'

type Versions = components['schemas']['Versions']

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
  title: 'Mietvertrag',
  label: 'Mietvertrag',
  filename: 'mv.pdf',
  mime_type: 'application/pdf',
  size_bytes: 1000,
  sha256: 'ab',
  source: 'drive',
  status: 'extracted',
  visibility: 'household',
  doc_type: 'contract',
  issuer: 'Hausverwaltung Nord',
  document_date: '2026-01-01',
  effective_date: '2026-01-01',
  date_source: 'document',
  copies: 1,
  created_at: '2026-01-02T09:30:00Z',
  updated_at: '2026-01-02T09:30:00Z',
  supersedes_id: 'd0',
  ...over,
})

const versions: Versions = {
  chain: [
    {
      id: 'd1',
      title: 'Nachtrag Mietvertrag',
      issuer: 'HV',
      doc_type: 'contract',
      document_date: '2026-01-01',
      created_at: '2026-01-02T00:00:00Z',
      source: 'auto',
      current: true,
    },
    {
      id: 'd0',
      title: 'Mietvertrag',
      issuer: 'HV',
      doc_type: 'contract',
      document_date: '2023-05-01',
      created_at: '2023-05-02T00:00:00Z',
      source: '',
      current: false,
    },
  ],
  candidates: [
    {
      id: 'd9',
      title: 'Mietvertrag alt',
      issuer: 'HV',
      doc_type: 'contract',
      document_date: '2020-01-01',
      created_at: '2020-01-02T00:00:00Z',
      source: '',
      current: true,
    },
  ],
  keep_original: 'signed_contract',
}

type Seen = { method: string; url: string; body?: unknown }

function backend(seen: Seen[], d: DocumentSummary = doc()) {
  server.use(
    http.get('*/api/documents/:id/related', () => HttpResponse.json({ items: [] })),
    http.get('*/api/documents/:id/versions', () => HttpResponse.json(versions)),
    http.get('*/api/documents/:id', () => HttpResponse.json(d)),
    http.patch('*/api/documents/:id', async ({ request }) => {
      const body = await request.json()
      seen.push({ method: 'PATCH', url: request.url, body })
      return HttpResponse.json({ ...d, original_location: 'Ordner 3' })
    }),
    http.put('*/api/documents/:id/supersedes', async ({ request }) => {
      const body = await request.json()
      seen.push({ method: 'PUT', url: request.url, body })
      return HttpResponse.json(d)
    }),
    http.get('*/api/cases/for-subject', () =>
      HttpResponse.json({
        items: [
          {
            id: 'c1',
            is_mine: true,
            visibility: 'household',
            title: 'Umzug 2026',
            kind: 'move',
            status: 'open',
            reference: '',
            notes: '',
            opened_on: '2026-01-01',
            items: 2,
            last_activity: '2026-01-02T00:00:00Z',
            created_at: '2026-01-01T00:00:00Z',
            updated_at: '2026-01-01T00:00:00Z',
          },
        ],
      }),
    ),
    http.get('*/api/cases', () => HttpResponse.json({ items: [] })),
  )
}

beforeEach(() => {
  resetThumbnailCache()
  pdf.current = createFakePdfJs({ pages: [['Mietvertrag']] })
})

describe('document versions and the paper original', () => {
  it('shows the chain, links a predecessor, unlinks and saves the place of the original', async () => {
    const seen: Seen[] = []
    backend(seen)
    const { user } = renderApp({ path: '/documents/d1' })
    const panel = await screen.findByTestId('document-versions')
    const chain = await within(panel).findByTestId('document-version-chain')
    expect(chain).toHaveTextContent('Nachtrag Mietvertrag')
    expect(chain).toHaveTextContent('актуальная')
    expect(chain).toHaveTextContent('найдено автоматически')
    expect(within(panel).getByTestId('document-keep-original')).toHaveTextContent('§416 ZPO')

    await user.selectOptions(within(panel).getByTestId('document-version-select'), 'd9')
    await user.click(within(panel).getByTestId('document-version-link'))
    await user.click(within(panel).getByTestId('document-version-unlink'))
    // The place of the original is one of the document's fields («Изменить»).
    await user.click(screen.getByRole('button', { name: 'Изменить' }))
    const form = await screen.findByRole('dialog')
    await user.type(within(form).getByRole('textbox', { name: /Где лежит оригинал/ }), 'Ordner 3')
    await user.click(within(form).getByRole('button', { name: /^Сохранить/ }))
    await waitFor(() => expect(seen).toHaveLength(3))
    expect(seen[0]).toMatchObject({ method: 'PUT', body: { older_id: 'd9' } })
    expect(seen[1]).toMatchObject({ method: 'PUT', body: { older_id: null } })
    expect(seen[2]).toMatchObject({ method: 'PATCH', body: { original_location: 'Ordner 3' } })

    // The cases holding it.
    expect(await screen.findByTestId('case-link')).toHaveTextContent('Umzug 2026')
  })

  it('points at the newer version and hides the owner controls from the spouse', async () => {
    backend([], doc({ is_mine: false, superseded_by: 'd2', original_location: 'Ordner 1' }))
    renderApp({ path: '/documents/d1' })
    expect(await screen.findByTestId('document-newer')).toHaveTextContent('Есть более новая версия')
    const panel = screen.getByTestId('document-versions')
    expect(panel).toHaveTextContent('Ordner 1')
    expect(within(panel).queryByTestId('document-version-select')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Изменить' })).not.toBeInTheDocument()
  })
})
