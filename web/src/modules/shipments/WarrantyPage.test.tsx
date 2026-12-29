import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import type { components } from '../../api/gen/shipments.ts'
import { fromRest } from '../../api/restShape.ts'
import { PurchaseSchema, ReturnSchema } from '../../gen/lifeholder/shipments/v1/shipments_pb.ts'
import { cancelIn, confirmIn } from '../../test/confirm.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { matchesPurchase, nextDeadline, returnTitle } from './queries.ts'
import { PURCHASES_PAGE } from './WarrantyPage.tsx'

type Purchase = components['schemas']['Purchase']
type Return = components['schemas']['Return']
const asPurchase = (p: Purchase) => fromRest(PurchaseSchema, p)
const asReturn = (r: Return) => fromRest(ReturnSchema, r)

setupMswServer()

function iso(daysFromToday: number): string {
  const d = new Date()
  d.setDate(d.getDate() + daysFromToday)
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

function purchase(over: Partial<Purchase>): Purchase {
  return {
    id: 'p1',
    is_mine: true,
    visibility: 'private',
    shop: 'amazon',
    shop_name: 'Amazon.de',
    order_ref: '302-1234567-7654321',
    items: ['Kopfhörer Sony WH-1000', 'Plant Lamp'],
    total: '64.90',
    currency: 'EUR',
    ordered_on: iso(-40),
    delivered_on: iso(-38),
    delivery: 'shipment',
    shipment_count: 1,
    warranty: {
      withdrawal_until: iso(-24),
      presumption_until: iso(10),
      warranty_until: iso(700),
      garantie_until: iso(1000),
    },
    garantie_months: 36,
    garantie_source: 'mail',
    hidden: false,
    extraction_id: 'x1',
    document_id: 'd1',
    ...over,
  }
}

function ret(over: Partial<Return>): Return {
  return {
    id: 'r1',
    order_id: 'p2',
    merchant: 'Zalando',
    order_ref: '10203040506',
    item: 'Sneaker',
    expected_amount: '89.00',
    currency: 'EUR',
    started_on: iso(-31),
    source: 'mail',
    status: 'awaiting',
    manual: false,
    waiting_days: 31,
    overdue: true,
    start_email_id: 'e1',
    ...over,
  }
}

const returns: Return[] = [
  ret({}),
  ret({
    id: 'r2',
    merchant: 'Amazon.de',
    item: 'Plant Lamp',
    status: 'refunded',
    overdue: false,
    waiting_days: 0,
    refunded_on: iso(-20),
    refund_amount: '24.90',
    refund_transaction_id: 't0',
  }),
]

function backend(seen: { url: string; body?: unknown }[]) {
  server.use(
    http.get('*/api/shipments/purchases', ({ request }) => {
      seen.push({ url: request.url })
      const filter = new URL(request.url).searchParams.get('filter')
      if (filter === 'hidden')
        return HttpResponse.json({
          items: [
            purchase({ id: 'p3', shop_name: 'Deutsche Bahn', items: [], order_ref: 'ABC123' }),
          ],
        })
      return HttpResponse.json({
        items: [
          purchase({}),
          purchase({
            id: 'p4',
            is_mine: false,
            visibility: 'household',
            shop_name: 'Otto',
            items: ['Staubsauger'],
            extraction_id: null,
            document_id: null,
            garantie_months: 0,
            garantie_source: null,
            delivery: 'estimated',
          }),
        ],
      })
    }),
    http.get('*/api/shipments/returns', () => HttpResponse.json({ items: returns })),
    http.get('*/api/shipments/returns/:id/candidates', () =>
      HttpResponse.json([
        {
          transaction_id: 't1',
          booking_date: iso(-2),
          amount: '89.00',
          currency: 'EUR',
          name: 'PayPal Europe',
          account_name: 'PayPal',
        },
      ]),
    ),
    http.post('*/api/shipments/returns/:id/decide', async ({ request, params }) => {
      const body = await request.json()
      seen.push({ url: request.url, body })
      return HttpResponse.json(ret({ id: String(params.id), status: 'dismissed', overdue: false }))
    }),
    http.post('*/api/shipments/purchases/check', ({ request }) => {
      seen.push({ url: request.url })
      return new HttpResponse(null, { status: 202 })
    }),
  )
}

describe('WarrantyPage', () => {
  it('shows the agent’s parcel plans in the module’s words, no tracking number in the plan', async () => {
    backend([])
    server.use(
      http.get('*/api/shipments/purchases/summary', () =>
        HttpResponse.json({
          awaiting: 0,
          announced: 0,
          overdue: 0,
          returns: [],
          ending: [],
          covered: 0,
        }),
      ),
    )
    const { createTestTransport } = await import('../../test/transport.ts')
    const { ActionsService, RiskClass } = await import('../../components/decisions/queries.ts')
    const transport = createTestTransport((router) =>
      router.service(ActionsService, {
        listDecisions: (req) => {
          expect(req.kinds).toEqual(['shipments.change'])
          return {
            items: [
              {
                id: 'p1',
                kind: 'shipments.change',
                riskClass: RiskClass.C1,
                params: {
                  changes: [
                    { id: 's1', op: 'received', on: '2026-11-19' },
                    { id: 's2', op: 'link', order_id: 'o1' },
                  ],
                },
                diff: [
                  {
                    entity: 'shipment',
                    id: 's1',
                    label: 'Kopfhörer',
                    field: 'status',
                    before: 'in_transit',
                    after: 'delivered',
                  },
                  {
                    entity: 'shipment',
                    id: 's1',
                    label: 'Kopfhörer',
                    field: 'delivered_on',
                    before: '',
                    after: '2026-11-19',
                  },
                  {
                    entity: 'shipment',
                    id: 's2',
                    label: 'Lampe',
                    field: 'order',
                    before: '',
                    after: 'Amazon 302-1234567-1234567',
                  },
                ],
                diffRecords: 2,
              },
            ],
          }
        },
      }),
    )
    renderApp({ path: '/warranty?view=parcels', transport })
    const plans = await screen.findByTestId('warranty-proposals')
    expect(within(plans).getByText('Посылки')).toBeInTheDocument()
    const lead = await within(plans).findByTestId('parcel-lead')
    expect(lead).toHaveTextContent(
      'Получена 19.11.2026: с этого дня считаются Widerruf и гарантия заказа',
    )
    expect(lead).toHaveTextContent('Относится к заказу')
    expect(within(plans).getByText('в пути')).toBeInTheDocument()
    expect(within(plans).getByText('доставлено')).toBeInTheDocument()
    expect(within(plans).getByText('Заказ')).toBeInTheDocument()
    expect(plans).not.toHaveTextContent(/\d{12,}/)
  })

  it('lists purchases with their dates, the hidden ones apart, and checks on request', async () => {
    const seen: { url: string; body?: unknown }[] = []
    backend(seen)
    server.use(
      http.get('*/api/shipments/purchases/summary', () =>
        HttpResponse.json({
          awaiting: 1,
          announced: 0,
          overdue: 1,
          returns,
          ending: [],
          covered: 2,
        }),
      ),
    )
    const { user } = renderApp({ path: '/warranty' })
    const purchases = await screen.findAllByTestId('purchase-row')
    expect(purchases).toHaveLength(2)
    const first = purchases[0] as HTMLElement
    expect(first).toHaveTextContent('Kopfhörer Sony WH-1000')
    expect(first).toHaveTextContent('+ ещё 1')
    expect(within(first).getByTestId('purchase-next')).toHaveTextContent('Beweislastumkehr')
    const partner = purchases[1] as HTMLElement
    expect(partner).toHaveTextContent('сроки считаются от заказа')
    // The spouse's purchase has no actions here.
    expect(within(partner).queryByRole('button', { name: 'Действия' })).toBeNull()
    // The overdue refund is on top.
    expect(screen.getByTestId('warranty-actions')).toHaveTextContent('Zalando · Sneaker')
    expect(screen.getByTestId('warranty-overdue')).toHaveTextContent('1')

    // A purchase opens with its dates; the Widerruf is over and says so.
    await user.click(within(first).getByText('Kopfhörer Sony WH-1000'))
    const drawer = await screen.findByTestId('purchase-drawer')
    expect(within(drawer).getByTestId('purchase-dates')).toHaveTextContent('Beweislastumkehr')
    expect(within(drawer).getByTestId('purchase-dates')).toHaveTextContent(
      /Widerruf \(14 дней\)\d{2}\.\d{2}\.\d{4}истёк/,
    )
    expect(drawer).toHaveTextContent('Garantie 36 мес. · по письму')
    await user.click(within(drawer).getByTestId('purchase-drawer-close'))

    await user.click(screen.getByRole('radio', { name: 'Скрытые и услуги' }))
    const service = await screen.findByText('Deutsche Bahn')
    const row = service.closest('tr') as HTMLElement
    // A purchase without items is named by its shop; services carry no warranty countdown.
    expect(row.textContent?.match(/Deutsche Bahn/g)).toHaveLength(1)
    expect(row).toHaveTextContent('сроки не отслеживаются')
    expect(within(row).queryByTestId('purchase-next')).toBeNull()
    expect(seen.some((x) => x.url.includes('filter=hidden'))).toBe(true)

    await user.click(
      within(screen.getByTestId('warranty-actions')).getByRole('button', {
        name: 'Проверить сейчас',
      }),
    )
    await waitFor(() => expect(seen.some((x) => x.url.endsWith('/purchases/check'))).toBe(true))
  })

  it('lists returns, dismisses one and links a credit by hand', async () => {
    const seen: { url: string; body?: unknown }[] = []
    backend(seen)
    const { user } = renderApp({ path: '/warranty?view=returns' })
    const rows = await screen.findAllByTestId('return-row')
    expect(rows).toHaveLength(2)
    expect(within(rows[0] as HTMLElement).getByTestId('return-status')).toHaveTextContent(
      'денег нет',
    )
    expect(rows[0]).toHaveTextContent('ждём 31 дн.')
    expect(within(rows[1] as HTMLElement).getByTestId('return-status')).toHaveTextContent(
      'деньги пришли',
    )
    await user.click(within(rows[0] as HTMLElement).getByRole('button', { name: 'Действия' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Не ждать возврата денег' }))
    await waitFor(() => expect(seen.find((x) => x.body)?.body).toEqual({ action: 'dismiss' }))

    await user.click(within(rows[0] as HTMLElement).getByRole('button', { name: 'Деньги пришли' }))
    const option = await screen.findByTestId('credit-option')
    expect(option).toHaveTextContent('PayPal Europe')
    await user.click(option)
    await waitFor(() =>
      expect(seen.filter((x) => x.body).at(-1)?.body).toEqual({
        action: 'refunded',
        transaction_id: 't1',
      }),
    )
  })
})

describe('WarrantyPage links and edge cases', () => {
  it('opens on the return a link points at, in the full list', async () => {
    const seen: string[] = []
    server.use(
      http.get('*/api/shipments/purchases', () => HttpResponse.json({ items: [] })),
      http.get('*/api/shipments/returns', ({ request }) => {
        seen.push(request.url)
        return HttpResponse.json({
          items: [
            ...returns,
            ret({
              id: 'r3',
              merchant: 'Otto',
              status: 'refunded',
              overdue: false,
              waiting_days: 0,
              refunded_on: iso(-200),
              refund_amount: null,
            }),
          ],
        })
      }),
    )
    const { router } = renderApp({ path: '/warranty?return=r3' })
    const rows = await screen.findAllByTestId('return-row')
    await waitFor(() =>
      expect(rows.find((r) => r.getAttribute('aria-current') === 'true')).toHaveTextContent('Otto'),
    )
    const focused = rows.find((r) => r.getAttribute('aria-current') === 'true')
    expect(focused).toHaveTextContent('по письму; поступление на подключённых счетах не найдено')
    expect(seen.some((u) => u.includes('filter=all'))).toBe(true)
    expect(router.state.location.search).toContain('open=purchase_return%3Ar3')
  })

  it('an emptied Garantie field changes nothing', async () => {
    const patches: unknown[] = []
    server.use(
      http.get('*/api/shipments/purchases', () =>
        HttpResponse.json({ items: [purchase({ garantie_months: 36 })] }),
      ),
      http.patch('*/api/shipments/purchases/:id', async ({ request }) => {
        const text = await request.text()
        patches.push(text ? JSON.parse(text) : {})
        return HttpResponse.json(purchase({}))
      }),
    )
    const { user } = renderApp({ path: '/warranty' })
    const row = await screen.findByTestId('purchase-row')
    await user.click(within(row).getByRole('button', { name: 'Действия' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Дата доставки и гарантия…' }))
    const form = await screen.findByTestId('purchase-edit-form')
    await user.clear(within(form).getByLabelText(/^Гарантия производителя/))
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(patches).toHaveLength(1))
    expect(patches[0]).toEqual({})
  })

  it('names a return with no shop, item or order number', async () => {
    server.use(
      http.get('*/api/shipments/returns', () =>
        HttpResponse.json({
          items: [ret({ merchant: '', item: '', order_ref: '', source: 'shipment' })],
        }),
      ),
    )
    renderApp({ path: '/warranty?view=returns' })
    const row = await screen.findByTestId('return-row')
    expect(row).toHaveTextContent(/Возврат от \d{2}\.\d{2}\.\d{4}/)
    expect(row).toHaveTextContent('посылка вернулась')
  })

  it('pages a long purchase list and searches it', async () => {
    const many = Array.from({ length: PURCHASES_PAGE + 7 }, (_, i) =>
      purchase({ id: `p${i}`, items: [`Item ${i}`], order_ref: `R-${i}` }),
    )
    server.use(http.get('*/api/shipments/purchases', () => HttpResponse.json({ items: many })))
    const { user } = renderApp({ path: '/warranty' })
    await waitFor(() => expect(screen.getAllByTestId('purchase-row')).toHaveLength(PURCHASES_PAGE))
    const more = screen.getByTestId('purchases-more')
    expect(more).toHaveTextContent('Показать ещё 7')
    await user.click(more)
    expect(screen.getAllByTestId('purchase-row')).toHaveLength(PURCHASES_PAGE + 7)
    expect(screen.queryByTestId('purchases-more')).toBeNull()

    await user.type(screen.getByRole('textbox', { name: /Найти покупку/ }), 'item 12')
    await waitFor(() => expect(screen.getAllByTestId('purchase-row')).toHaveLength(1))
    expect(screen.getByTestId('purchase-row')).toHaveTextContent('Item 12')
    await user.type(screen.getByRole('textbox', { name: /Найти покупку/ }), 'x')
    expect(await screen.findByText('Ничего не найдено.')).toBeInTheDocument()
  })

  it('opens a parcel the old inbox link names and stops tracking it after the dialog', async () => {
    let deleted = false
    const parcel = {
      id: 's1',
      owner_id: '00000000-0000-0000-0000-000000000001',
      is_mine: true,
      visibility: 'private',
      carrier: 'dhl',
      carrier_name: 'DHL',
      tracking_number: '00340434161094000501',
      tracking_url:
        'https://www.dhl.de/de/privatkunden/pakete-empfangen/verfolgen.html?piececode=00340434161094000501',
      label: 'Monitor 27"',
      order: { shop: 'amazon', shop_name: 'Amazon', order_ref: '302-1' },
      status: 'out_for_delivery',
      status_text: 'Die Sendung wurde in das Zustellfahrzeug geladen.',
      api_tracking: true,
      days_since_news: 0,
      source: 'manual',
      created_at: '2026-11-19T08:00:00Z',
      updated_at: '2026-11-20T08:00:00Z',
    }
    server.use(
      http.get('*/api/shipments', () =>
        HttpResponse.json({ items: deleted ? [] : [parcel], total: deleted ? 0 : 1 }),
      ),
      http.get('*/api/shipments/carriers', () =>
        HttpResponse.json([{ id: 'dhl', name: 'DHL', api_tracking: true }]),
      ),
      http.get('*/api/shipments/s1', () => HttpResponse.json({ ...parcel, events: [] })),
      http.delete('*/api/shipments/s1', () => {
        deleted = true
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user, router } = renderApp({ path: '/inbox/shipments?shipment=s1' })
    const drawer = await screen.findByTestId('parcel-drawer')
    await waitFor(() => expect(drawer).toHaveTextContent('Amazon · 302-1'))
    expect(router.state.location.pathname).toBe('/obligations/warranty')
    const stop = within(drawer).getByRole('button', { name: 'Не отслеживать' })
    await user.click(stop)
    await cancelIn(user, 'Удалить посылку и её историю?')
    expect(deleted).toBe(false)
    await user.click(stop)
    await confirmIn(user, 'Удалить посылку и её историю?', 'Удалить')
    await waitFor(() => expect(deleted).toBe(true))
    await waitFor(() => expect(router.state.location.search).not.toContain('shipment'))
  })
})

describe('returnTitle and matchesPurchase', () => {
  it('falls back from shop and item to the order number, then to nothing', () => {
    expect(returnTitle(asReturn(ret({})))).toBe('Zalando · Sneaker')
    expect(returnTitle(asReturn(ret({ merchant: '', item: '' })))).toBe('10203040506')
    expect(returnTitle(asReturn(ret({ merchant: '', item: '', order_ref: '' })))).toBe('')
    // Blank fields render as nothing, so they fall through to the generic label too.
    expect(returnTitle(asReturn(ret({ merchant: ' ', item: '​', order_ref: '  ' })))).toBe('')
    expect(returnTitle(asReturn(ret({ merchant: ' Otto ', item: '' })))).toBe('Otto')
  })

  it('matches every word against items, shop and order number', () => {
    const p = asPurchase(purchase({}))
    expect(matchesPurchase(p, '')).toBe(true)
    expect(matchesPurchase(p, 'sony amazon')).toBe(true)
    expect(matchesPurchase(p, '302-1234567')).toBe(true)
    expect(matchesPurchase(p, 'sony otto')).toBe(false)
  })
})

describe('nextDeadline', () => {
  it('picks the nearest date ahead and skips an estimated Widerruf', () => {
    expect(nextDeadline(asPurchase(purchase({})))?.kind).toBe('presumption')
    const fresh = purchase({
      warranty: {
        withdrawal_until: iso(3),
        presumption_until: iso(300),
        warranty_until: iso(700),
      },
    })
    expect(nextDeadline(asPurchase(fresh))?.kind).toBe('withdrawal')
    expect(nextDeadline(asPurchase({ ...fresh, delivery: 'estimated' }))?.kind).toBe('presumption')
    expect(
      nextDeadline(
        asPurchase(
          purchase({
            warranty: {
              withdrawal_until: iso(-800),
              presumption_until: iso(-400),
              warranty_until: iso(-1),
            },
          }),
        ),
      ),
    ).toBeUndefined()
  })
})
