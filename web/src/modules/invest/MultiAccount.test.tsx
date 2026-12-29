import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import type { components } from '../../api/gen/invest.ts'
import { PositionSchema } from '../../gen/lifeholder/invest/v1/invest_pb.ts'
import { openButton } from '../../test/lists.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { fromRest } from '../../test/rest.ts'
import { combinePositions } from './PositionsView.tsx'

setupMswServer()

// The REST shapes of api/invest.yaml: the page reads lifeholder.invest.v1, which the test transport
// answers from these MSW handlers (test/restBacked.ts).
type S = components['schemas']
type Account = S['Account']
type BrokerEvent = S['BrokerEvent']
type IBKRConnection = S['IBKRConnection']
type Instrument = S['Instrument']
type OpenLot = S['OpenLot']
type Position = S['Position']
type Summary = S['Summary']
type Transfer = S['Transfer']
type TransferLot = S['TransferLot']

const YEAR = new Date().getFullYear()

const sap: Instrument = {
  id: 'i1',
  isin: 'DE0007164600',
  name: 'SAP SE',
  kind: 'stock',
  fund_category: null,
  teilfreistellung: '0',
  confirmed: true,
  is_mine: true,
}

const account = (id: string, ref: string, label = `IBKR ${ref}`): Account => ({
  id,
  owner_id: 'u1',
  is_mine: true,
  visibility: 'private',
  broker: 'ibkr',
  account_ref: ref,
  label,
  domestic: false,
  base_currency: 'EUR',
  created_at: '2026-01-01T08:00:00Z',
})

const lot = (over: Partial<OpenLot> = {}): OpenLot => ({
  event_id: 'e-buy',
  kind: 'buy',
  acquired_on: '2024-02-01',
  quantity: '4',
  cost_eur: '360.00',
  cost_source: 'trade',
  holding_days: 1000,
  note: '',
  internal: false,
  ...over,
})

const position = (over: Partial<Position> = {}): Position => ({
  id: 'p1',
  account_id: 'a1',
  broker: 'ibkr',
  account_label: 'IBKR U1000001',
  is_mine: true,
  visibility: 'private',
  instrument: sap,
  quantity: '4',
  cost_eur: '360.00',
  unknown_cost_quantity: '0',
  value_eur: '408.00',
  price_eur: '102',
  price_as_of: '2026-11-19',
  price_source: 'mark',
  lots: [lot()],
  lot_notices: [],
  ...over,
})

// U1000001 kept 4 SAP; 5 sit in U2000002 after a move between the two accounts (6 moved, 1 sold).
const positions: Position[] = [
  position(),
  position({
    id: 'p2',
    account_id: 'a2',
    account_label: 'IBKR U2000002',
    quantity: '5',
    cost_eur: '450.00',
    value_eur: '510.00',
    lots: [
      lot({
        event_id: 'e-in',
        kind: 'transfer_in',
        quantity: '5',
        cost_eur: '450.00',
        cost_source: 'broker',
        received_on: '2026-03-04',
        internal: true,
        source_event_id: 'e-src',
      }),
    ],
  }),
  position({
    id: 'p3',
    account_id: 'a2',
    account_label: 'IBKR U2000002',
    instrument: { ...sap, id: 'i2', isin: 'US5949181045', name: 'Microsoft' },
    quantity: '5',
    cost_eur: '1350.00',
    value_eur: '1800.00',
    lots: [],
  }),
]

const summary: Summary = {
  year: YEAR,
  value_eur: '2718.00',
  year_end: false,
  positions: 3,
  by_broker: [{ broker: 'ibkr', value_eur: '2718.00' }],
  by_account: [
    { account: account('a1', 'U1000001'), value_eur: '408.00', positions: 1 },
    { account: account('a2', 'U2000002'), value_eur: '2310.00', positions: 2 },
  ],
  valued_at_cost: 0,
  dividends_eur: '0.00',
  foreign_tax_paid: '0.00',
  foreign_tax_creditable: '0.00',
  realized_eur: '19.00',
  stock_losses: [],
  exemption_ordered: '0.00',
  exemption_used: '0.00',
  exemption_allowance: '1000.00',
  foreign_funds: 0,
  vorabpauschale: [],
  warnings: [],
}

const event = (over: Partial<BrokerEvent>): BrokerEvent => ({
  id: 'e-in',
  account_id: 'a2',
  is_mine: true,
  visibility: 'private',
  kind: 'transfer_in',
  trade_date: '2026-03-04',
  instrument: sap,
  quantity: '6',
  currency: 'EUR',
  amount: '540.00',
  amount_eur: '540.00',
  fee_eur: '0.00',
  tax_eur: '0.00',
  source: 'ibkr_flex',
  description: 'Units received without a trade (reconciled with IBKR open positions)',
  lots_summary: {
    count: 1,
    cost_eur: '540.00',
    unknown_quantity: '0',
    first_acquired_on: '2024-02-01',
    last_acquired_on: '2024-02-01',
  },
  internal_transfer: {
    counterpart_event_id: 'e-out',
    counterpart_account_id: 'a1',
    counterpart_label: 'IBKR U1000001',
  },
  ...over,
})

const internalTransfer: Transfer = {
  event: event({}),
  lots: [
    {
      id: 'l1',
      acquired_on: '2024-02-01',
      quantity: '6',
      cost_known: true,
      currency: 'EUR',
      price: null,
      total: null,
      fees: '0.00',
      fx_rate: '1',
      cost_eur: '540.00',
      note: '',
      inherited: true,
      origin_source: 'broker',
    },
  ],
  editable: false,
  manual: false,
  currencies: ['EUR'],
  internal: true,
}

function serve(opts: { events?: BrokerEvent[]; transfers?: Record<string, Transfer> } = {}) {
  const eventQueries: URL[] = []
  const opened: string[] = []
  const ibkr: IBKRConnection = { connected: false, schedule: '06:05' }
  server.use(
    http.get('*/api/invest/summary', () => HttpResponse.json(summary)),
    http.get('*/api/invest/positions', () => HttpResponse.json({ items: positions })),
    http.get('*/api/invest/ibkr', () => HttpResponse.json(ibkr)),
    http.get('*/api/invest/accounts', () =>
      HttpResponse.json({
        items: [account('a1', 'U1000001'), account('a2', 'U2000002')],
      }),
    ),
    http.get('*/api/invest/imports', () => HttpResponse.json({ items: [] })),
    http.get('*/api/invest/events', ({ request }) => {
      eventQueries.push(new URL(request.url))
      return HttpResponse.json({ items: opts.events ?? [] })
    }),
    http.get('*/api/invest/transfers/:id', ({ params }) => {
      opened.push(String(params.id))
      return HttpResponse.json(opts.transfers?.[String(params.id)] ?? internalTransfer)
    }),
  )
  return { eventQueries, opened }
}

describe('several IBKR accounts', () => {
  it('sums positions across accounts exactly', () => {
    const rows = combinePositions(positions.map((x) => fromRest(PositionSchema, x)))
    expect(rows).toHaveLength(2)
    const sapRow = rows.find((r) => r.p.instrument?.isin === 'DE0007164600')
    expect(sapRow?.accounts).toBe(2)
    expect(sapRow?.p.quantity).toBe('9')
    expect(sapRow?.p.valueEur?.amount).toBe('918.00')
    expect(sapRow?.p.costEur?.amount).toBe('810.00')
    expect(sapRow?.p.lots).toHaveLength(2)
  })

  it('filters and groups positions by account, totals per account in the KPIs', async () => {
    serve()
    const { user } = renderApp({ path: '/invest' })
    expect(await screen.findAllByTestId('position-row')).toHaveLength(3)
    expect(screen.getByTestId('kpi-value-split')).toHaveTextContent('IBKR U1000001')
    expect(screen.getByTestId('kpi-value-split')).toHaveTextContent('IBKR U2000002')
    const accounts = screen.getAllByTestId('position-account')
    expect(accounts[0]).toHaveTextContent('IBKR U1000001')
    expect(accounts[1]).toHaveTextContent('IBKR U2000002')

    const account = screen.getByTestId('positions-account')
    await user.click(within(account).getByRole('button'))
    await user.click(await screen.findByRole('option', { name: 'IBKR U2000002' }))
    await waitFor(() => expect(screen.getAllByTestId('position-row')).toHaveLength(2))
    expect(screen.queryByTestId('positions-group')).not.toBeInTheDocument()

    await user.click(within(account).getByRole('button'))
    await user.click(await screen.findByRole('option', { name: 'Все счета' }))
    await user.click(within(await screen.findByTestId('positions-group')).getByText('вместе'))
    await waitFor(() => expect(screen.getAllByTestId('position-row')).toHaveLength(2))
    const rows = screen.getAllByTestId('position-row')
    expect(rows).toHaveLength(2)
    expect(rows[0]).toHaveTextContent('на счетах: 2')
    expect(rows[0]).toHaveTextContent('9')
  })

  it('shows units moved between the accounts with their purchase, no missing-price warning', async () => {
    const { opened } = serve()
    const { user } = renderApp({ path: '/invest' })
    const row = (await screen.findAllByTestId('position-row'))[1] as HTMLElement
    expect(within(row).queryByTestId('position-transfer-chip')).not.toBeInTheDocument()
    expect(row).not.toHaveTextContent('цена покупки не указана')
    await user.click(openButton(row))
    const lotRow = await screen.findByTestId('lot-row')
    expect(within(lotRow).getByTestId('lot-internal')).toHaveTextContent(
      'перевод между вашими счетами IBKR',
    )
    expect(within(lotRow).queryByTestId('lot-edit')).not.toBeInTheDocument()
    // The purchase behind it is entered on the sending account.
    await user.click(within(lotRow).getByTestId('lot-edit-source'))
    await waitFor(() => expect(opened).toEqual(['e-src']))
  })

  it('marks an internal transfer in the events, filters by account and opens it read-only', async () => {
    const { eventQueries } = serve({
      events: [
        event({}),
        event({
          id: 'e-out',
          account_id: 'a1',
          kind: 'transfer_out',
          amount: '0.00',
          amount_eur: '0.00',
          lots_summary: null,
          internal_transfer: {
            counterpart_event_id: 'e-in',
            counterpart_account_id: 'a2',
            counterpart_label: 'IBKR U2000002',
          },
        }),
        event({
          id: 'e-ext',
          internal_transfer: null,
          lots_summary: null,
          quantity: '5',
        }),
      ],
    })
    const { user } = renderApp({ path: '/invest?view=events' })
    const rows = await screen.findAllByTestId('event-row')
    expect(rows).toHaveLength(3)
    const [inRow, outRow, extRow] = rows as [HTMLElement, HTMLElement, HTMLElement]
    expect(within(inRow).getByTestId('transfer-chip')).toHaveTextContent(
      'Перевод между вашими счетами IBKR',
    )
    expect(within(outRow).getByTestId('transfer-chip')).toHaveTextContent(
      'Перевод между вашими счетами IBKR',
    )
    expect(within(extRow).getByTestId('transfer-chip')).toHaveTextContent(
      'Перевод · цена покупки не указана',
    )
    expect(inRow).not.toHaveTextContent('цена покупки не указана')

    await user.click(within(await screen.findByTestId('events-account')).getByRole('button'))
    await user.click(await screen.findByRole('option', { name: 'IBKR U2000002' }))
    await waitFor(() => expect(eventQueries.at(-1)?.searchParams.get('account_id')).toBe('a2'))

    const fresh = (await screen.findAllByTestId('event-row'))[0] as HTMLElement
    await user.click(within(fresh).getByTestId('transfer-open'))
    const drawer = await screen.findByTestId('transfer-drawer')
    expect(await within(drawer).findByTestId('transfer-internal')).toHaveTextContent(
      'пришло со счёта IBKR U1000001',
    )
    expect(within(drawer).getByTestId('transfer-inherited-lot')).toHaveTextContent('01.02.2024')
    expect(within(drawer).queryByTestId('transfer-save')).not.toBeInTheDocument()
    expect(within(drawer).queryByTestId('lot')).not.toBeInTheDocument()
    expect(drawer).not.toHaveTextContent('Покупки меняет только владелец счёта')
  })

  it('says when a transfer out of the share plan was inferred from IBKR', async () => {
    serve({
      events: [
        event({
          id: 'e-plan-out',
          account_id: 'a1',
          kind: 'transfer_out',
          amount: '0.00',
          amount_eur: '0.00',
          lots_summary: null,
          internal_transfer: null,
          inferred_transfer: true,
        }),
        event({ id: 'e-other', internal_transfer: null }),
      ],
    })
    renderApp({ path: '/invest?view=events' })
    const rows = await screen.findAllByTestId('event-row')
    expect(within(rows[0] as HTMLElement).getByTestId('transfer-inferred')).toHaveTextContent(
      'перевод в IBKR определён по данным IBKR — загрузите подтверждение перевода',
    )
    expect(
      within(rows[1] as HTMLElement).queryByTestId('transfer-inferred'),
    ).not.toBeInTheDocument()
  })

  it("offers to drop the owner's own lots on a transfer from the share plan", async () => {
    const planTransfer: Transfer = {
      ...internalTransfer,
      event: event({
        id: 'e-plan',
        internal_transfer: {
          counterpart_event_id: 'e-eqp',
          counterpart_account_id: 'a3',
          counterpart_label: 'EquatePlus',
        },
      }),
      lots: [{ ...(internalTransfer.lots[0] as TransferLot), inherited: false }],
      from_plan: true,
    }
    const deleted: string[] = []
    serve({
      events: [planTransfer.event],
      transfers: { 'e-plan': planTransfer },
    })
    server.use(
      http.delete('*/api/invest/transfers/:id/lots', ({ params }) => {
        deleted.push(String(params.id))
        return HttpResponse.json({ transfer_deleted: false })
      }),
    )
    const { user } = renderApp({ path: '/invest?view=events' })
    const row = (await screen.findAllByTestId('event-row'))[0] as HTMLElement
    await user.click(within(row).getByTestId('transfer-open'))
    const drawer = await screen.findByTestId('transfer-drawer')
    expect(await within(drawer).findByTestId('transfer-internal')).toHaveTextContent(
      'перекрывают даты и цены вестинга',
    )
    expect(within(drawer).queryByTestId('transfer-save')).not.toBeInTheDocument()
    await user.click(within(drawer).getByTestId('plan-own-delete'))
    await user.click(within(drawer).getByTestId('plan-own-delete-confirm'))
    await waitFor(() => expect(deleted).toEqual(['e-plan']))
  })

  it('keeps a plain internal transfer without the plan action', async () => {
    serve({ events: [event({})] })
    const { user } = renderApp({ path: '/invest?view=events' })
    const row = (await screen.findAllByTestId('event-row'))[0] as HTMLElement
    await user.click(within(row).getByTestId('transfer-open'))
    const drawer = await screen.findByTestId('transfer-drawer')
    expect(await within(drawer).findByTestId('transfer-internal')).toHaveTextContent(
      'Покупки меняются на исходном счёте',
    )
    expect(within(drawer).queryByTestId('plan-own-delete')).not.toBeInTheDocument()
  })
})
