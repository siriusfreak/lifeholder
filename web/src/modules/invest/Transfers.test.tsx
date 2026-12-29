import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import type { components } from '../../api/gen/invest.ts'
import { LotSuggestionSchema } from '../../gen/lifeholder/invest/v1/invest_pb.ts'
import { openButton } from '../../test/lists.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { fromRest } from '../../test/rest.ts'
import { formatQty, holdingParts, parseQty } from './queries.ts'
import { draftOfSuggestion, emptyLot, mergeSuggestions, toInput } from './TransferDrawer.tsx'

setupMswServer()

// The REST shapes of api/invest.yaml: the page reads lifeholder.invest.v1, which the test transport
// answers from these MSW handlers (test/restBacked.ts).
type S = components['schemas']
type BrokerEvent = S['BrokerEvent']
type Instrument = S['Instrument']
type Position = S['Position']
type Summary = S['Summary']
type Transfer = S['Transfer']

const YEAR = new Date().getFullYear()

const inst: Instrument = {
  id: 'i9',
  isin: 'XX0000000002',
  name: 'ACME Group',
  kind: 'stock',
  fund_category: null,
  teilfreistellung: '0',
  confirmed: true,
  is_mine: true,
}

const summary: Summary = {
  year: YEAR,
  value_eur: '0.00',
  year_end: false,
  positions: 3,
  by_broker: [],
  by_account: [],
  valued_at_cost: 0,
  dividends_eur: '0.00',
  foreign_tax_paid: '0.00',
  foreign_tax_creditable: '0.00',
  realized_eur: '0.00',
  stock_losses: [],
  exemption_ordered: '0.00',
  exemption_used: '0.00',
  exemption_allowance: '1000.00',
  foreign_funds: 0,
  vorabpauschale: [],
  warnings: [],
}

const transferEvent = (over: Partial<BrokerEvent> = {}): BrokerEvent => ({
  id: 'e1',
  account_id: 'a1',
  is_mine: true,
  visibility: 'private',
  kind: 'transfer_in',
  trade_date: '2026-09-22',
  instrument: inst,
  quantity: '1230',
  currency: 'USD',
  amount: '20000.00',
  amount_eur: '18000.00',
  fee_eur: '0.00',
  tax_eur: '0.00',
  source: 'ibkr_flex',
  description: 'Units received without a trade (reconciled with IBKR open positions)',
  lots_summary: null,
  ...over,
})

const transfer = (over: Partial<Transfer> = {}): Transfer => ({
  event: transferEvent(),
  lots: [],
  editable: true,
  manual: false,
  currencies: ['EUR', 'USD'],
  internal: false,
  ...over,
})

function serve(opts: { events?: BrokerEvent[]; positions?: Position[]; transfer?: Transfer }) {
  server.use(
    http.get('*/api/invest/summary', () => HttpResponse.json(summary)),
    http.get('*/api/invest/positions', () => HttpResponse.json({ items: opts.positions ?? [] })),
    http.get('*/api/invest/ibkr', () => HttpResponse.json({ connected: false, schedule: '06:05' })),
    http.get('*/api/invest/accounts', () =>
      HttpResponse.json({
        items: [
          {
            id: 'a1',
            owner_id: 'u1',
            is_mine: true,
            visibility: 'private',
            broker: 'other',
            account_ref: '',
            label: 'Depot comdirect',
            domestic: true,
            base_currency: 'EUR',
            created_at: '2025-01-01T08:00:00Z',
          },
        ],
      }),
    ),
    http.get('*/api/invest/imports', () => HttpResponse.json({ items: [] })),
    http.get('*/api/invest/events', () => HttpResponse.json({ items: opts.events ?? [] })),
    http.get('*/api/invest/transfers/:id', () => HttpResponse.json(opts.transfer ?? transfer())),
  )
}

describe('exact quantities', () => {
  it('parses and formats 8 decimals without floats', () => {
    expect(parseQty('10,3928')).toBe(1039280000n)
    expect(parseQty('0.00000001')).toBe(1n)
    expect(parseQty('1.000000001')).toBeNull()
    expect(parseQty('-1')).toBeNull()
    expect(formatQty(1039280000n)).toBe('10.3928')
    expect(formatQty(123000000000n)).toBe('1230')
    expect(holdingParts(2557)).toEqual({ years: 7, months: 0 })
    expect(holdingParts(400)).toEqual({ years: 1, months: 1 })
  })

  it('builds a lot input only when the lot is complete', () => {
    const base = emptyLot({ acquiredOn: '2021-04-01', quantity: '10', amount: '15,5' })
    expect(toInput(base, '2026-09-22')).toEqual({
      acquiredOn: '2021-04-01',
      quantity: '10',
      currency: 'EUR',
      price: '15.5',
    })
    expect(toInput({ ...base, acquiredOn: '2026-10-01' }, '2026-09-22')).toBeNull()
    expect(toInput({ ...base, quantity: '0' }, '2026-09-22')).toBeNull()
    expect(toInput({ ...base, amount: '-1' }, '2026-09-22')).toBeNull()
    expect(toInput({ ...base, currency: 'USD' }, '2026-09-22')).toBeNull()
    expect(toInput({ ...base, currency: 'USD', fx: '0,92' }, '2026-09-22')).toMatchObject({
      currency: 'USD',
      fxRate: '0.92',
    })
    expect(
      toInput({ ...base, currency: 'USD', fxMode: 'eur', costEur: '140' }, '2026-09-22'),
    ).toMatchObject({ costEur: '140' })
    expect(toInput({ ...base, mode: 'unknown' }, '2026-09-22')).toEqual({
      acquiredOn: '2021-04-01',
      quantity: '10',
      unknownCost: true,
    })
  })
})

describe('incoming transfers', () => {
  it('shows the chip states of a transfer in the events', async () => {
    serve({
      events: [
        transferEvent(),
        transferEvent({
          id: 'e2',
          lots_summary: {
            count: 2,
            cost_eur: '9000.00',
            unknown_quantity: '0',
            first_acquired_on: '2021-04-01',
            last_acquired_on: '2022-05-02',
          },
        }),
        transferEvent({
          id: 'e3',
          is_mine: false,
          lots_summary: {
            count: 1,
            cost_eur: '10.00',
            unknown_quantity: '0.3928',
            first_acquired_on: '2023-01-02',
            last_acquired_on: '2023-01-02',
          },
        }),
      ],
    })
    renderApp({ path: '/invest?view=events' })
    const rows = await screen.findAllByTestId('event-row')
    expect(within(rows[0] as HTMLElement).getByTestId('transfer-chip')).toHaveTextContent(
      'Перевод · цена покупки не указана',
    )
    expect(within(rows[0] as HTMLElement).getByTestId('transfer-open')).toHaveTextContent(
      'Указать покупку',
    )
    expect(within(rows[1] as HTMLElement).getByTestId('transfer-chip')).toHaveTextContent(
      'Перевод · покупок: 2, 01.04.2021 – 02.05.2022',
    )
    expect(within(rows[1] as HTMLElement).getByTestId('transfer-open')).toHaveTextContent(
      'Изменить покупки',
    )
    expect(within(rows[2] as HTMLElement).getByTestId('transfer-chip')).toHaveTextContent(
      /куплено 02\.01\.2023 · без цены: 0,3928/,
    )
    expect(within(rows[2] as HTMLElement).getByTestId('transfer-open')).toHaveTextContent('Покупки')
  })

  it('enters purchases with a live sum check and saves them', async () => {
    serve({ events: [transferEvent()] })
    let put: unknown
    server.use(
      http.put('*/api/invest/transfers/:id/lots', async ({ request, params }) => {
        put = { id: params.id, ...((await request.json()) as object) }
        return HttpResponse.json(transfer())
      }),
    )
    const { user } = renderApp({ path: '/invest?view=events' })
    await user.click(await screen.findByTestId('transfer-open'))
    const drawer = await screen.findByTestId('transfer-drawer')
    await within(drawer).findByTestId('transfer-form')
    expect(within(drawer).getByTestId('transfer-received')).toHaveTextContent(
      /22\.09\.2026 · 1\s230 шт\./,
    )
    expect(within(drawer).getByTestId('transfer-broker-cost')).toHaveTextContent(/18\s000,00\s€/)
    const save = within(drawer).getByTestId('transfer-save')
    expect(save).toBeDisabled()

    const lot = within(drawer).getByTestId('lot')
    fireEvent.change(within(lot).getByTestId('lot-date'), { target: { value: '2021-04-01' } })
    await user.type(within(lot).getByTestId('lot-quantity'), '1000')
    await user.click(within(lot).getByTestId('lot-mode-total'))
    await user.type(within(lot).getByTestId('lot-amount'), '9000')
    await user.selectOptions(within(lot).getByTestId('lot-currency'), 'USD')
    await user.type(within(lot).getByTestId('lot-fx'), '0,9')
    await user.type(within(lot).getByTestId('lot-fees'), '10')
    await user.type(within(lot).getByTestId('lot-note'), 'Altdepot')
    expect(within(lot).getByTestId('lot-eur')).toHaveTextContent(/8\s109,00\s€/)
    expect(within(drawer).getByTestId('lots-sum')).toHaveTextContent(
      /Σ 1\s000 из 1\s230 шт\.: не хватает 230/,
    )
    expect(save).toBeDisabled()

    // The remainder as an explicit "unknown cost" lot.
    await user.click(within(drawer).getByTestId('lots-remainder'))
    const lots = within(drawer).getAllByTestId('lot')
    expect(lots).toHaveLength(2)
    expect(within(lots[1] as HTMLElement).getByTestId('lot-unknown-hint')).toHaveTextContent(
      'Anschaffungskosten fehlen',
    )
    expect(within(drawer).getByTestId('lots-sum')).toHaveTextContent('сходится')
    fireEvent.change(within(lots[1] as HTMLElement).getByTestId('lot-date'), {
      target: { value: '2022-05-02' },
    })
    await waitFor(() => expect(save).toBeEnabled())
    await user.click(save)
    await waitFor(() =>
      expect(put).toEqual({
        id: 'e1',
        lots: [
          {
            acquired_on: '2021-04-01',
            quantity: '1000',
            currency: 'USD',
            total: '9000',
            fees: '10',
            fx_rate: '0.9',
            note: 'Altdepot',
          },
          { acquired_on: '2022-05-02', quantity: '230', unknown_cost: true },
        ],
      }),
    )
    await waitFor(() => expect(screen.queryByTestId('transfer-drawer')).toBeNull())
  })

  it('suggests RSU lots from payslips and saves them with their payslip', async () => {
    const ev = transferEvent({ quantity: '1030' })
    serve({ events: [ev], transfer: transfer({ event: ev }) })
    let put: unknown
    server.use(
      http.get('*/api/invest/transfers/:id/lot-suggestions', () =>
        HttpResponse.json({
          available: true,
          transferred: '1030',
          estimated: '800',
          unestimated: 1,
          lots: [
            {
              payslip_id: 'p1',
              document_id: 'd1',
              period: '2025-12-01',
              acquired_on: '2025-12-31',
              employer: 'ACME GmbH',
              label: '',
              cost_eur: '40000.00',
              quantity: null,
              price_eur: null,
              inferred: true,
              purchase: false,
              employer_match: true,
              note: 'RSU 12/2025: Kosten = Kurswert bei Vest (geschätzt)',
            },
            {
              payslip_id: 'p2',
              document_id: 'd2',
              period: '2026-05-01',
              acquired_on: '2026-05-31',
              employer: 'ACME GmbH',
              label: 'GWV RSU',
              cost_eur: '49000.40',
              quantity: '800',
              price_eur: '61.25',
              inferred: false,
              purchase: false,
              employer_match: true,
              note: 'RSU 05/2026: Kosten = Kurswert bei Vest',
            },
          ],
        }),
      ),
      http.put('*/api/invest/transfers/:id/lots', async ({ request }) => {
        put = await request.json()
        return HttpResponse.json(transfer())
      }),
    )
    const { user } = renderApp({ path: '/invest?view=events' })
    await user.click(await screen.findByTestId('transfer-open'))
    const drawer = await screen.findByTestId('transfer-drawer')
    await user.click(await within(drawer).findByTestId('payroll-suggest'))
    expect(await within(drawer).findByTestId('payroll-suggest-result')).toHaveTextContent(
      /Добавлено лотов из зарплатных листов: 2.*sell-to-cover.*введите число акций vest/,
    )
    const lots = within(drawer).getAllByTestId('lot')
    expect(lots).toHaveLength(2)
    const [dec, may] = lots as [HTMLElement, HTMLElement]
    expect(within(dec).getByTestId('lot-payslip')).toBeInTheDocument()
    // May: priced per vested share (value ÷ vested), so fewer delivered shares cost less.
    expect(within(may).getByTestId('lot-quantity')).toHaveValue('800')
    expect(within(may).getByTestId('lot-vested')).toHaveValue('800')
    expect(within(may).getByTestId('lot-amount')).toHaveValue('61.2505')
    // December: 400 shares vested, 230 reached the account after sell-to-cover.
    await user.type(within(dec).getByTestId('lot-vested'), '400')
    expect(within(dec).getByTestId('lot-amount')).toHaveValue('100')
    await user.type(within(dec).getByTestId('lot-quantity'), '230')
    expect(within(dec).getByTestId('lot-eur')).toHaveTextContent(/23\s000,00\s€/)
    // Asking again adds nothing twice and keeps what was typed.
    await user.click(within(drawer).getByTestId('payroll-suggest'))
    await waitFor(() => expect(within(drawer).getAllByTestId('lot')).toHaveLength(2))
    expect(
      within(within(drawer).getAllByTestId('lot')[0] as HTMLElement).getByTestId('lot-quantity'),
    ).toHaveValue('230')
    expect(within(drawer).getByTestId('lots-sum')).toHaveTextContent('сходится')
    await user.click(within(drawer).getByTestId('transfer-save'))
    await waitFor(() =>
      expect(put).toEqual({
        lots: [
          {
            acquired_on: '2025-12-31',
            quantity: '230',
            currency: 'EUR',
            price: '100',
            note: 'RSU 12/2025: Kosten = Kurswert bei Vest (geschätzt)',
            payslip_id: 'p1',
          },
          {
            acquired_on: '2026-05-31',
            quantity: '800',
            currency: 'EUR',
            price: '61.2505',
            note: 'RSU 05/2026: Kosten = Kurswert bei Vest',
            payslip_id: 'p2',
          },
        ],
      }),
    )
  })

  it('flags too many units and a purchase after the transfer date', async () => {
    const small = transferEvent({ quantity: '10.3928' })
    serve({ events: [small], transfer: transfer({ event: small }) })
    const { user } = renderApp({ path: '/invest?view=events' })
    await user.click(await screen.findByTestId('transfer-open'))
    const drawer = await screen.findByTestId('transfer-drawer')
    const lot = await within(drawer).findByTestId('lot')
    await user.type(within(lot).getByTestId('lot-quantity'), '10,39281')
    expect(within(drawer).getByTestId('lots-sum')).toHaveTextContent(
      /Σ 10,39281 из 10,3928 шт\.: лишние 0,00001/,
    )
    await user.clear(within(lot).getByTestId('lot-quantity'))
    await user.type(within(lot).getByTestId('lot-quantity'), '10,3928')
    await user.type(within(lot).getByTestId('lot-amount'), '5')
    fireEvent.change(within(lot).getByTestId('lot-date'), { target: { value: '2026-10-01' } })
    expect(within(drawer).getByTestId('lots-sum')).toHaveTextContent('сходится')
    expect(within(drawer).getByTestId('transfer-save')).toBeDisabled()
    fireEvent.submit(within(drawer).getByTestId('transfer-form'))
    expect(await within(drawer).findByTestId('lots-invalid')).toHaveTextContent(
      'Проверьте покупку 1',
    )
  })

  it('edits existing purchases and deletes them in two steps', async () => {
    const withLots = transfer({
      event: transferEvent({
        lots_summary: {
          count: 1,
          cost_eur: '9000.00',
          unknown_quantity: '0',
          first_acquired_on: '2021-04-01',
          last_acquired_on: '2021-04-01',
        },
      }),
      lots: [
        {
          id: 'l1',
          acquired_on: '2021-04-01',
          quantity: '1230',
          cost_known: true,
          inherited: false,
          currency: 'EUR',
          price: '7.31707317',
          total: null,
          fees: '0.00',
          fx_rate: '1',
          cost_eur: '9000.00',
          note: 'comdirect',
        },
      ],
    })
    serve({ events: [withLots.event], transfer: withLots })
    let deleted = false
    server.use(
      http.delete('*/api/invest/transfers/:id/lots', () => {
        deleted = true
        return HttpResponse.json({ transfer_deleted: false })
      }),
    )
    const { user } = renderApp({ path: '/invest?view=events' })
    await user.click(await screen.findByTestId('transfer-open'))
    const drawer = await screen.findByTestId('transfer-drawer')
    const lot = await within(drawer).findByTestId('lot')
    expect(within(lot).getByTestId('lot-date')).toHaveValue('2021-04-01')
    expect(within(lot).getByTestId('lot-amount')).toHaveValue('7.31707317')
    expect(within(lot).getByTestId('lot-note')).toHaveValue('comdirect')
    expect(within(drawer).getByTestId('transfer-save')).toBeEnabled()
    await user.click(within(drawer).getByTestId('transfer-delete'))
    expect(deleted).toBe(false)
    await user.click(within(drawer).getByTestId('transfer-delete-confirm'))
    await waitFor(() => expect(deleted).toBe(true))
  })

  it("shows the partner's purchases read-only", async () => {
    const theirs = transfer({ editable: false, event: transferEvent({ is_mine: false }) })
    serve({ events: [theirs.event], transfer: theirs })
    const { user } = renderApp({ path: '/invest?view=events' })
    await user.click(await screen.findByTestId('transfer-open'))
    const drawer = await screen.findByTestId('transfer-drawer')
    await within(drawer).findByTestId('transfer-form')
    expect(within(drawer).getByText('Покупки меняет только владелец счёта.')).toBeInTheDocument()
    expect(within(drawer).queryByTestId('transfer-save')).toBeNull()
    expect(within(drawer).queryByTestId('lots-add')).toBeNull()
  })

  it('adds a transfer from another broker by hand', async () => {
    serve({ events: [] })
    let posted: unknown
    server.use(
      http.post('*/api/invest/transfers', async ({ request }) => {
        posted = await request.json()
        return HttpResponse.json(transfer({ manual: true }), { status: 201 })
      }),
    )
    const { user } = renderApp({ path: '/invest?view=events' })
    await user.click(await screen.findByTestId('transfer-new'))
    const drawer = await screen.findByTestId('transfer-drawer')
    await waitFor(() => expect(within(drawer).getByTestId('transfer-account')).toHaveValue('a1'))
    await user.type(within(drawer).getByTestId('transfer-isin'), 'us45841n1072')
    fireEvent.change(within(drawer).getByTestId('transfer-received-on'), {
      target: { value: '2026-09-23' },
    })
    await user.type(within(drawer).getByTestId('transfer-from'), 'comdirect')
    const lot = within(drawer).getByTestId('lot')
    fireEvent.change(within(lot).getByTestId('lot-date'), { target: { value: '2022-01-03' } })
    await user.type(within(lot).getByTestId('lot-quantity'), '10,3928')
    await user.type(within(lot).getByTestId('lot-amount'), '150')
    expect(within(drawer).getByTestId('lots-sum')).toHaveTextContent(/Всего 10,3928 шт\./)
    await user.click(within(drawer).getByTestId('transfer-save'))
    await waitFor(() =>
      expect(posted).toEqual({
        account_id: 'a1',
        isin: 'US45841N1072',
        received_on: '2026-09-23',
        from: 'comdirect',
        lots: [{ acquired_on: '2022-01-03', quantity: '10.3928', currency: 'EUR', price: '150' }],
      }),
    )
  })

  it('shows the lots of a position with holding period and P&L', async () => {
    const pos: Position = {
      id: 'p1',
      account_id: 'a1',
      broker: 'ibkr',
      account_label: 'IBKR',
      lot_notices: [],
      is_mine: true,
      visibility: 'private',
      instrument: inst,
      quantity: '1230',
      cost_eur: '18000.00',
      unknown_cost_quantity: '0',
      value_eur: '30000.00',
      price_eur: '24.39',
      price_as_of: '2026-11-19',
      price_source: 'mark',
      lots: [
        {
          event_id: 'e1',
          kind: 'transfer_in',
          acquired_on: '2021-04-01',
          received_on: '2026-09-22',
          quantity: '1000',
          cost_eur: '9000.00',
          cost_source: 'user',
          value_eur: '24390.00',
          unrealized_eur: '15390.00',
          holding_days: 2059,
          internal: false,
          note: 'Altdepot',
        },
        {
          event_id: 'e5',
          kind: 'transfer_in',
          acquired_on: '2026-09-22',
          received_on: '2026-09-22',
          quantity: '230',
          cost_eur: '3000.00',
          cost_source: 'broker',
          value_eur: '5609.70',
          unrealized_eur: '2609.70',
          holding_days: 59,
          internal: false,
          note: '',
        },
      ],
    }
    serve({ positions: [pos] })
    const { user } = renderApp({ path: '/invest' })
    const row = await screen.findByTestId('position-row')
    expect(within(row).getByTestId('position-transfer-chip')).toHaveTextContent(
      'Перевод · цена покупки не указана',
    )
    await user.click(openButton(row))
    const lots = await screen.findAllByTestId('lot-row')
    expect(lots).toHaveLength(2)
    expect(lots[0]).toHaveTextContent('01.04.2021')
    expect(lots[0]).toHaveTextContent('переведено 22.09.2026')
    expect(lots[0]).toHaveTextContent('5 г. 7 мес.')
    expect(lots[0]).toHaveTextContent(/15\s390,00\s€/)
    expect(lots[0]).toHaveTextContent('Altdepot')
    expect(lots[1]).toHaveTextContent('перевод · цена брокера')
    await user.click(within(lots[1] as HTMLElement).getByTestId('lot-edit'))
    expect(await screen.findByTestId('transfer-drawer')).toBeInTheDocument()
  })

  it('shows no gain for a position with units of unknown cost', async () => {
    const pos: Position = {
      id: 'p2',
      account_id: 'a1',
      broker: 'ibkr',
      account_label: 'IBKR',
      lot_notices: [],
      is_mine: true,
      visibility: 'private',
      instrument: inst,
      quantity: '10',
      cost_eur: '400.00',
      unknown_cost_quantity: '5',
      value_eur: '1000.00',
      price_eur: '100',
      price_as_of: '2026-11-19',
      price_source: 'mark',
      lots: [
        {
          event_id: 'e1',
          kind: 'transfer_in',
          acquired_on: '2020-01-02',
          received_on: '2026-09-22',
          quantity: '5',
          cost_eur: '400.00',
          cost_source: 'user',
          value_eur: '500.00',
          unrealized_eur: '100.00',
          holding_days: 2514,
          internal: false,
          note: '',
        },
        {
          event_id: 'e1',
          kind: 'transfer_in',
          acquired_on: '2021-01-02',
          received_on: '2026-09-22',
          quantity: '5',
          cost_source: 'unknown',
          value_eur: '500.00',
          holding_days: 2148,
          internal: false,
          note: '',
        },
      ],
    }
    serve({ positions: [pos] })
    renderApp({ path: '/invest' })
    const row = await screen.findByTestId('position-row')
    // 1000 against 400 would read +150 %: half of the units have no cost.
    expect(row).not.toHaveTextContent('150')
    expect(within(row).getByTestId('position-cost-incomplete')).toHaveTextContent(
      'без цены покупки: 5',
    )
  })
})

// Audit 2026-11 (payroll F2): a vest with a «Sell to Cover» line prices the lot per delivered share
// (delivered value ÷ shares delivered), so a transfer holding part of the delivery costs its part.
describe('draftOfSuggestion with sell-to-cover', () => {
  // The suggestion as the server sends it (REST shape, made the RPC message).
  const sugg = (x: object) => fromRest(LotSuggestionSchema, x)
  const base = {
    payslip_id: 'p1',
    document_id: 'd1',
    period: '2026-05-01',
    acquired_on: '2026-05-31',
    employer: 'Muster GmbH',
    label: 'GWV RSU',
    cost_eur: '100000.00',
    price_eur: null,
    inferred: false,
    purchase: false,
    employer_match: true,
    note: 'RSU 05/2026',
  }
  it('prices per delivered share with the estimated shares', () => {
    const d = draftOfSuggestion(
      sugg({
        ...base,
        quantity: '500',
        sold_to_cover: '41000.00',
        delivered_eur: '59000.00',
      }),
    )
    expect(d.mode).toBe('price')
    expect(d.amount).toBe('118')
    expect(d.quantity).toBe('500')
    expect(d.deliveredShares).toBe('500')
    expect(d.delivered).toBe('59000.00')
    expect(d.vestValue).toBe('')
    expect(toInput(d, '2026-09-22')).toMatchObject({ price: '118', quantity: '500' })
    // Only 200 of them in this transfer: the cost follows the quantity.
    const part = toInput({ ...d, quantity: '200' }, '2026-09-22')
    expect(part).toMatchObject({ price: '118', quantity: '200' })
    expect(part?.total).toBeUndefined()
  })
  it('stays incomplete until the owner enters the shares delivered', () => {
    const d = draftOfSuggestion(
      sugg({
        ...base,
        quantity: null,
        sold_to_cover: '41000.00',
        delivered_eur: '59000.00',
      }),
    )
    expect(d.quantity).toBe('')
    expect(d.amount).toBe('')
    expect(d.mode).toBe('price')
    expect(toInput({ ...d, quantity: '300' }, '2026-09-22')).toBeNull()
  })
  it('leaves out what other transfers took from the vest', () => {
    const d = draftOfSuggestion(
      sugg({
        ...base,
        quantity: '500',
        sold_to_cover: '41000.00',
        delivered_eur: '59000.00',
        taken_elsewhere: '200',
      }),
    )
    expect(d.quantity).toBe('300')
    expect(d.taken).toBe('200')
    expect(toInput(d, '2026-09-22')).toMatchObject({ price: '118', quantity: '300' })
  })
  it('adds a vest taken elsewhere only when asked', () => {
    const s = {
      ...base,
      quantity: null,
      sold_to_cover: '41000.00',
      delivered_eur: '59000.00',
      taken_elsewhere: '200',
    }
    expect(mergeSuggestions([], [sugg(s)])).toHaveLength(0)
    expect(mergeSuggestions([], [sugg(s)], true)).toHaveLength(1)
  })
  it('keeps the per-share price without a sell-to-cover line', () => {
    const d = draftOfSuggestion(sugg({ ...base, quantity: '1000' }))
    expect(d.mode).toBe('price')
    expect(d.vestValue).toBe('100000.00')
  })
})
