import { screen, waitFor } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { components } from '../../api/gen/shipments.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { mailHandlers } from '../inbox/mailTestData.ts'

// The main scenario of «Гарантии и возвраты» and the parcels, written before the pages move to the
// record tracker (stage 4): a purchase with its warranty dates and a return started for it, a
// return whose money came (the booking picked), and a parcel on its way with the link to its own
// carrier. The backend is the REST API's MSW handlers and every step reads the screen as a person
// does (texts, labels, the row's «Действия» menu), so it holds for the old pages and the rewritten
// one alike; ?view= picks the rewritten page's list and is ignored by the old one.

setupMswServer()
beforeEach(() => server.use(...mailHandlers()))

type S = components['schemas']
const PURCHASE = '00000000-0000-4000-8000-000000000201'
const RETURN = '00000000-0000-4000-8000-000000000202'
const PARCEL = '00000000-0000-4000-8000-000000000203'

const purchase: S['Purchase'] = {
  id: PURCHASE,
  is_mine: true,
  visibility: 'private',
  shop: 'muster',
  shop_name: 'Muster Shop',
  order_ref: '302-1234567',
  items: ['Kopfhörer Muster X1'],
  total: '149.90',
  currency: 'EUR',
  ordered_on: '2026-11-01',
  delivered_on: '2026-11-03',
  delivery: 'shipment',
  shipment_count: 1,
  warranty: {
    withdrawal_until: '2026-11-17',
    presumption_until: '2027-11-03',
    warranty_until: '2028-11-03',
  },
  garantie_months: 0,
  hidden: false,
}

const ret: S['Return'] = {
  id: RETURN,
  order_id: PURCHASE,
  merchant: 'Muster Mode',
  order_ref: '10203040506',
  item: 'Sneaker',
  expected_amount: '89.00',
  currency: 'EUR',
  started_on: '2026-10-20',
  source: 'mail',
  status: 'awaiting',
  manual: false,
  waiting_days: 31,
  overdue: true,
}

const parcel: S['Shipment'] = {
  id: PARCEL,
  owner_id: '00000000-0000-4000-8000-000000000001',
  is_mine: true,
  visibility: 'private',
  carrier: 'dhl',
  carrier_name: 'DHL',
  tracking_number: '00340434161094000501',
  tracking_url:
    'https://www.dhl.de/de/privatkunden/pakete-empfangen/verfolgen.html?piececode=00340434161094000501',
  label: 'Monitor 27"',
  order: { shop: 'muster', shop_name: 'Muster Shop', order_ref: '302-1' },
  status: 'out_for_delivery',
  status_text: 'Die Sendung wurde in das Zustellfahrzeug geladen.',
  api_tracking: true,
  days_since_news: 0,
  source: 'manual',
  events: [],
  created_at: '2026-11-19T08:00:00Z',
  updated_at: '2026-11-20T08:00:00Z',
}

describe('Гарантии и возвраты: main scenario', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-11-20T09:00:00'))
  })
  afterEach(() => vi.useRealTimers())

  it('starts a return, closes one by its booking and shows a parcel with its carrier', async () => {
    const started: Record<string, unknown>[] = []
    const decided: Record<string, unknown>[] = []
    let purchases: S['Purchase'][] = [purchase]
    let returns: S['Return'][] = []
    server.use(
      http.get('*/api/shipments/purchases', () => HttpResponse.json({ items: purchases })),
      http.get('*/api/shipments/purchases/summary', () =>
        HttpResponse.json({
          awaiting: returns.length,
          announced: 0,
          overdue: returns.length,
          returns,
          ending: [],
          covered: 1,
        }),
      ),
      http.get('*/api/shipments/returns', () => HttpResponse.json({ items: returns })),
      http.post('*/api/shipments/returns', async ({ request }) => {
        started.push((await request.json()) as Record<string, unknown>)
        return HttpResponse.json({ ...ret, manual: true }, { status: 201 })
      }),
      http.get('*/api/shipments/returns/:id/candidates', () =>
        HttpResponse.json([
          {
            transaction_id: '00000000-0000-4000-8000-000000000204',
            booking_date: '2026-11-18',
            amount: '89.00',
            currency: 'EUR',
            name: 'MUSTER MODE GMBH',
            account_name: 'Girokonto',
          },
        ]),
      ),
      http.post('*/api/shipments/returns/:id/decide', async ({ request, params }) => {
        decided.push({ id: params.id, ...((await request.json()) as object) })
        return HttpResponse.json({ ...ret, status: 'refunded' })
      }),
      http.get('*/api/shipments', () => HttpResponse.json({ items: [parcel], total: 1 })),
      http.get('*/api/shipments/carriers', () =>
        HttpResponse.json([{ id: 'dhl', name: 'DHL', api_tracking: true }]),
      ),
      http.get('*/api/shipments/:id', () => HttpResponse.json(parcel)),
    )

    // A purchase with its Gewährleistung date; a return started from its menu.
    const first = renderApp({ path: '/obligations/warranty' })
    expect((await screen.findAllByText(/Kopfhörer Muster X1/)).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/03\.11\.2028/).length).toBeGreaterThan(0)
    await first.user.click(screen.getByRole('button', { name: 'Действия' }))
    await first.user.click(await screen.findByRole('menuitem', { name: 'Оформить возврат' }))
    // The amount comes from the order; the person may change it.
    const amount = await screen.findByLabelText(/^Ожидаемая сумма, €/)
    await first.user.clear(amount)
    await first.user.type(amount, '149,90')
    await first.user.click(screen.getByRole('button', { name: 'Ждать возврат денег' }))
    await waitFor(() =>
      expect(started.at(-1)).toMatchObject({ order_id: PURCHASE, expected_amount: '149.90' }),
    )
    first.unmount()

    // The return waits for its money: the credit that paid it closes it.
    purchases = []
    returns = [ret]
    const second = renderApp({ path: '/obligations/warranty?view=returns' })
    expect((await screen.findAllByText(/Sneaker/)).length).toBeGreaterThan(0)
    expect(screen.getAllByText('денег нет').length).toBeGreaterThan(0)
    await second.user.click(screen.getByRole('button', { name: 'Действия' }))
    await second.user.click(await screen.findByRole('menuitem', { name: 'Деньги пришли…' }))
    await second.user.click(
      await screen.findByRole('button', {
        name: /^Выбрать поступление 89,00\s€ от 18\.11\.2026: MUSTER MODE GMBH$/,
      }),
    )
    await waitFor(() =>
      expect(decided).toContainEqual({
        id: RETURN,
        action: 'refunded',
        transaction_id: '00000000-0000-4000-8000-000000000204',
      }),
    )
    second.unmount()

    // A parcel on its way: its state and the link to its own carrier, nowhere else.
    renderApp({ path: `/inbox/shipments?shipment=${PARCEL}` })
    expect((await screen.findAllByText(/Monitor 27"/)).length).toBeGreaterThan(0)
    expect(screen.getAllByText('в доставке').length).toBeGreaterThan(0)
    const carrier = await screen.findByRole('link', { name: /Открыть у перевозчика/ })
    expect(carrier).toHaveAttribute('href', parcel.tracking_url)
  })
})
