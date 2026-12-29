import { act, screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import type { components } from '../../api/gen/shipments.ts'
import { fromRest } from '../../api/restShape.ts'
import { ShipmentSchema, Status } from '../../gen/lifeholder/shipments/v1/shipments_pb.ts'
import { fakeEventSourceFactory } from '../../test/fakeEventSource.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { mailHandlers } from '../inbox/mailTestData.ts'
import {
  isActive,
  parcelGroup,
  shopLabel,
  shortNumber,
  showsNoNews,
  statusStep,
} from './queries.ts'

type Shipment = components['schemas']['Shipment']
const asShipment = (s: Shipment) => fromRest(ShipmentSchema, s)

setupMswServer()
// The mail tabs show the parcels on the way beside the mail.
beforeEach(() => server.use(...mailHandlers()))

function parcel(over: Partial<Shipment>): Shipment {
  return {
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
    ...over,
  }
}

const carriers = () =>
  http.get('*/api/shipments/carriers', () =>
    HttpResponse.json([
      { id: 'dhl', name: 'DHL', api_tracking: true },
      { id: 'hermes', name: 'Hermes', api_tracking: false },
    ]),
  )

describe('Inbox and the parcels', () => {
  // The parcels left the inbox for «Гарантии и возвраты» (PLAN §2.2: «inbox без посылок»): the
  // mail tab lists the mail only; its lists are one filter, the hub counts the mail to sort.
  it('keeps the parcels off the mail tab and counts the mail to sort', async () => {
    server.use(
      http.get('*/api/mail/summary', () =>
        HttpResponse.json({ triage: 2, receipts: 0, orders: 0, offers: 0, invoices: 0 }),
      ),
    )
    renderApp({ path: '/inbox' })
    const views = await screen.findByRole('radiogroup', { name: 'Какие письма' })
    expect(
      within(views)
        .getAllByRole('radio')
        .map((r) => r.closest('label')?.textContent?.replace(/\d+$/, '')),
    ).toEqual(['Разобрать', 'Все', 'Чеки', 'Заказы', 'Скидки', 'Счета'])
    expect(await screen.findByTestId('hub-count-inbox')).toHaveTextContent('2')
    expect(screen.queryByTestId('parcels-in-transit')).toBeNull()
  })

  it('takes the old parcel addresses to «Гарантии и возвраты»', async () => {
    server.use(http.get('*/api/shipments', () => HttpResponse.json({ items: [], total: 0 })))
    const { router } = renderApp({ path: '/inbox?tab=shipments' })
    await waitFor(() => expect(router.state.location.pathname).toBe('/obligations/warranty'))
    expect(router.state.location.search).toContain('view=parcels')
    expect(await screen.findByTestId('shipments-empty')).toBeInTheDocument()
  })
})

describe('Parcels on «Гарантии и возвраты»', () => {
  it('lists every parcel on the way, also one older than the latest page', async () => {
    const asked: string[] = []
    server.use(
      http.get('*/api/shipments', ({ request }) => {
        const active = new URL(request.url).searchParams.get('active')
        asked.push(active ?? 'none')
        if (active === 'true') {
          return HttpResponse.json({
            items: [parcel({ id: 'old', status: 'in_transit', label: 'Alter Karton' })],
            total: 1,
          })
        }
        return HttpResponse.json({
          items: [
            parcel({ id: 'd1', status: 'delivered', label: 'Buch' }),
            parcel({ id: 'x1', status: 'expired', label: 'Funkstille', days_since_news: 600 }),
            parcel({ id: 'r1', status: 'returned', label: 'Zurück' }),
          ],
          total: 474,
        })
      }),
    )
    renderApp({ path: '/obligations/warranty?view=parcels' })
    const list = await screen.findByTestId('shipments-list')
    await within(list).findByText(/Alter Karton/)
    const group = (id: string) => list.querySelector(`tbody[data-group="${id}"]`) as HTMLElement
    expect(group('active')).toHaveTextContent('В пути')
    expect(group('active')).toHaveTextContent('Alter Karton')
    expect(group('delivered')).toHaveTextContent('Buch')
    expect(group('delivered')).not.toHaveTextContent('Funkstille')
    expect(group('closed')).toHaveTextContent('Funkstille')
    expect(group('closed')).toHaveTextContent('Zurück')
    expect(group('closed')).toHaveTextContent('Возвращены или без новостей')
    // The latest page is asked for without an «active» filter at all.
    expect(asked).toContain('true')
    expect(asked).toContain('none')
    expect(asked).not.toContain('false')
  })

  it('asks in the page’s scope, says how many are shown of all and loads the next page', async () => {
    const asked: URLSearchParams[] = []
    server.use(
      http.get('*/api/shipments', ({ request }) => {
        const q = new URL(request.url).searchParams
        asked.push(q)
        if (q.get('active') === 'true') return HttpResponse.json({ items: [], total: 0 })
        if (q.get('cursor') === 'c2')
          return HttpResponse.json({
            items: [parcel({ id: 'd2', status: 'delivered', label: 'Lampe' })],
            total: 2,
          })
        return HttpResponse.json({
          items: [parcel({ id: 'd1', status: 'delivered', label: 'Buch' })],
          total: 2,
          next_cursor: 'c2',
        })
      }),
    )
    const { user } = renderApp({ path: '/obligations/warranty?view=parcels&scope=mine' })
    const list = await screen.findByTestId('shipments-list')
    await within(list).findByText(/Buch/)
    expect(asked.every((q) => q.get('scope') === 'mine')).toBe(true)
    expect(asked.find((q) => q.get('active') === null)?.get('limit')).toBe('100')
    const more = screen.getByTestId('shipments-more')
    expect(more).toHaveTextContent('Показаны последние 1 из 2.')
    await user.click(within(more).getByRole('button', { name: 'Показать ещё' }))
    await within(list).findByText(/Lampe/)
    expect(screen.queryByTestId('shipments-more')).not.toBeInTheDocument()
  })

  it('shows a parcel with its facts, its history and the link to its own carrier', async () => {
    server.use(
      carriers(),
      http.get('*/api/shipments', () =>
        HttpResponse.json({
          items: [parcel({}), parcel({ id: 's2', status: 'delivered', label: 'Buch' })],
        }),
      ),
      http.get('*/api/shipments/s1', () =>
        HttpResponse.json({
          ...parcel({}),
          events: [
            {
              at: '2026-11-20T08:00:00Z',
              status: 'out_for_delivery',
              description: 'Zustellfahrzeug',
              location: 'Berlin',
            },
          ],
        }),
      ),
    )
    const { user } = renderApp({ path: '/obligations/warranty?open=shipment:s1' })
    const drawer = await screen.findByTestId('parcel-drawer')
    await waitFor(() => expect(drawer).toHaveTextContent('Amazon · 302-1'))
    expect(drawer).toHaveTextContent('через API перевозчика')
    const link = within(drawer).getByTestId('shipment-carrier-link')
    expect(link).toHaveAttribute('href', parcel({}).tracking_url)
    expect(link).toHaveAttribute('rel', 'noopener noreferrer')
    await user.click(within(drawer).getByRole('tab', { name: /История/ }))
    expect(await within(drawer).findByTestId('shipment-history')).toHaveTextContent('Berlin')
  })

  it('files a parcel without news under the done ones and says how long it has been quiet', async () => {
    const expired = parcel({
      status: 'expired',
      closed_reason: 'stale',
      days_since_news: 15,
      api_tracking: false,
    })
    server.use(
      http.get('*/api/shipments', () =>
        HttpResponse.json({
          items: [expired, parcel({ id: 's2', status: 'in_transit', days_since_news: 6 })],
        }),
      ),
      http.get('*/api/shipments/s1', () => HttpResponse.json({ ...expired, events: [] })),
    )
    renderApp({ path: '/obligations/warranty?open=shipment:s1' })
    const list = await screen.findByTestId('shipments-list')
    await within(list).findAllByTestId('shipment-row')
    expect(list).toHaveTextContent('нет новостей 15 дней')
    expect(list).toHaveTextContent('нет новостей 6 дней')
    const drawer = await screen.findByTestId('parcel-drawer')
    await waitFor(() => expect(drawer).toHaveTextContent('нет новостей 15 дней'))
    expect(drawer).toHaveTextContent('вероятно, уже доставлена')
    expect(within(drawer).queryByRole('button', { name: 'Обновить сейчас' })).toBeNull()
  })

  it('adds a parcel with the detected carrier and opens it', async () => {
    let posted: unknown = null
    server.use(
      carriers(),
      http.get('*/api/shipments', () => HttpResponse.json({ items: [] })),
      http.get('*/api/shipments/detect', ({ request }) =>
        HttpResponse.json({
          number: new URL(request.url).searchParams.get('number'),
          valid: true,
          carriers: ['hermes', 'dpd'],
        }),
      ),
      http.post('*/api/shipments', async ({ request }) => {
        posted = await request.json()
        return HttpResponse.json(parcel({ id: 's9', carrier: 'hermes', carrier_name: 'Hermes' }), {
          status: 201,
        })
      }),
      http.get('*/api/shipments/s9', () =>
        HttpResponse.json({ ...parcel({ id: 's9' }), events: [] }),
      ),
    )
    const { user, router } = renderApp({ path: '/obligations/warranty?view=parcels' })
    await user.click(await screen.findByTestId('shipment-add-open'))
    const form = await screen.findByTestId('shipment-add')
    await user.type(within(form).getByLabelText(/^Трек-номер/), '0123 4567 8901 23')
    expect(await within(form).findByText('Похоже на: Hermes, dpd')).toBeInTheDocument()
    await user.type(within(form).getByLabelText(/^Что внутри/), 'Jacke')
    await user.click(within(form).getByRole('button', { name: 'Добавить' }))
    await waitFor(() =>
      expect(posted).toEqual({
        tracking_number: '01234567890123',
        label: 'Jacke',
        visibility: 'private',
      }),
    )
    await waitFor(() => expect(router.state.location.search).toContain('open=shipment%3As9'))
  })

  it('explains a rejected number in the UI language', async () => {
    server.use(
      http.get('*/api/shipments', () => HttpResponse.json({ items: [] })),
      http.post('*/api/shipments', () =>
        HttpResponse.json(
          {
            type: 'about:blank',
            title: 'Unprocessable',
            status: 422,
            code: 'bad_tracking_number',
            detail: 'not a tracking number',
          },
          { status: 422 },
        ),
      ),
    )
    const { user } = renderApp({ path: '/obligations/warranty?view=parcels&add=1' })
    const form = await screen.findByTestId('shipment-add')
    await user.type(within(form).getByLabelText(/^Трек-номер/), 'ABCDEFG')
    await user.click(within(form).getByRole('button', { name: 'Добавить' }))
    expect(await within(form).findByRole('alert')).toHaveTextContent('это не похоже на трек-номер')
  })

  it("offers no changes on the spouse's shared parcel", async () => {
    const shared = parcel({ is_mine: false, visibility: 'household' })
    server.use(
      http.get('*/api/shipments', () => HttpResponse.json({ items: [shared] })),
      http.get('*/api/shipments/s1', () => HttpResponse.json({ ...shared, events: [] })),
    )
    renderApp({ path: '/obligations/warranty?open=shipment:s1' })
    expect(await screen.findByTestId('shipment-not-mine')).toBeInTheDocument()
    expect(screen.queryByTestId('shipment-refresh')).not.toBeInTheDocument()
    expect(screen.queryByTestId('shipment-share')).not.toBeInTheDocument()
  })

  it('refreshes and shares an own parcel, and refetches on shipment events', async () => {
    let current = parcel({})
    const calls: string[] = []
    server.use(
      http.get('*/api/shipments', () => HttpResponse.json({ items: [current] })),
      http.get('*/api/shipments/s1', () => HttpResponse.json({ ...current, events: [] })),
      http.post('*/api/shipments/s1/refresh', () => {
        calls.push('refresh')
        return HttpResponse.json(current, { status: 202 })
      }),
      http.patch('*/api/shipments/s1', async ({ request }) => {
        const body = (await request.json()) as { visibility: 'private' | 'household' }
        calls.push(`patch:${body.visibility}`)
        current = { ...current, visibility: body.visibility }
        return HttpResponse.json(current)
      }),
    )
    const { factory, instances } = fakeEventSourceFactory()
    const { user } = renderApp({
      path: '/obligations/warranty?open=shipment:s1',
      createEventSource: factory,
    })
    await user.click(await screen.findByTestId('shipment-refresh'))
    await user.click(screen.getByTestId('shipment-share'))
    await waitFor(() =>
      expect(screen.getByTestId('shipment-share')).toHaveTextContent('Сделать личной'),
    )
    expect(calls).toEqual(['refresh', 'patch:household'])

    current = { ...current, status: 'delivered' }
    act(() => {
      instances[0]?.open()
      instances[0]?.emit(
        'notice',
        { kind: 'shipment.delivered', subject_kind: 'shipment', subject_id: 's1' },
        'e1',
      )
    })
    await waitFor(() => expect(screen.getByTestId('parcel-drawer')).toHaveTextContent('доставлено'))
  })
})

describe('shipment helpers', () => {
  it('maps statuses to the five artboard steps and shortens long numbers', () => {
    expect(statusStep(Status.PENDING)).toBe(1)
    expect(statusStep(Status.OUT_FOR_DELIVERY)).toBe(4)
    expect(statusStep(Status.DELIVERED)).toBe(5)
    expect(statusStep(Status.EXPIRED)).toBe(3)
    expect(isActive(Status.EXPIRED)).toBe(false)
    expect(showsNoNews(asShipment(parcel({ days_since_news: 4 })))).toBe(false)
    expect(showsNoNews(asShipment(parcel({ days_since_news: 5 })))).toBe(true)
    expect(showsNoNews(asShipment(parcel({ status: 'delivered', days_since_news: 40 })))).toBe(
      false,
    )
    expect(shortNumber('00340434161094000781')).toBe('00340434…0781')
    expect(shortNumber('1Z999AA1012345')).toBe('1Z999AA1012345')
  })

  it('files parcels on the way, delivered and closed apart', () => {
    const g = (status: Shipment['status']) => parcelGroup(asShipment(parcel({ status })))
    expect(g('in_transit')).toBe('active')
    expect(g('pending')).toBe('active')
    expect(g('delivered')).toBe('delivered')
    expect(g('expired')).toBe('closed')
    expect(g('returned')).toBe('closed')
  })

  it('turns a shop key back into a name and leaves names alone', () => {
    expect(shopLabel('example_management_gmbh')).toBe('Example Management GmbH')
    expect(shopLabel('Amazon')).toBe('Amazon')
    expect(shopLabel('mediamarkt')).toBe('Mediamarkt')
  })
})
