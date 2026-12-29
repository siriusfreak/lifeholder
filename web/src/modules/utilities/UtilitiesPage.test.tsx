import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import type { components } from '../../api/gen/utilities.ts'
import { cancelIn, confirmIn } from '../../test/confirm.ts'
import { meInEnglish } from '../../test/identity.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import utilitiesModule from './index.ts'

type S = components['schemas']
type ContractView = S['ContractView']
type MeterView = S['MeterView']
type Overview = S['Overview']

setupMswServer()

const view: ContractView = {
  contract: {
    id: 'c1',
    kind: 'electricity',
    provider: 'Vattenfall',
    payee: '',
    customer_number: '',
    meter_number: '9TST4711',
    unit: 'kwh',
    unit_price_ct: '32',
    base_price_year: '120',
    abschlag: '50',
    period_start: '2026-01-01',
    price_guarantee_until: '2026-12-31',
    reminders: true,
    notes: '',
    mine: true,
    shared: true,
    meter_id: 'm1',
    supply_type: 'normal',
    status: 'active',
    contract_number: '',
    notice: { month_end: false, anytime: false },
    bonus: {},
    final_bill: {},
    origin: 'manual',
  },
  readings: [
    {
      id: 'r1',
      read_on: '2026-01-01',
      value: '10000',
      source: 'manual',
      kind: 'actual',
      meter_id: 'm1',
      by_me: true,
    },
    {
      id: 'r2',
      read_on: '2026-03-15',
      value: '10584',
      source: 'photo',
      kind: 'actual',
      meter_id: 'm1',
      by_me: false,
    },
  ],
  prices: [],
  findings: [],
  payments: [
    { month: '2026-01-01', amount: '50.00', count: 1, mine: true },
    { month: '2026-02-01', amount: '50.00', count: 1, mine: false },
  ],
  projection: {
    period_from: '2026-01-01',
    period_to: '2027-01-01',
    from: '2026-01-01',
    to: '2026-03-15',
    units: '584',
    daily_units: '8',
    annual_units: '2922',
    annual_billed: '2922',
    conversion_estimated: false,
    cost: '1055.04',
    paid_so_far: '100.00',
    paid_months: 2,
    planned: false,
    abschlaege: '600.00',
    balance: '-455.04',
    gap_pct: '43.1',
    over_threshold: true,
    suggested_abschlag: '88',
  },
  bills: [
    {
      document_id: 'd9',
      title: 'Jahresabrechnung 2025',
      period_from: '2025-01-01',
      period_to: '2025-12-31',
      balance: '74.60',
      abschlaege: '1020.00',
      paid: '935.00',
      findings: ['abschlag_mismatch'],
    },
  ],
}

const meter: MeterView = {
  meter: {
    id: 'm1',
    kind: 'electricity',
    meter_number: '9TST4711',
    malo_present: false,
    unit: 'kwh',
    label: '',
    mine: true,
    shared: true,
  },
  readings: view.readings,
  years: [
    {
      year: 2026,
      rolling: true,
      from: '2025-03-16',
      to: '2026-03-16',
      units: '2922',
      estimated: true,
    },
  ],
  contract_ids: ['c1'],
}

const overview: Overview = {
  today: '2026-03-20',
  contracts: [view],
  meters: [meter],
  switches: [],
  letters: [],
  alerts: [],
  scan_ready: true,
  letters_ready: false,
}

describe('UtilitiesPage', () => {
  it('shows a row per meter with the projection; the drawer has the readings, the tariff and the bill check', async () => {
    server.use(http.get('*/api/utilities', () => HttpResponse.json(overview)))
    const { user } = renderApp({ modules: [utilitiesModule], path: '/utilities' })
    const row = await screen.findByTestId('utl-row')
    expect(row).toHaveTextContent('9TST4711')
    expect(row).toHaveTextContent('Vattenfall')
    expect(row).toHaveTextContent(/10\s?584/)
    expect(row).toHaveTextContent('Abschlag мал')
    expect(screen.getByTestId('utl-kpis')).toHaveTextContent('50,00')
    expect(screen.getByTestId('utl-actions')).toHaveTextContent('Abschlag мал')
    expect(screen.getByTestId('utl-tariffs')).toHaveTextContent('Preisgarantie до 31.12.2026')

    await user.click(within(row).getByText('Электричество'))
    const drawer = await screen.findByTestId('utl-drawer')
    expect(within(drawer).getByTestId('utl-readings')).toHaveTextContent('внёс(ла) супруг(а)')
    expect(within(drawer).getByTestId('utl-years')).toHaveTextContent('последние 365 дней')
    await user.click(within(drawer).getByRole('tab', { name: /Тариф/ }))
    const card = await within(drawer).findByTestId('utl-contract')
    expect(within(card).getByTestId('utl-balance')).toHaveTextContent('Nachzahlung ≈ 455,04')
    expect(card).toHaveTextContent('Preisgarantie до 31.12.2026')
    expect(card).toHaveTextContent('Подходящий Abschlag ≈ 88,00')
    expect(card).toHaveTextContent('платит супруг(а)')
    expect(within(card).getByTestId('utl-bill-finding')).toHaveTextContent('не совпадают')
    expect(within(card).getByRole('link', { name: 'Jahresabrechnung 2025' })).toHaveAttribute(
      'href',
      '/papers/documents/d9',
    )
  })

  it('adds a reading from the drawer and one from a photo', async () => {
    const posts: { url: string; body: unknown }[] = []
    server.use(
      http.get('*/api/utilities', () => HttpResponse.json(overview)),
      http.post('*/api/utilities/meters/:id/readings', async ({ request, params }) => {
        posts.push({ url: `readings ${params.id}`, body: await request.json() })
        return HttpResponse.json(
          {
            id: 'r9',
            read_on: '2026-03-20',
            value: '1',
            source: 'manual',
            kind: 'actual',
            meter_id: 'm1',
            by_me: true,
          },
          { status: 201 },
        )
      }),
      http.post('*/api/utilities/scan', () =>
        HttpResponse.json({
          readable: true,
          value: '10650.5',
          meter_number: '9TST4711',
          unit: 'kwh',
          contract_id: 'c1',
          meter_id: 'm1',
        }),
      ),
    )
    const { user } = renderApp({ modules: [utilitiesModule], path: '/utilities?meter=m1' })
    const drawer = await screen.findByTestId('utl-drawer')
    await user.click(within(drawer).getByTestId('utl-reading-add'))
    const form = await screen.findByTestId('utl-reading-form')
    expect(form).toHaveTextContent(/Прошлое: 10\s?584/)
    await user.type(within(form).getByLabelText(/^Показание/), '10600,5')
    await user.click(within(form).getByRole('button', { name: 'Сохранить показание' }))
    await waitFor(() => expect(posts).toHaveLength(1))
    expect(posts[0]).toMatchObject({ url: 'readings m1', body: { value: '10600.5' } })

    const file = new File([new Uint8Array([0xff, 0xd8, 0xff])], 'meter.jpg', { type: 'image/jpeg' })
    await user.upload(screen.getByTestId('utl-photo'), file)
    const scan = await screen.findByTestId('utl-reading-form')
    expect(scan).toHaveTextContent('Счётчик № 9TST4711')
    expect(within(scan).getByLabelText(/^Показание/)).toHaveValue('10650.5')
    await user.click(within(scan).getByRole('button', { name: 'Сохранить показание' }))
    await waitFor(() => expect(posts).toHaveLength(2))
    expect(posts[1]).toMatchObject({
      url: 'readings m1',
      body: { value: '10650.5', source: 'photo' },
    })
  })

  it('opens the reading form to type by hand when the photo cannot be read', async () => {
    const posts: unknown[] = []
    server.use(
      http.get('*/api/utilities', () => HttpResponse.json(overview)),
      http.post('*/api/utilities/scan', () =>
        HttpResponse.json(
          { type: 'about:blank', title: 'Unprocessable Entity', status: 422, code: 'unreadable' },
          { status: 422 },
        ),
      ),
      http.post('*/api/utilities/meters/:id/readings', async ({ request }) => {
        posts.push(await request.json())
        return HttpResponse.json(
          { id: 'r9', meter_id: 'm1', day: '2026-11-30', value: '10700', source: 'manual' },
          { status: 201 },
        )
      }),
    )
    const { user } = renderApp({ modules: [utilitiesModule], path: '/utilities' })
    const file = new File([new Uint8Array([0xff, 0xd8, 0xff])], 'meter.jpg', { type: 'image/jpeg' })
    await user.upload(await screen.findByTestId('utl-photo'), file)
    const form = await screen.findByTestId('utl-reading-form')
    expect(form).toHaveTextContent('Цифры на фото не разобрать — введите показание вручную.')
    expect(screen.queryByText(/Unprocessable Entity/)).not.toBeInTheDocument()
    await user.type(within(form).getByLabelText(/^Показание/), '10700')
    await user.click(within(form).getByRole('button', { name: 'Сохранить показание' }))
    await waitFor(() => expect(posts).toHaveLength(1))
    expect(posts[0]).not.toHaveProperty('source', 'photo')
  })

  it('opens the contract an old #contract- record link names', async () => {
    server.use(http.get('*/api/utilities', () => HttpResponse.json(overview)))
    const id = overview.contracts[0]?.contract.id as string
    const { router } = renderApp({
      modules: [utilitiesModule],
      path: `/utilities#contract-${id}`,
    })
    expect(await screen.findByTestId('utl-drawer')).toBeInTheDocument()
    await waitFor(() => expect(router.state.location.search).toContain('meter=m1'))
    expect(router.state.location.search).toContain('tab=tariff')
    expect(router.state.location.hash).toBe('')
  })

  it('reads the supplier letters already in the mail on request', async () => {
    let backfilled = 0
    server.use(
      http.get('*/api/utilities', () => HttpResponse.json({ ...overview, letters_ready: true })),
      http.post('*/api/utilities/letters/backfill', () => {
        backfilled++
        return new HttpResponse(null, { status: 202 })
      }),
    )
    const { user } = renderApp({ modules: [utilitiesModule], path: '/utilities' })
    expect(await screen.findByTestId('utl-letters')).toHaveTextContent(
      'Новых писем от поставщиков нет.',
    )
    await user.click(screen.getByTestId('utl-letters-backfill'))
    await waitFor(() => expect(backfilled).toBe(1))
    expect(screen.getByTestId('utl-letters-backfill')).toHaveTextContent('Письма читаются')
  })

  it('deletes a reading and a contract only after the dialog', async () => {
    const deleted: string[] = []
    server.use(
      http.get('*/api/utilities', () => HttpResponse.json(overview)),
      http.delete('*/api/utilities/:what/:id', ({ params }) => {
        deleted.push(`${params.what}/${params.id}`)
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderApp({ modules: [utilitiesModule], path: '/utilities?meter=m1' })
    const drawer = await screen.findByTestId('utl-drawer')
    const readings = within(drawer).getByTestId('utl-readings')
    // Newest first: the photo of 15.03.
    const x = within(readings).getAllByRole('button', { name: 'Удалить показание' })[0]
    await user.click(x as HTMLElement)
    await cancelIn(user, /^Удалить показание 10\s?584,0 от 15\.03\.2026\?$/)
    expect(deleted).toEqual([])
    await user.click(x as HTMLElement)
    await confirmIn(user, /^Удалить показание 10\s?584,0 от 15\.03\.2026\?$/, 'Удалить')
    await waitFor(() => expect(deleted).toEqual(['readings/r2']))

    await user.click(within(drawer).getByRole('tab', { name: /Тариф/ }))
    const card = await within(drawer).findByTestId('utl-contract')
    await user.click(within(card).getByRole('button', { name: 'Удалить' }))
    await confirmIn(user, 'Удалить договор со всеми показаниями?', 'Удалить')
    await waitFor(() => expect(deleted).toContain('contracts/c1'))
  })

  it('adds a contract, in English', async () => {
    let created: unknown = null
    meInEnglish()
    server.use(
      http.get('*/api/utilities', () =>
        HttpResponse.json({
          today: '2026-03-20',
          contracts: [],
          meters: [],
          switches: [],
          letters: [],
          alerts: [],
          scan_ready: false,
          letters_ready: false,
        }),
      ),
      http.post('*/api/utilities/contracts', async ({ request }) => {
        created = await request.json()
        return HttpResponse.json({ ...view.contract, id: 'c2' }, { status: 201 })
      }),
    )
    const { user } = renderApp({ modules: [utilitiesModule], path: '/utilities', locale: 'en' })
    expect(await screen.findByTestId('utl-empty')).toHaveTextContent('No contracts yet')
    expect(screen.queryByTestId('utl-photo')).not.toBeInTheDocument()
    await user.click(screen.getByTestId('utl-add'))
    const form = await screen.findByTestId('utl-form')
    await user.click(within(form).getByRole('button', { name: /Kind$/ }))
    await user.click(await screen.findByRole('option', { name: 'Gas' }))
    await user.type(within(form).getByLabelText(/^Supplier/), 'Muster Gas')
    await user.type(within(form).getByLabelText(/^Arbeitspreis/), '11.9')
    await user.type(within(form).getByLabelText(/^Abschlag/), '95')
    await user.click(within(form).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(created).not.toBeNull())
    expect(created).toMatchObject({
      kind: 'gas',
      provider: 'Muster Gas',
      unit_price_ct: '11.9',
      abschlag: '95',
      shared: true,
      reminders: true,
    })
  })

  it('shows the agent’s reading plans in the module’s words, with the jump since the last reading', async () => {
    server.use(http.get('*/api/utilities', () => HttpResponse.json(overview)))
    const { createTestTransport } = await import('../../test/transport.ts')
    const { ActionsService, RiskClass } = await import('../../components/decisions/queries.ts')
    const transport = createTestTransport((router) =>
      router.service(ActionsService, {
        listDecisions: (req) => {
          expect(req.kinds).toEqual(['utilities.reading', 'utilities.contract', 'utilities.switch'])
          return {
            items: [
              {
                id: 'p1',
                kind: 'utilities.reading',
                riskClass: RiskClass.C2,
                params: {
                  readings: [
                    {
                      meter_id: 'm1',
                      op: 'set',
                      read_on: '2026-03-19',
                      value: '10984',
                      kind: 'actual',
                      source: 'letter',
                    },
                    { meter_id: 'm1', op: 'remove', read_on: '2026-01-01' },
                  ],
                },
                diff: [
                  {
                    entity: 'utility_meter',
                    id: 'm1',
                    label: 'Strom …4711 · 19.03.2026',
                    field: 'value',
                    before: '',
                    after: '10984',
                    shared: true,
                  },
                  {
                    entity: 'utility_meter',
                    id: 'm1',
                    label: 'Strom …4711 · 19.03.2026',
                    field: 'source',
                    before: '',
                    after: 'letter',
                    shared: true,
                  },
                ],
                diffRecords: 1,
              },
            ],
          }
        },
      }),
    )
    renderApp({ modules: [utilitiesModule], path: '/utilities', transport })
    const plans = await screen.findByTestId('utl-proposals')
    expect(within(plans).getByText('Показания счётчиков')).toBeInTheDocument()
    const lead = await within(plans).findByTestId('reading-lead')
    await waitFor(() =>
      expect(lead).toHaveTextContent(
        /Электричество · 9TST4711 · 19\.03\.2026: 10\s984 кВт·ч · \+400 кВт·ч с 15\.03\.2026/,
      ),
    )
    expect(lead).toHaveTextContent('Электричество · 9TST4711 · 01.01.2026: убрать показание')
    expect(within(plans).getByText('Strom …4711 · 19.03.2026')).toBeInTheDocument()
    expect(within(plans).getByText('Показание')).toBeInTheDocument()
    expect(within(plans).getByText('из письма')).toBeInTheDocument()
  })
})
