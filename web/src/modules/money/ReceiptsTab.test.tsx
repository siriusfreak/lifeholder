import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import type { Receipt, ReceiptList, Transaction, TxRef } from '../../test/restTypes.ts'
import { financeServer } from './financeTestServer.ts'
import { bookingPeriod } from './links.ts'

setupMswServer()

const ME = '00000000-0000-0000-0000-000000000001'
const SPOUSE = '00000000-0000-0000-0000-000000000002'

const reweTx: TxRef = {
  id: 'tx-rewe',
  booking_date: '2026-03-11',
  amount: { amount: '-23.45', currency: 'EUR' },
  name: 'REWE',
  account_name: 'Giro',
  role: 'payment',
  confidence: 0.93,
}

function receipt(over: Partial<Receipt>): Receipt {
  return {
    id: 'rc1',
    source: 'mail',
    owner_id: ME,
    owner_name: 'Вера',
    is_mine: true,
    visibility: 'private',
    kind: 'receipt',
    merchant: 'REWE',
    date: '2026-03-10',
    total: { amount: '23.45', currency: 'EUR' },
    order_ref: '',
    items: [{ desc: 'Milch', qty: 2, amount: '2.38' }],
    status: 'matched',
    manual: false,
    transactions: [reweTx],
    candidates: [],
    documents: [],
    ...over,
  }
}

const list: ReceiptList = {
  items: [
    receipt({}),
    receipt({
      id: 'rc2',
      merchant: 'Etsy',
      status: 'unmatched',
      reason: 'paypal_balance',
      transactions: [],
      total: { amount: '25.00', currency: 'EUR' },
    }),
    receipt({
      id: 'rc3',
      kind: 'invoice',
      merchant: 'Hausverwaltung',
      status: 'awaiting',
      due_on: '2026-12-01',
      transactions: [],
    }),
    receipt({
      id: 'doc5',
      source: 'document',
      document_source: 'drive',
      kind: 'invoice',
      merchant: 'Stadtwerke Berlin',
      status: 'unmatched',
      reason: 'amount_differs',
      transactions: [],
      candidates: [{ ...reweTx, id: 'tx-sw', name: 'Stadtwerke', confidence: 0.5 }],
      documents: [{ id: 'doc5', filename: 'stadtwerke.pdf' }],
    }),
    receipt({
      id: 'rc4',
      owner_id: SPOUSE,
      owner_name: 'Олег',
      is_mine: false,
      visibility: 'household',
      merchant: 'Lidl',
      transactions: [{ ...reweTx, id: 'tx-lidl', name: 'LIDL' }],
    }),
  ],
  counts: { matched: 2, unmatched: 2, paid_other: 0, awaiting: 1 },
  truncated: false,
}

interface Seen {
  queries: URLSearchParams[]
  posts: { url: string; body: unknown }[]
}

function useReceipts(): Seen {
  const seen: Seen = { queries: [], posts: [] }
  server.use(
    http.get('*/api/finance/receipts', ({ request }) => {
      const q = new URL(request.url).searchParams
      seen.queries.push(q)
      const status = q.get('status')
      return HttpResponse.json({
        ...list,
        items: status ? list.items.filter((r) => r.status === status) : list.items,
      })
    }),
    http.get('*/api/finance/receipts/:id', ({ params }) =>
      HttpResponse.json(list.items.find((r) => r.id === params.id) ?? list.items[0]),
    ),
    http.get('*/api/finance/receipts/:id/candidates', () =>
      HttpResponse.json([
        { ...reweTx, id: 'c1', name: 'ETSY via PayPal', confidence: 0.7 },
        { ...reweTx, id: 'c2', name: 'Amazon', confidence: 0.2 },
      ]),
    ),
    http.post('*/api/finance/receipts/:id/:action', async ({ request, params }) => {
      const body = request.headers.get('content-type') ? await request.json() : null
      seen.posts.push({ url: `${params.id}/${params.action}`, body })
      return HttpResponse.json(list.items[1])
    }),
    http.get('*/api/finance/summary', () =>
      HttpResponse.json({
        from: '2026-03-01',
        to: '2026-03-31',
        income: { amount: '0', currency: 'EUR' },
        expenses: { amount: '0', currency: 'EUR' },
        net: { amount: '0', currency: 'EUR' },
        transactions: 0,
        review: 0,
        tax_relevant: 0,
        by_category: [],
      }),
    ),
    http.get('*/api/finance/accounts', () => HttpResponse.json([])),
  )
  return seen
}

describe('Money receipts & invoices', () => {
  it('lists receipts with status, payment and reason, and filters by status', async () => {
    const seen = useReceipts()
    const { user, router } = renderApp({ path: '/money/receipts?period=2026-03' })
    const table = await screen.findByTestId('rc-list')
    const rows = await within(table).findAllByTestId('rc-row')
    expect(rows).toHaveLength(5)
    expect(seen.queries[0]?.get('from')).toBe('2026-03-01')
    expect(seen.queries[0]?.get('to')).toBe('2026-03-31')
    // Matched: the booking links into the Money drawer of its month.
    const link = within(rows[0] as HTMLElement).getByTestId('rc-tx-link')
    expect(link).toHaveAttribute('href', '/money?period=2026-03&open=transaction%3Atx-rewe')
    expect(rows[0]).toHaveTextContent('сопоставлено')
    // Unmatched: the probable reason.
    expect(rows[1]).toHaveTextContent('не найдено')
    expect(rows[1]).toHaveTextContent('вероятно, с баланса PayPal')
    // Awaiting: the due date.
    expect(rows[2]).toHaveTextContent('ждёт оплаты')
    expect(rows[2]).toHaveTextContent('оплатить до 01.12.2026')
    // A scan from Drive: the document opens in the viewer; a near amount is offered.
    expect(rows[3]).toHaveTextContent('Документ, скан с Диска')
    expect(rows[3]).toHaveTextContent('магазин списал похожую, но другую сумму')
    expect(within(rows[3] as HTMLElement).getByTestId('rc-doc-link')).toHaveAttribute(
      'href',
      '/papers/documents/doc5',
    )
    // The other member's shared receipt: no actions, says whose it is.
    expect(rows[4]).toHaveTextContent('из почты Олег')
    expect(within(rows[4] as HTMLElement).queryByTestId('rc-actions')).toBeNull()
    expect(screen.getByTestId('rc-count-matched')).toHaveTextContent('2')

    await user.click(screen.getByTestId('rc-count-unmatched'))
    await waitFor(() => expect(router.state.location.search).toContain('status=unmatched'))
    await waitFor(() => expect(within(table).getAllByTestId('rc-row')).toHaveLength(2))
    expect(seen.queries.at(-1)?.get('status')).toBe('unmatched')
  })

  it('marks a receipt as paid otherwise and unlinks a match', async () => {
    const seen = useReceipts()
    const { user } = renderApp({ path: '/money/receipts?period=2026-03' })
    const rows = await screen.findAllByTestId('rc-row')
    await user.click(within(rows[1] as HTMLElement).getByTestId('rc-actions'))
    await user.click(await screen.findByTestId('rc-act-cash'))
    await waitFor(() =>
      expect(seen.posts).toContainEqual({ url: 'rc2/paid-other', body: { method: 'cash' } }),
    )
    await user.click(within(rows[0] as HTMLElement).getByTestId('rc-actions'))
    await user.click(await screen.findByTestId('rc-act-unlink'))
    await waitFor(() => expect(seen.posts).toContainEqual({ url: 'rc1/unlink', body: null }))
  })

  it('matches a receipt by hand from the candidates', async () => {
    const seen = useReceipts()
    const { user, router } = renderApp({ path: '/money/receipts?period=2026-03' })
    const rows = await screen.findAllByTestId('rc-row')
    await user.click(within(rows[1] as HTMLElement).getByTestId('rc-actions'))
    await user.click(await screen.findByTestId('rc-act-match'))
    await waitFor(() => expect(router.state.location.search).toContain('match=rc2'))
    const drawer = await screen.findByTestId('rc-match')
    const cands = await within(drawer).findAllByTestId('rc-cand')
    expect(cands).toHaveLength(2)
    expect(within(drawer).getByTestId('rc-match-save')).toBeDisabled()
    await user.click(within(cands[0] as HTMLElement).getByRole('checkbox'))
    await user.click(within(drawer).getByTestId('rc-match-save'))
    await waitFor(() =>
      expect(seen.posts).toContainEqual({ url: 'rc2/match', body: { transaction_ids: ['c1'] } }),
    )
    await waitFor(() => expect(router.state.location.search).not.toContain('match='))
  })

  it('shows the receipt in the transaction drawer, with the email only for its owner', async () => {
    const t: Transaction = {
      id: 'tx-rewe',
      owner_id: ME,
      is_mine: true,
      visibility: 'household',
      account_id: 'a1',
      account_name: 'Giro',
      booking_date: '2026-03-11',
      amount: { amount: '-23.45', currency: 'EUR' },
      counterparty: '',
      display_name: 'Kartenzahlung …4711',
      name_source: 'code',
      receipt_count: 2,
      purpose: '',
      merchant: '',
      needs_review: false,
      is_transfer: false,
      source: 'enablebanking',
      created_at: '2026-03-11T10:00:00Z',
    }
    useReceipts()
    // The list and the drawer are on finance.v1.
    const { transport } = financeServer({
      transactions: [t],
      txReceipts: {
        'tx-rewe': [
          receipt({ email_id: 'em1', documents: [{ id: 'doc1', filename: 'bon.pdf' }] }),
          receipt({ id: 'rc4', is_mine: false, owner_id: SPOUSE, owner_name: 'Олег' }),
          receipt({
            id: 'doc9',
            source: 'document',
            document_source: 'drive',
            kind: 'invoice',
            is_mine: false,
            owner_id: SPOUSE,
            owner_name: 'Олег',
            documents: [{ id: 'doc9', filename: 'stadtwerke.pdf' }],
          }),
        ],
      },
    })
    const { user } = renderApp({
      path: '/money?period=2026-03&open=transaction:tx-rewe',
      transport,
    })
    const drawer = await screen.findByTestId('tx-detail')
    // The nameless booking is titled by its derived name.
    await waitFor(() =>
      expect(within(drawer).getByRole('heading', { level: 2 })).toHaveTextContent(
        'Kartenzahlung …4711',
      ),
    )
    expect(within(drawer).getByTestId('tx-derived-name')).toHaveTextContent('вид операции')
    await user.click(within(drawer).getByRole('tab', { name: /Чеки/ }))
    const receipts = await within(drawer).findAllByTestId('tx-receipt')
    expect(receipts).toHaveLength(3)
    // A shared scan of the other member opens in the document viewer.
    expect(receipts[2]).toHaveTextContent('Счёт: документ')
    expect(receipts[2]).toHaveTextContent('документ Олег')
    expect(within(receipts[2] as HTMLElement).getByTestId('tx-receipt-doc')).toHaveAttribute(
      'href',
      '/papers/documents/doc9',
    )
    expect(receipts[0]).toHaveTextContent('Milch')
    expect(within(receipts[0] as HTMLElement).getByTestId('tx-receipt-mail')).toHaveAttribute(
      'href',
      '/inbox/all?email=em1',
    )
    expect(within(receipts[0] as HTMLElement).getByTestId('tx-receipt-file')).toHaveAttribute(
      'href',
      '/papers/documents/doc1',
    )
    expect(within(receipts[1] as HTMLElement).queryByTestId('tx-receipt-mail')).toBeNull()
    expect(receipts[1]).toHaveTextContent('из почты Олег')
    // The list row carries the receipt mark and the derived name.
    const row = await screen.findByTestId('tx-row')
    expect(row).toHaveTextContent('Kartenzahlung …4711')
    expect(
      within(row.closest('tr') as HTMLElement).getByTestId('tx-has-receipt'),
    ).toBeInTheDocument()
  })

  it('bookingPeriod is the month of a date', () => {
    expect(bookingPeriod('2026-03-11')).toBe('2026-03')
  })
})
