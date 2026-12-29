import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import { Visibility } from '../../../gen/lifeholder/common/v1/scope_pb.ts'
import { DocumentService } from '../../../gen/lifeholder/documents/v1/documents_pb.ts'
import { cancelIn, confirmIn } from '../../../test/confirm.ts'
import { server, setupMswServer, testMe } from '../../../test/msw.ts'
import { renderApp } from '../../../test/renderApp.tsx'
import type { Account, Reconciliation, SavedView, Transaction } from '../../../test/restTypes.ts'
import { createTestTransport } from '../../../test/transport.ts'
import { cleanFilter, documentsCsv } from './opsApi.ts'
import { DOC_PAGES, loadDocumentPages } from './ViewsTab.tsx'

setupMswServer()

const ME = testMe.id
const eur = (amount: string) => ({ amount, currency: 'EUR' })

function tx(id: string, over: Partial<Transaction> = {}): Transaction {
  return {
    id,
    owner_id: ME,
    is_mine: true,
    visibility: 'private',
    account_id: 'a1',
    account_name: 'Giro',
    booking_date: '2026-11-10',
    amount: eur('-54.12'),
    counterparty: `Shop ${id}`,
    display_name: `Shop ${id}`,
    purpose: '',
    merchant: '',
    needs_review: false,
    is_transfer: false,
    source: 'camt053',
    created_at: '2026-11-10T10:00:00Z',
    ...over,
  }
}

const giro: Account = {
  id: 'a1',
  owner_id: ME,
  is_mine: true,
  visibility: 'private',
  source: 'file',
  name: 'Giro',
  currency: 'EUR',
  kind: 'checking',
  transaction_count: 3,
} as Account

function recon(over: Partial<Reconciliation> = {}): Reconciliation {
  return {
    id: 'r1',
    account_id: 'a1',
    account_name: 'Giro',
    by_me: true,
    shared: false,
    as_of: '2026-11-18',
    statement: eur('1000.00'),
    computed: eur('1000.00'),
    difference: eur('0.00'),
    basis: 'checkpoint',
    bookings: 12,
    status: 'matched',
    source: 'manual',
    drift: eur('0.00'),
    drift_count: 0,
    created_at: '2026-11-20T10:00:00Z',
    ...over,
  }
}

interface Seen {
  posts: { url: string; body: unknown }[]
}

function useMoney(items: Transaction[] = [tx('t1'), tx('t2'), tx('t3')]): Seen {
  const seen: Seen = { posts: [] }
  const post = (url: string, reply: (body: unknown) => unknown, status = 200) =>
    http.post(`*/api${url}`, async ({ request }) => {
      const body = request.headers.get('content-type')?.includes('json')
        ? await request.json()
        : null
      seen.posts.push({ url, body })
      return HttpResponse.json(reply(body) as never, { status })
    })
  server.use(
    http.get('*/api/finance/accounts', () => HttpResponse.json([giro])),
    http.get('*/api/finance/transactions', () => HttpResponse.json({ items })),
    http.get('*/api/finance/transactions/:id', ({ params }) =>
      HttpResponse.json(items.find((x) => x.id === params.id) ?? tx(String(params.id))),
    ),
    http.get('*/api/finance/transactions/:id/split', () =>
      HttpResponse.json({
        can_edit: true,
        parts: [],
        labels_mine: false,
        labels_shared: false,
        labels_hidden: false,
        suggestions: [],
      }),
    ),
    http.get('*/api/finance/imports', () => HttpResponse.json([])),
    http.get('*/api/finance/transactions/:id/receipts', () => HttpResponse.json([])),
    post('/finance/transactions/bulk', () => ({
      run_id: 'run1',
      matched: 2,
      changed: 2,
      unchanged: 0,
      locked: 0,
      split: 0,
      forbidden: 0,
    })),
    post('/finance/bulk-runs/run1/undo', () => ({
      run_id: 'run1',
      matched: 2,
      changed: 2,
      unchanged: 0,
      locked: 0,
      split: 0,
      forbidden: 0,
    })),
  )
  return seen
}

// The booking's lock in its drawer and the bulk bar of «Транзакции» are tested with the page
// (views/TransactionsView.test.tsx).
describe('Reconciliation and lock (§9.56)', () => {
  it('reconciles an account from the pre-filled statement and reports a mismatch', async () => {
    const seen = useMoney()
    server.use(
      http.get('*/api/finance/accounts/:id/reconcile', () =>
        HttpResponse.json({
          account_id: 'a1',
          as_of: '2026-11-18',
          statement: eur('1000.00'),
          source: 'camt',
          import_id: 'i1',
          computed: eur('997.50'),
          basis: 'checkpoint',
          bookings: 14,
          locked_through: '2026-10-31',
        }),
      ),
      http.get('*/api/finance/reconciliations', () =>
        HttpResponse.json([
          recon({ id: 'r0', as_of: '2026-10-31', drift: eur('-3.00'), drift_count: 1 }),
        ]),
      ),
      http.post('*/api/finance/reconciliations', async ({ request }) => {
        seen.posts.push({ url: 'reconcile', body: await request.json() })
        return HttpResponse.json(
          recon({ status: 'mismatch', computed: eur('997.50'), difference: eur('2.50') }),
          { status: 201 },
        )
      }),
    )
    const { user } = renderApp({ path: '/money/accounts' })
    const row = await screen.findByTestId('reconcile-row')
    await user.click(within(row).getByTestId('reconcile-open'))
    expect(await within(row).findByTestId('reconcile-statement')).toHaveValue('1000,00')
    expect(within(row).getByTestId('reconcile-asof')).toHaveValue('2026-11-18')
    expect(within(row).getByTestId('reconcile-computed')).toHaveTextContent('14 операций')
    expect(await within(row).findByTestId('reconcile-drift')).toHaveTextContent('операций 1')
    await user.click(within(row).getByTestId('reconcile-run'))
    await waitFor(() =>
      expect(seen.posts).toContainEqual({
        url: 'reconcile',
        body: {
          account_id: 'a1',
          as_of: '2026-11-18',
          statement_balance: '1000.00',
          import_id: 'i1',
        },
      }),
    )
    expect(await within(row).findByTestId('reconcile-mismatch')).toHaveTextContent('разница')
  })

  it('offers the one-click reconciliation after a CAMT import', async () => {
    const seen = useMoney()
    server.use(
      http.post('*/api/finance/imports', () =>
        HttpResponse.json(
          {
            id: 'i9',
            account_id: 'a1',
            account_name: 'Giro',
            format: 'camt053',
            filename: 'nov.xml',
            imported: 2,
            duplicates: 0,
            skipped_old: 0,
            created_at: '2026-11-20T10:00:00Z',
          },
          { status: 201 },
        ),
      ),
      http.get('*/api/finance/accounts/:id/reconcile', () =>
        HttpResponse.json({
          account_id: 'a1',
          as_of: '2026-11-18',
          statement: eur('955.00'),
          source: 'camt',
          import_id: 'i9',
          computed: eur('955.00'),
          basis: 'opening',
          bookings: 2,
        }),
      ),
      http.post('*/api/finance/reconciliations', async ({ request }) => {
        seen.posts.push({ url: 'reconcile', body: await request.json() })
        return HttpResponse.json(recon({ bookings: 2 }), { status: 201 })
      }),
    )
    const { user } = renderApp({ path: '/money/accounts' })
    const card = await screen.findByTestId('import-card')
    await user.click(within(card).getByTestId('import-preview-toggle'))
    await user.upload(within(card).getByTestId('import-file'), new File(['<Document/>'], 'nov.xml'))
    const quick = await within(card).findByTestId('reconcile-quick-run')
    expect(quick).toHaveTextContent('Сверить: остаток 955,00')
    await user.click(quick)
    await waitFor(() =>
      expect(seen.posts).toContainEqual({
        url: 'reconcile',
        body: {
          account_id: 'a1',
          as_of: '2026-11-18',
          statement_balance: '955.00',
          import_id: 'i9',
        },
      }),
    )
    expect(await within(card).findByTestId('reconcile-matched')).toHaveTextContent('2 операций')
  })
})

describe('Bulk edit and saved views (§9.57)', () => {
  it('saves «Amazon > 50 €, 2026, no receipt», shows its totals and exports it', async () => {
    const seen = useMoney()
    const saved: SavedView[] = []
    server.use(
      http.post('*/api/finance/transactions/search', async ({ request }) => {
        seen.posts.push({ url: 'search', body: await request.json() })
        return HttpResponse.json({
          items: [tx('am1', { counterparty: 'Amazon Marketplace', amount: eur('-75.50') })],
          totals: { count: 1, sum: '-75.50', income: '0.00', expenses: '-75.50', currency: 'EUR' },
        })
      }),
      http.get('*/api/finance/views', () => HttpResponse.json(saved)),
      http.post('*/api/finance/views', async ({ request }) => {
        const body = (await request.json()) as SavedView
        seen.posts.push({ url: 'views', body })
        const v = {
          ...body,
          id: 'v1',
          is_mine: true,
          created_at: '2026-11-21T10:00:00Z',
        } as SavedView
        saved.push(v)
        return HttpResponse.json(v, { status: 201 })
      }),
      http.post('*/api/finance/transactions/export', async ({ request }) => {
        seen.posts.push({ url: 'export', body: await request.json() })
        return new HttpResponse('\ufeffDatum;Betrag\r\n', {
          headers: { 'Content-Type': 'text/csv' },
        })
      }),
    )
    const { user } = renderApp({ path: '/money/views' })
    const page = await screen.findByTestId('views-bookings')
    await user.type(within(page).getByTestId('f-counterparty'), 'amazon')
    await user.type(within(page).getByTestId('f-amount-min'), '50')
    await user.selectOptions(within(page).getByTestId('f-direction'), 'out')
    await user.type(within(page).getByTestId('f-from'), '2026-01-01')
    await user.type(within(page).getByTestId('f-to'), '2026-12-31')
    await user.selectOptions(within(page).getByTestId('f-receipt'), 'no')
    await user.click(within(page).getByTestId('f-apply'))
    const filter = {
      counterparty: 'amazon',
      amount_min: '50',
      direction: 'out',
      from: '2026-01-01',
      to: '2026-12-31',
      has_receipt: false,
    }
    await waitFor(() =>
      expect(seen.posts).toContainEqual({
        url: 'search',
        body: { filter: { ...filter, scope: 'all' }, limit: 200 },
      }),
    )
    expect(await within(page).findByTestId('view-totals')).toHaveTextContent('Операций: 1')
    await user.type(within(page).getByTestId('view-name'), 'Amazon > 50 €, 2026, без чека')
    await user.click(within(page).getByTestId('view-pinned'))
    await user.click(within(page).getByTestId('view-save'))
    await waitFor(() =>
      expect(seen.posts).toContainEqual({
        url: 'views',
        body: {
          module: 'bookings',
          name: 'Amazon > 50 €, 2026, без чека',
          filter,
          pinned: true,
          visibility: 'private',
        },
      }),
    )
    const chip = await screen.findByTestId('view-chip')
    expect(chip).toHaveTextContent('★ Amazon > 50 €, 2026, без чека')
    // The chip shows as soon as the views list refetches, but the ?view= update can land a render
    // later; only then is the editor remounted under the saved view's key. Clicking export before
    // that hits the editor being replaced and the request is never sent.
    await waitFor(() => expect(chip).toHaveAttribute('aria-pressed', 'true'))
    const URLs = globalThis.URL as unknown as {
      createObjectURL?: unknown
      revokeObjectURL?: unknown
    }
    URLs.createObjectURL = () => 'blob:x'
    URLs.revokeObjectURL = () => {}
    await user.click(within(await screen.findByTestId('views-bookings')).getByTestId('view-export'))
    await waitFor(() => expect(seen.posts.map((p) => p.url)).toContain('export'))
  })

  it('changes selected documents at once', async () => {
    useMoney()
    const doc = (id: string, is_mine = true) => ({
      id,
      owner_id: is_mine ? ME : 'x',
      is_mine,
      visibility: 'private',
      title: `Rechnung ${id}`,
      label: `Rechnung ${id}`,
      filename: `${id}.pdf`,
      mime_type: 'application/pdf',
      size_bytes: 100,
      sha256: 'ab',
      source: 'upload',
      status: 'extracted',
      effective_date: '2026-03-01',
      date_source: 'document',
      copies: 1,
      created_at: '2026-03-01T10:00:00Z',
      updated_at: '2026-03-01T10:00:00Z',
    })
    server.use(
      http.get('*/api/documents', () =>
        HttpResponse.json({ items: [doc('d1'), doc('d2', false)], total: 2 }),
      ),
      http.get('*/api/cases', () => HttpResponse.json({ items: [] })),
    )
    const bulk: { ids: string[]; visibility?: Visibility; originalLocation?: string }[] = []
    const transport = createTestTransport((router) =>
      router.service(DocumentService, {
        bulkUpdateDocuments: (req) => {
          bulk.push({
            ids: req.ids,
            ...(req.visibility === undefined ? {} : { visibility: req.visibility }),
            ...(req.originalLocation === undefined
              ? {}
              : { originalLocation: req.originalLocation }),
          })
          return { matched: 2, changed: 1, unchanged: 0, forbidden: 1, missing: 0 }
        },
      }),
    )
    const { user } = renderApp({ path: '/money/views?kind=documents', transport })
    const page = await screen.findByTestId('views-documents')
    expect(await within(page).findByTestId('docs-total')).toHaveTextContent('Документов: 2')
    expect(within(page).getByTestId('docs-bulk')).toHaveTextContent('Отметьте документы')
    expect(within(page).getByTestId('view-name')).toHaveAttribute(
      'placeholder',
      'например, счета 2026, страховки',
    )
    // Native date filters carry the app locale.
    for (const el of page.querySelectorAll('input[type="date"]'))
      expect(el).toHaveAttribute('lang', 'ru-RU')
    for (const box of within(page).getAllByTestId('doc-select')) await user.click(box)
    await user.click(within(page).getByTestId('docs-share'))
    await waitFor(() =>
      expect(bulk).toEqual([{ ids: ['d1', 'd2'], visibility: Visibility.HOUSEHOLD }]),
    )
    expect(await within(page).findByTestId('docs-result')).toHaveTextContent(
      'Изменено: 1 · не ваши: 1',
    )
  })

  it('says when the view in the link does not exist and redirects ?view= from other tabs', async () => {
    useMoney()
    server.use(http.get('*/api/finance/views', () => HttpResponse.json([])))
    const { user, router } = renderApp({ path: '/money?view=gone' })
    await waitFor(() => expect(router.state.location.pathname).toBe('/money/views'))
    expect(router.state.location.search).toBe('?view=gone')
    const notice = await screen.findByTestId('view-missing')
    expect(notice).toHaveTextContent('Вид из ссылки не найден')
    await user.click(within(notice).getByRole('button', { name: 'Новый вид' }))
    await waitFor(() => expect(router.state.location.search).toBe(''))
    expect(screen.queryByTestId('view-missing')).not.toBeInTheDocument()
  })

  it('deletes a saved view only after the dialog', async () => {
    useMoney()
    const view: SavedView = {
      id: 'v1',
      module: 'bookings',
      name: 'Reisekosten 2026',
      filter: {},
      pinned: false,
      is_mine: true,
      visibility: 'private',
      created_at: '2026-11-21T10:00:00Z',
    }
    let deleted = ''
    server.use(
      http.post('*/api/finance/transactions/search', () =>
        HttpResponse.json({
          items: [],
          totals: { count: 0, sum: '0.00', income: '0.00', expenses: '0.00', currency: 'EUR' },
        }),
      ),
      http.get('*/api/finance/views', () => HttpResponse.json(deleted ? [] : [view])),
      http.delete('*/api/finance/views/:id', ({ params }) => {
        deleted = String(params.id)
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderApp({ path: '/money/views?view=v1' })
    const del = await screen.findByRole('button', { name: 'Удалить вид' })
    await user.click(del)
    await cancelIn(user, 'Удалить вид «Reisekosten 2026»?')
    expect(deleted).toBe('')
    await user.click(del)
    await confirmIn(user, 'Удалить вид «Reisekosten 2026»?', 'Удалить')
    await waitFor(() => expect(deleted).toBe('v1'))
  })

  it('shows pinned views on Home', async () => {
    server.use(
      http.get('*/api/finance/views', ({ request }) =>
        HttpResponse.json(
          new URL(request.url).searchParams.get('pinned') === 'true'
            ? [
                {
                  id: 'v1',
                  module: 'bookings',
                  name: 'Reisekosten 2026',
                  filter: {},
                  pinned: true,
                  is_mine: true,
                  visibility: 'private',
                  created_at: '2026-11-21T10:00:00Z',
                },
              ]
            : [],
        ),
      ),
    )
    renderApp({ path: '/' })
    const link = await screen.findByTestId('pinned-view')
    expect(link).toHaveTextContent('Reisekosten 2026')
    expect(link).toHaveAttribute('href', '/money/views?view=v1')
  })
})

describe('ops helpers', () => {
  it('keeps the server total when the document list is capped', async () => {
    const page = (n: number, next?: string) => ({
      items: Array.from({ length: n }, (_, i) => ({ id: `${next ?? 'last'}-${i}` }) as never),
      total: 731,
      next_cursor: next ?? null,
    })
    const cursors: (string | undefined)[] = []
    const capped = await loadDocumentPages(async (cursor) => {
      cursors.push(cursor)
      return page(100, `c${cursors.length}`)
    })
    expect(cursors).toHaveLength(DOC_PAGES)
    expect(capped).toMatchObject({ total: 731, truncated: true })
    expect(capped.items).toHaveLength(DOC_PAGES * 100)
    const whole = await loadDocumentPages(async () => ({ ...page(3), total: 3 }))
    expect(whole).toMatchObject({ total: 3, truncated: false })
  })

  it('cleans filters and writes a safe CSV', async () => {
    expect(
      cleanFilter({ q: '', counterparty: 'x', amount_min: undefined, has_receipt: false }),
    ).toEqual({
      counterparty: 'x',
      has_receipt: false,
    })
    const bytes = new Uint8Array(await documentsCsv(['A', 'B'], [['=1+1', 'a;b']]).arrayBuffer())
    expect([...bytes.slice(0, 3)]).toEqual([0xef, 0xbb, 0xbf])
    expect(new TextDecoder().decode(bytes.slice(3))).toBe('A;B\r\n\'=1+1;"a;b"\r\n')
  })
})
