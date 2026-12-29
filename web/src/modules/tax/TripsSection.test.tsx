import type { MessageInitShape } from '@bufbuild/protobuf'
import { screen, waitFor, within } from '@testing-library/react'
import type { UserEvent } from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { AppError } from '../../gen/lifeholder/common/v1/errors_pb.ts'
import {
  TripApplicationMailKind,
  TripCostKind,
  TripCostStatus,
  TripDayRate,
  TripKind,
  type TripOverviewSchema,
  type TripSchema,
  TripSource,
  TripStatus,
  WorkClaimStatus,
} from '../../gen/lifeholder/taxtrips/v1/taxtrips_pb.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { rpcError } from '../../test/transport.ts'
import { type Call, eur, preloadViews, recorder, taxTransport } from './fixtures.test-utils.ts'

setupMswServer()
preloadViews()

const T1 = '00000000-0000-4000-8000-0000000000a1'
const C1 = '00000000-0000-4000-8000-0000000000c1'
const W1 = '00000000-0000-4000-8000-0000000000b1'
const W2 = '00000000-0000-4000-8000-0000000000b2'
const M1 = '00000000-0000-4000-8000-0000000000d1'

type OverviewInit = MessageInitShape<typeof TripOverviewSchema>

function day(date: string, rate: TripDayRate, allowance: string) {
  return { date, rate, allowance: eur(allowance), cut: eur('0.00') }
}

function register(): OverviewInit {
  return {
    year: 2025,
    trips: [
      {
        id: T1,
        kind: TripKind.BUSINESS,
        source: TripSource.CALENDAR,
        startOn: '2025-03-03',
        endOn: '2025-03-05',
        title: 'Kundentermin',
        destination: 'Hamburg',
        rateKey: '',
        carKm: '0',
        reimbursedTravel: eur('0.00'),
        reimbursedMeals: eur('0.00'),
        status: TripStatus.SUGGESTED,
        costs: [
          {
            id: C1,
            kind: TripCostKind.LODGING,
            sourceKind: 'mail_extraction',
            sourceId: 'x1',
            url: '/inbox?open=mail_extraction:x1',
            label: 'Motel One Hamburg',
            on: '2025-03-05',
            amount: eur('238.00'),
            breakfast: true,
            status: TripCostStatus.SUGGESTED,
          },
        ],
        calc: {
          days: [
            day('2025-03-03', TripDayRate.ARRDEP, '14.00'),
            day('2025-03-04', TripDayRate.FULL, '28.00'),
            day('2025-03-05', TripDayRate.ARRDEP, '14.00'),
          ],
          meals: eur('56.00'),
          mealCut: eur('0.00'),
          fahrt: eur('0.00'),
          car: eur('0.00'),
          lodging: eur('226.80'),
          breakfastCut: eur('11.20'),
          other: eur('0.00'),
          credits: eur('0.00'),
          reimbTravel: eur('0.00'),
          reimbMeals: eur('0.00'),
          net: eur('282.80'),
        },
      },
    ],
    tripsClaim: { exists: true, id: W1, status: WorkClaimStatus.SUGGESTED },
    accepted: { net: eur('0.00') },
    open: { trips: 1, net: eur('282.80') },
    applications: {
      claim: { exists: true, id: W2, status: WorkClaimStatus.SUGGESTED },
      detected: 14,
      interviews: 1,
      count: 14,
      rate: eur('2.50'),
      amount: eur('35.00'),
      interviewTrips: eur('0.00'),
      mails: [
        {
          id: 'a1',
          receivedOn: '2025-02-03',
          kind: TripApplicationMailKind.SENT,
          portal: 'stepstone.de',
        },
      ],
    },
    moves: [],
    rates: [{ key: 'Österreich', full: eur('50.00'), partial: eur('33.00') }],
  }
}

// The trips service of one register: every change is recorded and answers the register, the status
// changes apply to it.
function serve(reg: OverviewInit = register()) {
  const calls: Call[] = []
  const rec = recorder(calls)
  const answer = () => ({ overview: reg })
  const { transport } = taxTransport({
    trips: {
      listTaxTrips: () => answer(),
      refreshTaxTrips: rec(answer),
      createTaxTrip: rec(answer),
      updateTaxTrip: rec((req) => {
        reg.trips = (reg.trips ?? []).map((x) =>
          x.id === req.id && req.status !== undefined ? { ...x, status: req.status } : x,
        )
        return answer()
      }),
      deleteTaxTrip: rec(answer),
      addTaxTripCost: rec(answer),
      updateTaxTripCost: rec(answer),
      setTaxWorkClaim: rec((req) => {
        if (req.kind === 1 && reg.tripsClaim) {
          reg.tripsClaim = {
            ...reg.tripsClaim,
            ...(req.status !== undefined ? { status: req.status } : {}),
            ...(req.share !== undefined ? { share: req.share } : {}),
          }
        }
        return answer()
      }),
      setTaxTripApplication: rec(answer),
    },
  })
  return { calls, transport }
}

const PATH = '/papers/tax/2025/expenses/trips'

async function typeDate(user: UserEvent, field: HTMLElement, ddmmyyyy: string) {
  const [d] = within(field).getAllByRole('spinbutton')
  await user.click(d as HTMLElement)
  await user.keyboard(ddmmyyyy)
}

describe('Расходы → Поездки', () => {
  it('lists the trips with their Pauschalen, opens one and keeps everything private', async () => {
    const { transport } = serve()
    const { user, router } = renderApp({ path: PATH, transport })
    const row = await screen.findByTestId('tax-trip-row')
    expect(row).toHaveTextContent('Hamburg')
    expect(within(row).getByTestId('tax-trip-net')).toHaveTextContent(/282,80\s€/)
    expect(screen.getByTestId('tax-trips-private')).toHaveTextContent('Видно только вам')
    expect(screen.getByTestId('tax-expenses-trips')).toHaveAttribute('aria-current', 'page')
    await waitFor(() =>
      expect(screen.getByTestId('tax-expenses-count-trips')).toHaveTextContent('1'),
    )
    await user.click(within(row).getByRole('button', { name: /Hamburg/ }))
    expect(new URLSearchParams(router.state.location.search).get('open')).toBe(`tax_trip:${T1}`)
    const drawer = await screen.findByTestId('tax-trip-drawer')
    expect(within(drawer).getByTestId('tax-trip-lodging')).toHaveTextContent(
      /Übernachtung \(завтрак в цене −11,20\s€\)\s*226,80\s€/,
    )
    expect(within(drawer).getByTestId('tax-trip-reimb')).toHaveTextContent(
      'Возмещение работодателя не указано',
    )
    await user.click(within(drawer).getByRole('tab', { name: /Чеки/ }))
    expect(within(drawer).getByRole('link', { name: 'открыть' })).toHaveAttribute(
      'href',
      '/inbox?open=mail_extraction:x1',
    )
    // Bewerbungskosten: count and amount, the strict privacy note.
    const apps = screen.getByTestId('tax-applications')
    expect(within(apps).getByTestId('tax-app-detected')).toHaveTextContent(
      'Найдено откликов: 14, приглашений на собеседование: 1',
    )
    expect(within(apps).getByTestId('tax-app-amount')).toHaveTextContent(/35,00\s€/)
    expect(apps).toHaveTextContent('Строго приватно')
  })

  it('moves through the trips in the order of the list (newest first)', async () => {
    const base = register()
    const first = base.trips?.[0] as MessageInitShape<typeof TripSchema> | undefined
    if (!first) throw new Error('trip')
    const trip = (id: string, startOn: string, title: string) => ({
      ...first,
      id,
      startOn,
      endOn: startOn,
      title,
    })
    const reg = {
      ...base,
      // The register's order (oldest first); the list shows the newest first.
      trips: [
        trip('00000000-0000-4000-8000-0000000000a1', '2025-03-03', 'März'),
        trip('00000000-0000-4000-8000-0000000000a2', '2025-06-03', 'Juni'),
        trip('00000000-0000-4000-8000-0000000000a3', '2025-09-03', 'September'),
      ],
    } as OverviewInit
    const { user } = renderApp({ path: PATH, transport: serve(reg).transport })
    const rows = await screen.findAllByTestId('tax-trip-row')
    const named = (r: HTMLElement) =>
      ['März', 'Juni', 'September'].find((n) => r.textContent?.includes(n))
    expect(rows.map(named)).toEqual(['September', 'Juni', 'März'])
    // Nothing reimbursed or cut reads 0,00 €, not −0,00 €.
    const summary = screen.getByTestId('tax-trips-summary')
    expect(summary).toHaveTextContent(/Kz 420 0,00\s€/)
    expect(summary).not.toHaveTextContent('−0,00')
    await user.click(rows[0] as HTMLElement)
    const drawer = await screen.findByTestId('tax-trip-drawer')
    expect(drawer).toHaveTextContent('1 из 3')
    await user.click(within(drawer).getByRole('button', { name: 'Следующая запись' }))
    await waitFor(() => expect(drawer).toHaveTextContent('2 из 3'))
    expect(drawer).toHaveTextContent('03.06.2025')
  })

  it('accepts a trip in its row, accepts the year and shares it', async () => {
    const { calls, transport } = serve()
    const { user } = renderApp({ path: PATH, transport })
    const row = await screen.findByTestId('tax-trip-row')
    await user.click(within(row).getByTestId('tax-trip-accept'))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({
      method: 'updateTaxTrip',
      req: { id: T1, status: 'TRIP_STATUS_ACCEPTED' },
    })
    await user.click(await screen.findByTestId('tax-trips-claim-accept'))
    await waitFor(() => expect(calls).toHaveLength(2))
    expect(calls[1]).toEqual({
      method: 'setTaxWorkClaim',
      req: { year: 2025, kind: 'WORK_CLAIM_KIND_TRIPS', status: 'WORK_CLAIM_STATUS_ACCEPTED' },
    })
    const share = await screen.findByRole('switch', { name: /В общую декларацию/ })
    expect(share).not.toBeChecked()
    await user.click(share)
    await waitFor(() => expect(calls).toHaveLength(3))
    expect(calls[2]?.req).toMatchObject({ share: true })
  })

  it('checks the sources on request', async () => {
    const { calls, transport } = serve()
    const { user } = renderApp({ path: PATH, transport })
    await user.click(await screen.findByTestId('tax-trips-refresh'))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({ method: 'refreshTaxTrips', req: { year: 2025 } })
  })

  it('adds a trip in a form drawer and edits one from its drawer', async () => {
    const { calls, transport } = serve()
    const { user } = renderApp({ path: PATH, transport })
    await user.click(await screen.findByTestId('tax-trips-add'))
    const form = await screen.findByTestId('tax-trip-new')
    await typeDate(user, within(form).getByRole('group', { name: /^С/ }), '01042025')
    await user.type(within(form).getByRole('textbox', { name: /Место/ }), 'Köln')
    await user.type(within(form).getByRole('textbox', { name: /Завтраки/ }), '1')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({
      method: 'createTaxTrip',
      req: {
        year: 2025,
        kind: 'TRIP_KIND_BUSINESS',
        startOn: '2025-04-01',
        endOn: '2025-04-01',
        title: '',
        destination: 'Köln',
        rateKey: '',
        carKm: '0',
        breakfasts: 1,
        lunches: 0,
        dinners: 0,
        hotelBreakfast: false,
        reimbursedTravel: '0',
        reimbursedMeals: '0',
        reimbursementKnown: false,
        note: '',
      },
    })
    await waitFor(() => expect(screen.queryByTestId('tax-trip-new')).toBeNull())
    // The calendar trip keeps its days; the rest changes in the drawer's form.
    await user.click(screen.getByRole('button', { name: /Hamburg/ }))
    await user.click(await screen.findByTestId('tax-trip-edit'))
    const edit = await screen.findByTestId('tax-trip-form')
    expect(within(edit).queryByRole('group', { name: /^С/ })).toBeNull()
    const dest = within(edit).getByRole('textbox', { name: /Место/ })
    await user.clear(dest)
    await user.type(dest, 'Hamburg-Altona')
    await user.click(within(edit).getByRole('checkbox', { name: /возмещение работодателя/ }))
    await user.type(within(edit).getByRole('textbox', { name: /Возмещено за проезд/ }), '40')
    await user.click(within(edit).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls).toHaveLength(2))
    expect(calls[1]?.method).toBe('updateTaxTrip')
    expect(calls[1]?.req).toMatchObject({
      id: T1,
      destination: 'Hamburg-Altona',
      title: 'Kundentermin',
      reimbursementKnown: true,
      reimbursedTravel: '40',
      reimbursedMeals: '0',
    })
    expect(calls[1]?.req).not.toHaveProperty('startOn')
  })

  it('names a reversed trip, negative kilometres and a missing cost amount before sending', async () => {
    const { calls, transport } = serve()
    const { user } = renderApp({ path: PATH, transport })
    await user.click(await screen.findByTestId('tax-trips-add'))
    const form = await screen.findByTestId('tax-trip-new')
    // Nothing filled in: the start is needed.
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    expect((await within(form).findAllByText('Заполните поле')).length).toBeGreaterThan(0)
    await typeDate(user, within(form).getByRole('group', { name: /^С/ }), '05042025')
    await typeDate(user, within(form).getByRole('group', { name: /^По/ }), '01042025')
    await user.type(within(form).getByRole('textbox', { name: /Км на своей машине/ }), '-5')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    expect(await within(form).findByText('Конец не раньше начала')).toBeInTheDocument()
    expect(within(form).getByText('Километры — число не меньше 0')).toBeInTheDocument()
    expect(calls).toHaveLength(0)
  })

  it('names a missing cost amount before sending', async () => {
    const { calls, transport } = serve()
    const { user } = renderApp({ path: `${PATH}?cost=${T1}`, transport })
    const cost = await screen.findByTestId('tax-cost-form')
    await user.click(within(cost).getByRole('button', { name: /Добавить/ }))
    expect(await within(cost).findByText('Заполните поле')).toBeInTheDocument()
    expect(calls).toHaveLength(0)
  })

  it('puts a refusal that names a field on that field', async () => {
    const { transport } = taxTransport({
      trips: {
        listTaxTrips: () => ({ overview: register() }),
        updateTaxTrip: () => {
          throw rpcError(AppError.BAD_REQUEST, 'tax: invalid input: car_km')
        },
      },
    })
    const { user } = renderApp({ path: `${PATH}?edit=${T1}`, transport })
    const form = await screen.findByTestId('tax-trip-form')
    await user.type(within(form).getByRole('textbox', { name: /Км на своей машине/ }), '12')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    expect(await within(form).findByText('Введите число')).toBeInTheDocument()
    expect(within(form).queryByText(/Не получилось/)).toBeNull()
  })

  it('names a wrong count in the form instead of sending it', async () => {
    const { calls, transport } = serve()
    const { user } = renderApp({ path: `${PATH}?edit=${T1}`, transport })
    const form = await screen.findByTestId('tax-trip-form')
    await user.type(within(form).getByRole('textbox', { name: /Обеды/ }), 'zwei')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    expect(await within(form).findByText('Введите число')).toBeInTheDocument()
    expect(calls).toHaveLength(0)
  })

  it('adds a cost, leaves a receipt out and saves the applications and a move', async () => {
    const { calls, transport } = serve()
    const { user } = renderApp({ path: `${PATH}?open=tax_trip:${T1}`, transport })
    const drawer = await screen.findByTestId('tax-trip-drawer')
    await user.click(within(drawer).getByRole('tab', { name: /Чеки/ }))
    await user.click(within(drawer).getByTestId('tax-cost-exclude'))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({
      method: 'updateTaxTripCost',
      req: { id: C1, status: 'TRIP_COST_STATUS_EXCLUDED' },
    })
    await user.click(within(drawer).getByTestId('tax-cost-add'))
    const cost = await screen.findByTestId('tax-cost-form')
    await user.type(within(cost).getByRole('textbox', { name: /Сумма/ }), '12,50')
    await user.click(within(cost).getByRole('button', { name: 'Добавить расход' }))
    await waitFor(() => expect(calls).toHaveLength(2))
    expect(calls[1]).toEqual({
      method: 'addTaxTripCost',
      req: {
        tripId: T1,
        kind: 'TRIP_COST_KIND_TRANSPORT',
        label: '',
        on: '2025-03-03',
        amount: '12.50',
        status: 'TRIP_COST_STATUS_LINKED',
      },
    })
    await user.click(within(drawer).getByTestId('tax-trip-drawer-close'))
    await user.click(screen.getByTestId('tax-app-edit'))
    const apps = await screen.findByTestId('tax-app-form')
    const n = within(apps).getByRole('textbox', { name: /Считать откликов/ })
    await user.clear(n)
    await user.type(n, '20')
    await user.click(within(apps).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls).toHaveLength(3))
    expect(calls[2]).toEqual({
      method: 'setTaxWorkClaim',
      req: {
        year: 2025,
        kind: 'WORK_CLAIM_KIND_APPLICATION',
        count: 20,
        rate: '2.50',
        extra: '0',
      },
    })
    await waitFor(() => expect(screen.queryByTestId('tax-app-form')).toBeNull())
    await user.click(screen.getByTestId('tax-move-add'))
    const move = await screen.findByTestId('tax-move-new')
    await typeDate(user, within(move).getByRole('group', { name: /Дата переезда/ }), '15092025')
    await user.click(within(move).getByRole('button', { name: 'Добавить переезд' }))
    await waitFor(() => expect(calls).toHaveLength(4))
    expect(calls[3]).toEqual({
      method: 'setTaxWorkClaim',
      req: {
        year: 2025,
        kind: 'WORK_CLAIM_KIND_MOVE',
        key: '2025-09-15',
        status: 'WORK_CLAIM_STATUS_ACCEPTED',
        persons: 1,
      },
    })
  })

  it('changes a move’s figures and adds its removal costs', async () => {
    const reg = register()
    reg.moves = [
      {
        key: '2025-09-15',
        claim: { exists: true, id: M1, status: WorkClaimStatus.ACCEPTED },
        persons: 2,
        pauschale: eur('1607.00'),
        pauschaleSource: { label: 'BMF', verified: true },
        removal: eur('900.00'),
        amount: eur('2507.00'),
      },
    ]
    const { calls, transport } = serve(reg)
    const { user } = renderApp({ path: PATH, transport })
    const move = await screen.findByTestId('tax-move-2025-09-15')
    expect(move).toHaveTextContent(/2\s507,00\s€/)
    await user.click(within(move).getByTestId('tax-move-edit'))
    const form = await screen.findByTestId('tax-move-form')
    const persons = within(form).getByRole('textbox', { name: /Переезжают/ })
    await user.clear(persons)
    await user.type(persons, '3')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]?.req).toEqual({
      year: 2025,
      kind: 'WORK_CLAIM_KIND_MOVE',
      key: '2025-09-15',
      persons: 3,
      extra: '0',
    })
    await waitFor(() => expect(screen.queryByTestId('tax-move-form')).toBeNull())
    await user.click(within(move).getByRole('button', { name: 'Добавить расход' }))
    const cost = await screen.findByTestId('tax-cost-form')
    await user.type(within(cost).getByRole('textbox', { name: /Сумма/ }), '300')
    await user.click(within(cost).getByRole('button', { name: 'Добавить расход' }))
    await waitFor(() => expect(calls).toHaveLength(2))
    expect(calls[1]?.req).toMatchObject({
      claimId: M1,
      kind: 'TRIP_COST_KIND_REMOVAL',
      amount: '300',
    })
  })
})
