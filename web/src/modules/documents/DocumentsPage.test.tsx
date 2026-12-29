import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { enumName } from '../../api/restShape.ts'
import type { Uploader } from '../../api/upload.ts'
import { HistoryService, TableSchema } from '../../gen/lifeholder/history/v1/history_pb.ts'
import { cancelIn, confirmIn } from '../../test/confirm.ts'
import { fakeEventSourceFactory } from '../../test/fakeEventSource.ts'
import { testSpouseId } from '../../test/identity.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import type {
  DocumentFacets,
  DocumentList,
  DocumentSummary,
  RelatedRecord,
} from '../../test/restTypes.ts'
import { createTestTransport } from '../../test/transport.ts'
import { createFakePdfJs, type FakePdf } from '../../ui/viewer/fakePdfJs.ts'
import { resetThumbnailCache } from '../../ui/viewer/thumbnails.ts'

const pdf = vi.hoisted(() => ({ current: null as FakePdf | null }))
vi.mock('../../ui/viewer/pdfjs.ts', () => ({
  loadPdfJs: async () => pdf.current?.module,
  openPdf: (m: { getDocument: (p: { url: string }) => unknown }, url: string) =>
    m.getDocument({ url }),
}))

setupMswServer()

const doc = (over: Partial<DocumentSummary>): DocumentSummary => ({
  id: 'd1',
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

const rewe = doc({
  id: 'd2',
  title: 'Imbiss_Musterallee_2025-03-14_09:41:05.120_5f0c1e2d3b4a596877665544',
  label: 'REWE Markt GmbH',
  filename: 'REWE-eBon.pdf',
  source: 'gmail',
  visibility: 'private',
  doc_type: 'receipt',
  issuer: 'REWE Markt GmbH',
  document_date: '2026-11-18',
  effective_date: '2026-11-18',
  total: '54.12',
  copies: 2,
  snippet: [
    { text: 'Bio Vollmilch', hit: false },
    { text: 'REWE', hit: true },
    { text: 'Markt', hit: false },
  ],
})

const scan = doc({
  id: 'd3',
  title: 'scan_20261120_0001',
  label: 'scan',
  filename: 'scan_20261120_0001.pdf',
  doc_type: null,
  issuer: null,
  document_date: null,
  effective_date: '2026-11-20',
  date_source: 'imported',
  total: null,
  status: 'failed',
  created_at: '2026-11-20T08:00:00Z',
})

const facets: DocumentFacets = {
  merchants: [
    { value: 'REWE Markt GmbH', count: 12 },
    { value: 'Vodafone GmbH', count: 3 },
  ],
  types: [
    { value: 'receipt', count: 12 },
    { value: 'invoice', count: 4 },
  ],
  tax_categories: [{ value: 'Werbungskosten', count: 2 }],
}

function serve(
  pages: DocumentList[],
  opts: { detail?: DocumentSummary; related?: RelatedRecord[] } = {},
) {
  const seen: URL[] = []
  server.use(
    http.get('*/api/documents', ({ request }) => {
      const url = new URL(request.url)
      seen.push(url)
      const page = url.searchParams.get('cursor') ? pages[1] : pages[0]
      return HttpResponse.json(page ?? { items: [], total: 0 })
    }),
    http.get('*/api/documents/facets', () => HttpResponse.json(facets)),
    http.get('*/api/documents/:id/related', () => HttpResponse.json({ items: opts.related ?? [] })),
    http.get('*/api/documents/:id', ({ params }) => {
      const all = pages.flatMap((p) => p.items)
      const d = opts.detail ?? all.find((x) => x.id === params.id)
      return d
        ? HttpResponse.json(d)
        : HttpResponse.json(
            { type: 'about:blank', title: 'Not Found', status: 404 },
            { status: 404 },
          )
    }),
  )
  return seen
}

beforeEach(() => {
  resetThumbnailCache()
  pdf.current = createFakePdfJs({ pages: [['Hausverwaltung Nord', 'Nebenkosten 312,40']] })
})

// The list's own requests (the key figures and «Требует действия» ask for one row each).
const lists = (seen: URL[]) => seen.filter((u) => u.searchParams.get('limit') !== '1')
const lastList = (seen: URL[]) => lists(seen).at(-1)?.searchParams

describe('Документы: the working table', () => {
  it('shows the agent’s document plans in the module’s words: name, type and cases', async () => {
    serve([{ items: [doc({}), scan], total: 2 }])
    const { createTestTransport } = await import('../../test/transport.ts')
    const { ActionsService, RiskClass } = await import('../../components/decisions/queries.ts')
    const transport = createTestTransport((router) =>
      router.service(ActionsService, {
        listDecisions: (req) => {
          expect(req.kinds).toEqual(['documents.duplex_merge', 'documents.meta'])
          return {
            items: [
              {
                id: 'p1',
                kind: 'documents.meta',
                riskClass: RiskClass.C2,
                params: {
                  changes: [
                    {
                      document_id: 'd3',
                      title: 'Malerrechnung Wohnzimmer',
                      type: 'invoice',
                      link_cases: ['c1'],
                    },
                    { document_id: 'd9', unlink_cases: ['c2'] },
                  ],
                },
                diff: [
                  {
                    entity: 'document',
                    id: 'd3',
                    label: 'scan',
                    field: 'title',
                    before: 'scan_20261120_0001',
                    after: 'Malerrechnung Wohnzimmer',
                    freeText: true,
                  },
                  {
                    entity: 'document',
                    id: 'd3',
                    label: 'scan',
                    field: 'type',
                    before: '',
                    after: 'invoice',
                  },
                  {
                    entity: 'case',
                    id: 'c1',
                    label: 'Renovierung',
                    field: 'document',
                    before: 'out',
                    after: 'in',
                    shared: true,
                  },
                ],
                diffRecords: 2,
              },
            ],
          }
        },
      }),
    )
    renderApp({ path: '/papers/documents', transport })
    const plans = await screen.findByTestId('documents-proposals')
    expect(within(plans).getByText(/Документы: название, тип, дела/)).toBeInTheDocument()
    const lead = await within(plans).findByTestId('document-meta-lead')
    expect(lead).toHaveTextContent(
      'scan: название «Malerrechnung Wohnzimmer» · тип: Счёт · в дело: Renovierung',
    )
    expect(lead).toHaveTextContent('Документ: из дела: дело')
    expect(within(plans).getByText('в деле')).toBeInTheDocument()
    expect(within(plans).getByText('Документ в деле')).toBeInTheDocument()
  })

  it('lists the documents by month with their type, chips, date and amount', async () => {
    serve([{ items: [rewe, doc({}), scan], total: 3 }])
    renderApp({ path: '/papers/documents' })
    const list = await screen.findByTestId('documents-list')
    const rows = await within(list).findAllByTestId('document-row')
    expect(rows).toHaveLength(3)
    const row = (text: string) => rows.find((r) => r.textContent?.includes(text)) as HTMLElement
    const [first, second, third] = [row('REWE'), row('Hausverwaltung'), row('scan_2026')]
    // The server's label, not the file name with hashes; the file goes under it.
    expect(first).toHaveTextContent('REWE Markt GmbH')
    expect(first).not.toHaveTextContent('Imbiss_Musterallee')
    expect(first).toHaveTextContent('Чек')
    expect(first).toHaveTextContent('18.11.2026')
    expect(first).toHaveTextContent(/54,12\s€/)
    expect(first).toHaveTextContent('2 копии')
    expect(first).toHaveTextContent('Приватно')
    expect(within(first).getByTestId('document-snippet').querySelector('mark')).toHaveTextContent(
      'REWE',
    )
    expect(second).not.toHaveTextContent('Приватно')
    // No document date: the upload date, marked as such, with the explanation as its tooltip.
    const imported = within(third).getByTestId('document-date-imported')
    expect(imported).toHaveAttribute('title', expect.stringContaining('20.11.2026'))
    expect(third).toHaveTextContent('Не распознан')
    expect(third).toHaveTextContent('ошибка распознавания')
    // Grouped by month, newest first.
    expect(within(list).getByRole('rowheader', { name: /Ноябрь 2026/ })).toBeInTheDocument()
    expect(within(list).getByRole('rowheader', { name: /Октябрь 2026/ })).toBeInTheDocument()
    expect(screen.getByTestId('documents-count')).toHaveTextContent('3 документа')
    // The hub's head and its tabs.
    expect(screen.getByTestId('page-title')).toHaveTextContent('Бумаги и дела')
  })

  it('narrows the list with one filter bar, the source too, all in the URL', async () => {
    const seen = serve([{ items: [rewe], total: 1 }])
    const { user, router } = renderApp({ path: '/papers/documents?period=2026-11' })
    await screen.findAllByTestId('document-row')
    expect(lastList(seen)?.get('from')).toBe('2026-11-01')
    expect(lastList(seen)?.get('to')).toBe('2026-11-30')

    await user.keyboard('/')
    const box = screen.getByTestId('documents-search')
    expect(box).toHaveFocus()
    await user.type(box, 'чек rewe')
    await waitFor(() => expect(lastList(seen)?.get('q')).toBe('чек rewe'))
    expect(lastList(seen)?.get('sort')).toBe('relevance')

    await user.click(screen.getByTestId('filter-type'))
    await user.click(await screen.findByTestId('type-option-receipt'))
    await waitFor(() => expect(lastList(seen)?.get('type')).toBe('receipt'))

    await user.click(screen.getByTestId('filter-merchant'))
    await user.click(await screen.findByTestId('merchant-option-REWE Markt GmbH'))
    await waitFor(() => expect(lastList(seen)?.get('merchant')).toBe('REWE Markt GmbH'))

    await user.click(screen.getByTestId('filter-source'))
    await user.click(await screen.findByTestId('source-option-gmail'))
    await waitFor(() => expect(lastList(seen)?.get('source')).toBe('gmail'))

    await user.click(screen.getByTestId('filter-amount'))
    await user.type(await screen.findByTestId('amount-min'), '10,5')
    await user.type(screen.getByTestId('amount-max'), '60')
    await user.click(screen.getByTestId('amount-apply'))
    await waitFor(() => expect(lastList(seen)?.get('amount_min')).toBe('10.5'))
    expect(lastList(seen)?.get('amount_max')).toBe('60')

    await user.click(screen.getByTestId('filter-tax'))
    await user.click(await screen.findByTestId('tax-option-Werbungskosten'))
    await waitFor(() => expect(lastList(seen)?.get('tax')).toBe('Werbungskosten'))

    await user.click(screen.getByTestId('filter-visibility'))
    await user.click(await screen.findByTestId('vis-option-private'))
    await waitFor(() => expect(lastList(seen)?.get('visibility')).toBe('private'))

    expect(Object.fromEntries(new URLSearchParams(router.state.location.search))).toMatchObject({
      period: '2026-11',
      q: 'чек rewe',
      type: 'receipt',
      merchant: 'REWE Markt GmbH',
      source: 'gmail',
      amount: '10.5..60',
      tax: 'Werbungskosten',
      vis: 'private',
    })

    await user.click(screen.getByTestId('filters-reset'))
    await waitFor(() => expect(lastList(seen)?.get('type')).toBeNull())
    expect(lastList(seen)?.get('from')).toBeNull()
    expect(lastList(seen)?.get('source')).toBeNull()
  })

  it('sorts by the column headers', async () => {
    const seen = serve([{ items: [rewe, doc({})], total: 2 }])
    const { user } = renderApp({ path: '/papers/documents' })
    const list = await screen.findByTestId('documents-list')
    await within(list).findAllByTestId('document-row')
    expect(lastList(seen)?.get('sort')).toBe('date')
    const head = list.querySelector('thead') as HTMLElement
    await user.click(within(head).getByRole('button', { name: /Сумма/ }))
    await waitFor(() => expect(lastList(seen)?.get('sort')).toBe('amount_asc'))
    await user.click(within(head).getByRole('button', { name: /Сумма/ }))
    await waitFor(() => expect(lastList(seen)?.get('sort')).toBe('amount_desc'))
    // Sorted by amount there are no month groups.
    expect(within(list).queryByRole('rowheader', { name: /Ноябрь 2026/ })).toBeNull()
    await user.click(within(head).getByRole('button', { name: /Документ/ }))
    await waitFor(() => expect(lastList(seen)?.get('sort')).toBe('added'))
  })

  it('sends the header scope; the source tabs and views of the old list move to today’s', async () => {
    const seen = serve([{ items: [], total: 0 }])
    const { router } = renderApp({ path: '/papers/documents?scope=mine&filter=scan&view=grid' })
    await waitFor(() => expect(router.state.location.search).toBe('?scope=mine&source=drive'))
    expect(await screen.findByText('Под этот фильтр ничего не подходит.')).toBeInTheDocument()
    expect(lastList(seen)?.get('scope')).toBe('mine')
    expect(lastList(seen)?.get('source')).toBe('drive')
    expect(screen.getByRole('radio', { name: 'Мои' })).toBeChecked()

    await act(() => router.navigate('/papers/documents?filter=failed'))
    await waitFor(() => expect(router.state.location.pathname).toBe('/inbox/unparsed'))
  })

  it('moves with j/k and opens a document with Enter, its search along; Esc goes back', async () => {
    serve([{ items: [rewe, doc({})], total: 2 }])
    const { user, router } = renderApp({ path: '/papers/documents?q=rewe' })
    const rows = await screen.findAllByTestId('document-row')
    await user.keyboard('j')
    await user.keyboard('j')
    expect(rows[1]).toHaveAttribute('data-cursor')
    await user.keyboard('k')
    expect(rows[0]).toHaveAttribute('data-cursor')
    await user.keyboard('{Enter}')
    await waitFor(() => expect(router.state.location.pathname).toBe('/papers/documents/d2'))
    // The list's search goes along as the viewer's find.
    expect(new URLSearchParams(router.state.location.search).get('q')).toBe('rewe')
    expect(await screen.findByTestId('document-viewer')).toBeInTheDocument()

    await user.keyboard('{Escape}')
    await waitFor(() => expect(router.state.location.pathname).toBe('/papers/documents'))
    expect(router.state.location.search).toBe('?q=rewe')
  })

  it('loads the next page with the cursor', async () => {
    serve([
      { items: [doc({})], next_cursor: 'c2', total: 2 },
      { items: [doc({ id: 'd9', label: 'Rechnung RE 2026-311' })], next_cursor: null, total: 2 },
    ])
    const { user } = renderApp({ path: '/papers/documents' })
    await screen.findAllByTestId('document-row')
    expect(screen.getByTestId('documents-count')).toHaveTextContent('1 из 2 документа')
    await user.click(screen.getByTestId('documents-more'))
    expect(await screen.findByText('Rechnung RE 2026-311')).toBeInTheDocument()
    expect(screen.queryByTestId('documents-more')).not.toBeInTheDocument()
  })

  it('refetches when a document event arrives over SSE', async () => {
    let status: DocumentSummary['status'] = 'extracting'
    let calls = 0
    server.use(
      http.get('*/api/documents', ({ request }) => {
        if (new URL(request.url).searchParams.get('limit') !== '1') calls++
        return HttpResponse.json({ items: [doc({ status })], total: 1 })
      }),
      http.get('*/api/documents/facets', () => HttpResponse.json(facets)),
    )
    const { factory, instances } = fakeEventSourceFactory()
    renderApp({ path: '/papers/documents', createEventSource: factory })
    const row = await screen.findByTestId('document-row')
    expect(row).toHaveTextContent('распознаётся')
    status = 'extracted'
    act(() => {
      instances[0]?.open()
      instances[0]?.emit('notice', {
        kind: 'document.extracted',
        subject_kind: 'document',
        subject_id: 'd1',
      })
    })
    await waitFor(() =>
      expect(screen.getByTestId('document-row')).not.toHaveTextContent('распознаётся'),
    )
    expect(calls).toBeGreaterThan(1)
  })

  it('shows a load error with a retry', async () => {
    server.use(
      http.get('*/api/documents', () =>
        HttpResponse.json(
          { type: 'about:blank', title: 'Internal', status: 500, detail: 'db down' },
          { status: 500 },
        ),
      ),
      http.get('*/api/documents/facets', () => HttpResponse.json(facets)),
    )
    renderApp({ path: '/papers/documents' })
    const alert = await screen.findByRole('alert')
    expect(within(alert).getByRole('button', { name: 'Повторить' })).toBeInTheDocument()
  })

  it('shows what needs doing and the key figures', async () => {
    server.use(
      http.get('*/api/documents', ({ request }) => {
        const p = new URL(request.url).searchParams
        if (p.get('status') === 'failed') return HttpResponse.json({ items: [scan], total: 2 })
        if (p.get('status') === 'needs_password') return HttpResponse.json({ items: [], total: 0 })
        if (p.get('visibility') === 'private')
          return HttpResponse.json({ items: [rewe], total: 41 })
        if (p.get('tax') === 'relevant') return HttpResponse.json({ items: [], total: 17 })
        return HttpResponse.json({ items: [rewe], total: 1284 })
      }),
      http.get('*/api/documents/facets', () => HttpResponse.json(facets)),
    )
    const { user, router } = renderApp({ path: '/papers/documents' })
    await waitFor(() => expect(screen.getByTestId('kpi-total')).toHaveTextContent(/1\s284/))
    expect(screen.getByTestId('kpi-private')).toHaveTextContent('41')
    expect(screen.getByTestId('kpi-tax')).toHaveTextContent('17')
    expect(screen.getByTestId('kpi-failed')).toHaveTextContent('2')
    const strip = await screen.findByTestId('documents-actions')
    expect(strip).toHaveTextContent('Файлы не прочитались: 2')
    await user.click(within(strip).getByRole('button', { name: 'Во Входящие' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/inbox/unparsed'))
  })
})

describe('Документы: the selection', () => {
  it('shares the own private documents of the selection and leaves the spouse’s alone', async () => {
    const patched: { id: string; body: unknown }[] = []
    const spouse = doc({ id: 'd7', label: 'Gehaltsabrechnung Boris', is_mine: false })
    serve([{ items: [rewe, spouse], total: 2 }])
    server.use(
      http.patch('*/api/documents/:id', async ({ request, params }) => {
        patched.push({ id: String(params.id), body: await request.json() })
        return HttpResponse.json(rewe)
      }),
    )
    const { user } = renderApp({ path: '/papers/documents' })
    const rows = await screen.findAllByTestId('document-row')
    await user.click(within(rows[0] as HTMLElement).getByRole('checkbox'))
    await user.click(within(rows[1] as HTMLElement).getByRole('checkbox'))
    const bar = screen.getByRole('toolbar', { name: 'Действия с выбранным' })
    expect(bar).toHaveTextContent('чужих: 1')
    await user.click(within(bar).getByRole('button', { name: 'Сделать общими (1)' }))
    await waitFor(() => expect(patched).toEqual([{ id: 'd2', body: { visibility: 'household' } }]))
  })

  it('downloads up to ten PDFs and scans as one PDF', async () => {
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    serve([{ items: [rewe, doc({})], total: 2 }])
    const { user } = renderApp({ path: '/papers/documents' })
    const list = await screen.findByTestId('documents-list')
    await within(list).findAllByTestId('document-row')
    await user.click(within(list).getByRole('checkbox', { name: 'Выбрать все' }))
    await user.click(screen.getByRole('button', { name: 'Скачать одним PDF' }))
    expect(click).toHaveBeenCalledTimes(1)
    const a = click.mock.contexts[0] as HTMLAnchorElement
    expect(a.getAttribute('href')).toBe('/api/documents/combined?ids=d2%2Cd1')
    click.mockRestore()
  })
})

describe('Документы: upload', () => {
  it('uploads files for the household from «Загрузить» and refreshes the list', async () => {
    const seen = serve([{ items: [], total: 0 }])
    let received: { name: string; visibility: string; csrf: string | null } | null = null
    server.use(
      http.post('*/api/documents', async ({ request }) => {
        const form = await request.formData()
        const file = form.get('file')
        received = {
          name: file instanceof File ? file.name : String(file),
          visibility: String(form.get('visibility')),
          csrf: request.headers.get('X-Lifeholder-CSRF'),
        }
        return HttpResponse.json(doc({ id: 'new' }), { status: 201 })
      }),
    )
    const { user } = renderApp({ path: '/papers/documents' })
    await screen.findByText('Документов пока нет. Загрузите первый файл.')
    const before = lists(seen).length
    await user.click(screen.getByRole('button', { name: 'Загрузить' }))
    await user.click(await screen.findByRole('menuitem', { name: /Общий документ/ }))
    await user.upload(
      screen.getByTestId('upload-input'),
      new File(['%PDF-1.7'], 'scan.pdf', { type: 'application/pdf' }),
    )
    await waitFor(() =>
      expect(screen.getByTestId('upload-item')).toHaveAttribute('data-state', 'done'),
    )
    expect(received).toEqual({ name: 'scan.pdf', visibility: 'household', csrf: '1' })
    await waitFor(() => expect(lists(seen).length).toBeGreaterThan(before))
  })

  it('shows upload progress from the injected uploader', async () => {
    serve([{ items: [], total: 0 }])
    let progress: ((f: number) => void) | undefined
    let finish: ((v: { status: number; body: unknown }) => void) | undefined
    const upload: Uploader = (req) => {
      progress = req.onProgress
      return new Promise((resolve) => {
        finish = resolve
      })
    }
    const { user } = renderApp({ path: '/papers/documents', upload })
    await screen.findByText('Документов пока нет. Загрузите первый файл.')
    await user.upload(screen.getByTestId('upload-input'), new File(['x'], 'a.pdf'))
    await waitFor(() => expect(progress).toBeDefined())
    act(() => progress?.(0.42))
    expect(await screen.findByText('загружается… 42%')).toBeInTheDocument()
    act(() => finish?.({ status: 201, body: doc({ id: 'n' }) }))
    await waitFor(() =>
      expect(screen.getByTestId('upload-item')).toHaveAttribute('data-state', 'done'),
    )
  })

  it('accepts files dropped anywhere on the page, as private ones', async () => {
    serve([{ items: [], total: 0 }])
    let got = ''
    server.use(
      http.post('*/api/documents', async ({ request }) => {
        const form = await request.formData()
        const f = form.get('file')
        got = `${f instanceof File ? f.name : ''}:${String(form.get('visibility'))}`
        return HttpResponse.json(doc({ id: 'n' }), { status: 201 })
      }),
    )
    renderApp({ path: '/papers/documents' })
    await screen.findByText('Документов пока нет. Загрузите первый файл.')
    fireEvent.dragOver(window, { dataTransfer: { types: ['Files'] } })
    fireEvent.drop(await screen.findByTestId('documents-drop-overlay'), {
      dataTransfer: { files: [new File(['%PDF'], 'drop.pdf')], types: ['Files'] },
    })
    await waitFor(() => expect(got).toBe('drop.pdf:private'))
  })
})

describe('DocumentPage (viewer route)', () => {
  const extracted = {
    doc_type: 'receipt',
    issuer: { name: 'REWE Markt GmbH', vat_id: 'DE812706034' },
    amounts: { total: '54.12', currency: 'EUR', vat: [{ rate: 7, amount: '3.54' }] },
    line_items: [
      { desc: 'Bio Vollmilch', qty: 2, amount: '2.58' },
      { desc: 'Brot', qty: null, amount: '3.49' },
    ],
    tax_relevance: { category: 'Werbungskosten', person: 'owner', year: 2026 },
    deadline: null,
    action_required: null,
  }

  it('shows the viewer, extracted fields, related records and copies; keeps page/zoom in the URL', async () => {
    pdf.current = createFakePdfJs({ pages: [['REWE'], ['Seite 2']] })
    const related: RelatedRecord[] = [
      {
        kind: 'email',
        id: 'e1',
        title: 'REWE · Ihr eBon',
        url: '/inbox/all?email=e1',
        visibility: 'private',
        role: 'source',
      },
      {
        kind: 'transaction',
        id: 't1',
        title: 'REWE −54,12 €',
        url: '/money?tx=t1',
        visibility: 'household',
        role: 'evidence',
      },
    ]
    serve([{ items: [], total: 0 }], {
      detail: {
        ...rewe,
        extracted,
        duplicates: [
          {
            id: 'd2b',
            title: 'REWE-eBon (1)',
            filename: 'REWE-eBon (1).pdf',
            source: 'gmail',
            size_bytes: 3000,
            created_at: '2026-11-19T10:00:00Z',
          },
        ],
      },
      related,
    })
    const { user, router } = renderApp({ path: '/documents/d2?page=2&zoom=150' })
    await waitFor(() =>
      expect(screen.getByTestId('page-title')).toHaveTextContent('REWE Markt GmbH'),
    )
    expect(screen.getByTestId('document-amount')).toHaveTextContent(/54,12\s€/)
    // The head names the kind, the date and that only the owner sees it.
    const head = screen.getByTestId('page-title').closest('header') as HTMLElement
    expect(head).toHaveTextContent('18.11.2026')
    expect(head).toHaveTextContent('Только мои')
    // The aside's three tabs, «Сведения» open.
    const tabs = screen.getByRole('tablist', { name: 'Сведения' })
    expect(
      within(tabs)
        .getAllByRole('tab')
        .map((x) => x.textContent),
    ).toEqual(['Сведения', 'Страницы', 'Обсуждение'])
    const detail = await screen.findByTestId('document-detail')
    expect(detail).toHaveTextContent('Чек')
    expect(detail).toHaveTextContent('DE812706034')
    expect(detail).toHaveTextContent(/7\s%/)
    expect(detail).toHaveTextContent('Werbungskosten · владелец · 2026')
    expect(
      within(screen.getByTestId('document-items')).getByText(/2 × Bio Vollmilch/),
    ).toBeInTheDocument()
    // A server-built link with an old path leads to today's page.
    expect(await screen.findByTestId('related-email')).toHaveAttribute(
      'href',
      '/inbox/all?email=e1',
    )
    expect(screen.getByTestId('document-related')).toHaveTextContent('Письмо-источник')
    expect(screen.getByTestId('related-transaction')).toHaveTextContent('REWE −54,12 €')
    expect(screen.getByTestId('document-copies-panel')).toHaveTextContent('Копии (2)')
    expect(screen.getByTestId('document-copy')).toHaveTextContent('REWE-eBon (1).pdf')

    // The URL's page and zoom reach the viewer; changes are written back.
    await waitFor(() =>
      expect(pdf.current?.rendered).toContainEqual({ page: 2, scale: 1.5, rotation: 0 }),
    )
    expect(screen.getByTestId('viewer-zoom')).toHaveTextContent('150%')
    await user.click(screen.getByTestId('viewer-prev'))
    expect(new URLSearchParams(router.state.location.search).get('page')).toBeNull()
    await user.click(screen.getByTestId('viewer-zoom-in'))
    expect(new URLSearchParams(router.state.location.search).get('zoom')).toBe('175')
    await user.click(screen.getByTestId('viewer-rotate'))
    expect(new URLSearchParams(router.state.location.search).get('rot')).toBe('90')
    expect(screen.getByTestId('document-download')).toHaveAttribute(
      'href',
      '/api/documents/d2/content',
    )

    // The tab is in the URL too.
    await user.click(within(tabs).getByRole('tab', { name: /Страницы/ }))
    expect(new URLSearchParams(router.state.location.search).get('tab')).toBe('pages')
    await user.click(within(tabs).getByRole('tab', { name: 'Обсуждение' }))
    expect(await screen.findByTestId('document-comments')).toHaveTextContent(
      'Документ личный — обсуждение видите только вы.',
    )
  })

  // document_extraction v2 (ADR 0008 §6): the member matched by name is named; without a match the
  // answer reads as v2 says it, and v1's spouse reads as another member.
  it('names whom a v2 extraction says the document concerns', async () => {
    const cases: [Record<string, unknown>, string][] = [
      [
        {
          category: 'Werbungskosten',
          person: 'other_member',
          person_member_id: testSpouseId,
          year: 2026,
        },
        'Werbungskosten · Олег · 2026',
      ],
      [
        { category: 'Werbungskosten', person: 'self', year: 2026 },
        'Werbungskosten · владелец · 2026',
      ],
      [
        { category: 'Werbungskosten', person: 'spouse', year: 2026 },
        'Werbungskosten · другой член семьи · 2026',
      ],
    ]
    for (const [tax, want] of cases) {
      pdf.current = createFakePdfJs({ pages: [['REWE']] })
      serve([{ items: [], total: 0 }], {
        detail: { ...rewe, extracted: { doc_type: 'receipt', tax_relevance: tax } },
      })
      const { unmount } = renderApp({ path: '/documents/d2' })
      expect(await screen.findByTestId('document-detail')).toHaveTextContent(want)
      unmount()
    }
  })

  it('shows what an e-invoice carries: number, period, amount due, IBAN, labour lines', async () => {
    pdf.current = createFakePdfJs({ pages: [['Rechnung']] })
    serve([{ items: [], total: 0 }], {
      detail: {
        ...rewe,
        doc_type: 'invoice',
        total: '131.74',
        extraction_provider: 'einvoice',
        extraction_model: 'ZUGFeRD/Factur-X EN16931',
        extracted: {
          doc_type: 'invoice',
          source: 'einvoice',
          issuer: { name: 'Sanitär Beispiel GmbH', vat_id: null },
          amounts: { total: '131.74', currency: 'EUR', vat: [] },
          line_items: [
            { desc: 'Arbeitszeit Geselle', qty: 3.5, amount: '203.00', labour: true },
            { desc: 'Eckventil', qty: 2, amount: '24.90', labour: false },
          ],
          einvoice: {
            invoice_number: 'SAN-2026-0815',
            service_period: { start: '2026-11-10', end: '2026-11-11' },
            payment: {
              payable: '11.74',
              iban: 'DE02120300000000202051',
              reference: 'SAN-2026-0815',
              direct_debit: true,
            },
            labour: { lines: 1, net: '203.00', gross: '241.57' },
          },
        },
      },
    })
    renderApp({ path: '/documents/d2' })
    const detail = await screen.findByTestId('document-detail')
    expect(detail).toHaveTextContent('ZUGFeRD/Factur-X EN16931')
    expect(detail).toHaveTextContent('SAN-2026-0815')
    expect(detail).toHaveTextContent('10.11.2026 – 11.11.2026')
    expect(detail).toHaveTextContent(/К оплате\s*11,74/)
    expect(detail).toHaveTextContent('DE02120300000000202051')
    expect(detail).toHaveTextContent('спишут по SEPA-Lastschrift')
    expect(detail).toHaveTextContent(/Работа \(§35a\), брутто\s*241,57/)
    const labour = within(screen.getByTestId('document-items')).getAllByTestId('item-labour')
    expect(labour).toHaveLength(1)
    expect(labour[0]?.closest('td')).toHaveTextContent('Arbeitszeit Geselle')
  })

  it('deletes a copy after confirmation', async () => {
    const deleted: string[] = []
    serve([{ items: [], total: 0 }], {
      detail: {
        ...rewe,
        duplicates: [
          {
            id: 'd2b',
            title: 'x',
            filename: 'REWE-eBon (1).pdf',
            source: 'gmail',
            size_bytes: 1,
            created_at: '2026-11-19T10:00:00Z',
          },
        ],
      },
    })
    server.use(
      http.delete('*/api/documents/:id', ({ params }) => {
        deleted.push(String(params.id))
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderApp({ path: '/documents/d2' })
    await user.click(await screen.findByRole('button', { name: 'Удалить копию' }))
    await cancelIn(user, /^Удалить копию «.+»\?$/)
    expect(deleted).toEqual([])
    await user.click(screen.getByRole('button', { name: 'Удалить копию' }))
    await confirmIn(
      user,
      /^Удалить копию «.+»\?$/,
      'Удалить',
      'Файл будет удалён без возможности восстановления.',
    )
    await waitFor(() => expect(deleted).toEqual(['d2b']))
  })

  it('opens the document’s «История» from the header (§9.55)', async () => {
    pdf.current = createFakePdfJs({ pages: [['REWE']] })
    serve([{ items: [], total: 0 }], { detail: rewe })
    const asked: string[] = []
    const transport = createTestTransport((r) =>
      r.service(HistoryService, {
        getRecordHistory: (req) => {
          asked.push(`${enumName(TableSchema, req.table)}/${req.id}`)
          return { items: [] }
        },
      }),
    )
    const { user } = renderApp({ path: '/documents/d2', transport })
    await user.click(await screen.findByTestId('history-open-documents'))
    expect(await screen.findByTestId('history-empty')).toBeInTheDocument()
    expect(asked).toEqual(['documents/d2'])
    expect(screen.getByTestId('history-drawer')).toHaveTextContent('История: REWE Markt GmbH')
  })

  it('edits the name, the place of the original and the access of an own document', async () => {
    let current = doc({ visibility: 'private', source: 'gmail' })
    const patches: unknown[] = []
    serve([{ items: [], total: 0 }])
    server.use(
      http.get('*/api/documents/:id', ({ params }) =>
        params.id === 'd1' ? HttpResponse.json(current) : HttpResponse.json({ items: [] }),
      ),
      http.patch('*/api/documents/:id', async ({ request, params }) => {
        const body = (await request.json()) as Partial<DocumentSummary>
        patches.push({ id: params.id, ...body, csrf: request.headers.get('X-Lifeholder-CSRF') })
        current = { ...current, ...body }
        return HttpResponse.json(current)
      }),
    )
    const { user } = renderApp({ path: '/documents/d1' })
    await user.click(await screen.findByRole('button', { name: 'Изменить' }))
    const form = await screen.findByRole('dialog')
    // A document from the caller's mail: the spouse would see it, never the mail.
    expect(form).toHaveTextContent('увидит документ, но не письмо')
    await user.clear(within(form).getByRole('textbox', { name: 'Название' }))
    await user.type(within(form).getByRole('textbox', { name: 'Название' }), 'Nebenkosten 2025')
    await user.type(
      within(form).getByRole('textbox', { name: /Где лежит оригинал/ }),
      'Ordner Wohnung',
    )
    await user.click(within(form).getByRole('switch', { name: /Видно супругу/ }))
    await user.click(within(form).getByRole('button', { name: /^Сохранить/ }))
    await waitFor(() =>
      expect(patches).toEqual([
        {
          id: 'd1',
          title: 'Nebenkosten 2025',
          visibility: 'household',
          original_location: 'Ordner Wohnung',
          csrf: '1',
        },
      ]),
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(await screen.findByTestId('document-original')).toHaveTextContent('Ordner Wohnung')
  })

  it("does not offer changes of the spouse's document", async () => {
    serve([{ items: [doc({ is_mine: false, owner_id: 'u2' })], total: 1 }])
    renderApp({ path: '/documents/d1' })
    expect(await screen.findByTestId('document-not-mine')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Изменить' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Ещё действия' })).not.toBeInTheDocument()
  })

  it('deletes an own document after confirmation and returns to the list', async () => {
    const deleted: string[] = []
    serve([{ items: [doc({})], total: 1 }])
    server.use(
      http.delete('*/api/documents/:id', ({ params }) => {
        deleted.push(String(params.id))
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user, router } = renderApp({ path: '/papers/documents/d1' })
    await user.click(await screen.findByRole('button', { name: 'Ещё действия' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Удалить…' }))
    await confirmIn(user, /^Удалить документ «.+»\?$/, 'Удалить…')
    await waitFor(() => expect(deleted).toEqual(['d1']))
    await waitFor(() => expect(router.state.location.pathname).toBe('/papers/documents'))
  })

  it('says when a document is not visible (the spouse opening a private one)', async () => {
    serve([{ items: [], total: 0 }])
    renderApp({ path: '/documents/hidden' })
    expect(await screen.findByTestId('document-not-found')).toHaveTextContent(
      'не найден или недоступен',
    )
    expect(screen.queryByTestId('document-viewer')).not.toBeInTheDocument()
  })

  it('shows a refused change in Russian, translated by problem code', async () => {
    serve([{ items: [doc({})], total: 1 }])
    server.use(
      http.patch('*/api/documents/:id', () =>
        HttpResponse.json(
          {
            type: 'about:blank',
            title: 'Forbidden',
            status: 403,
            code: 'not_owner',
            detail: 'only the owner may change this document',
          },
          { status: 403 },
        ),
      ),
    )
    const { user } = renderApp({ path: '/documents/d1' })
    await user.click(await screen.findByRole('button', { name: 'Изменить' }))
    const form = await screen.findByRole('dialog')
    await user.click(within(form).getByRole('switch', { name: /Видно супругу/ }))
    await user.click(within(form).getByRole('button', { name: /^Сохранить/ }))
    const err = await within(form).findByText(/Не удалось сохранить/)
    expect(err).toHaveTextContent('Не удалось сохранить: изменять может только владелец')
    expect(form).not.toHaveTextContent('only the owner')
  })
})
