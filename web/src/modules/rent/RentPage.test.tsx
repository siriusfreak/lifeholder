import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { components } from '../../api/gen/rent.ts'
import { cancelIn, confirmIn } from '../../test/confirm.ts'
import { meInEnglish } from '../../test/identity.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import rentModule from './index.ts'

type S = components['schemas']
type Lease = S['Lease']
type Request = S['Request']
type Statement = S['Statement']
type Overview = S['Overview']

setupMswServer()

function request(over: Partial<Request> = {}): Request {
  return {
    id: 'q1',
    lease_id: 'l1',
    kind: '558',
    received_on: '2025-11-20',
    requested_rent: '960.00',
    basis: 'mietspiegel',
    decision: 'open',
    note: '',
    is_mine: true,
    check: {
      kind: '558',
      current: '880.00',
      requested: '960.00',
      increase: '80.00',
      increase_pct: '9.1',
      reply_by: '2026-01-31',
      sue_by: '2026-04-30',
      owed_from: '2026-02-01',
      last_change: '2024-06-01',
      cap_pct: '15',
      cap_reduced: true,
      cap_base: '800.00',
      cap_base_date: '2023-02-01',
      cap_limit: '920.00',
      requested_per_m2: '13.71',
      ref_per_m2: '13.50',
      ref_source: 'mid',
      ref_limit: '945.00',
      allowed: '920.00',
      void: false,
      issues: ['over_cap', 'over_ref'],
    },
    ...over,
  }
}

function lease(over: Partial<Lease> = {}): Lease {
  return {
    id: 'l1',
    status: 'active',
    title: 'Musterstraße 1',
    landlord: 'Hausverwaltung Muster',
    landlord_address: '',
    landlord_iban: 'DE89370400440532013000',
    tenant_names: '',
    property_address: '',
    city: 'berlin',
    start_on: '2022-03-01',
    area_m2: '70.00',
    rent_kind: 'standard',
    mietspiegel: { edition: 'Berliner Mietspiegel 2026', field: 'H4', mid: '13.50' },
    new_build: false,
    modernised: false,
    source: 'manual',
    note: '',
    is_shared: true,
    is_mine: true,
    steps: [
      {
        id: 's1',
        lease_id: 'l1',
        from: '2022-03-01',
        net: '800.00',
        kind: 'start',
        status: 'confirmed',
        source: 'manual',
        note: '',
        is_shared: true,
        is_mine: true,
      },
      {
        id: 's2',
        lease_id: 'l1',
        from: '2025-07-01',
        gross: '1080.00',
        kind: 'unknown',
        status: 'proposed',
        source: 'bank',
        note: '',
        is_shared: true,
        is_mine: true,
      },
    ],
    requests: [request()],
    outlook: { current: '880.00', per_m2: '12.57', cap_pct: '15', issues: [] },
    mpb: {
      applies: true,
      reason: '',
      start_rent: '800.00',
      limit: '770.00',
      over: true,
      excess: '30.00',
      ruege_by: '2024-09-01',
      issues: ['mpb_over', 'ruege_late'],
    },
    ...over,
  }
}

function statement(over: Partial<Statement> = {}): Statement {
  return {
    id: 'st1',
    lease_id: 'l1',
    document_id: 'd1',
    source: 'document',
    title: 'Betriebskostenabrechnung 2024',
    period_from: '2024-01-01',
    period_to: '2024-12-31',
    received_on: '2025-09-15',
    lines: [{ cat: 'heizung', label: 'Heizkosten nach Wohnfläche', amount: '1400.00' }],
    lines_manual: false,
    heating_mode: 'flat',
    heating_manual: false,
    remote_readable: 'unknown',
    monthly_info: 'unknown',
    balance: '234.00',
    is_shared: false,
    is_mine: true,
    check: {
      months: 12,
      area: '70.00',
      benchmark: 'Berliner Betriebskostenübersicht 2026 (Abrechnungsjahr 2024)',
      cats: [
        {
          cat: 'heizung',
          amount: '1400.00',
          per_m2_month: '1.67',
          mean: '1.13',
          upper: '1.82',
          flag: 'above_avg',
        },
        { cat: 'verwaltung', amount: '60.00', per_m2_month: '0.07', flag: 'not_allowed' },
      ],
      total: '1460.00',
      heating_total: '1400.00',
      heat_cut_pct: '15',
      heat_cut: '210.00',
      heat_cut_maybe: false,
      not_allowed: '60.00',
      objection_by: '2026-09-15',
      flags: ['above_avg', 'not_allowed'],
    },
    ...over,
  }
}

function overview(): Overview {
  return { leases: [lease()], statements: [statement()], unmatched: [] }
}

describe('RentPage', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2025-11-25T09:00:00'))
  })
  afterEach(() => vi.useRealTimers())

  it('puts what needs doing on top: the letter to answer, the bank step, the objection', async () => {
    const steps: unknown[] = []
    server.use(
      http.get('*/api/rent', () => HttpResponse.json(overview())),
      http.put('*/api/rent/steps/:id', async ({ request: r, params }) => {
        steps.push({ id: params.id, ...((await r.json()) as object) })
        return HttpResponse.json(lease().steps[1])
      }),
    )
    const { user } = renderApp({ modules: [rentModule], path: '/rent' })
    const actions = await screen.findByTestId('rent-actions')
    expect(actions).toHaveTextContent('Mieterhöhung (§558): новая Kaltmiete 960,00')
    expect(actions).toHaveTextContent('до 31.01.2026')
    expect(actions).toHaveTextContent('Сумма в банке изменилась с 01.07.2025')
    expect(actions).toHaveTextContent('Betriebskostenabrechnung 2024: можно возразить')
    // Warmmiete: the Kaltmiete now and no advances entered.
    expect(screen.getByTestId('rent-current')).toHaveTextContent('880,00')
    // Mietpreisbremse: over, but 30 months passed.
    expect(screen.getByTestId('rent-mpb')).toHaveTextContent('Прошло больше 30 месяцев')

    // The bank's step: name it as a §560 change in its form.
    await user.click(within(actions).getByRole('button', { name: 'Разобрать' }))
    const form = await screen.findByTestId('rent-step-form')
    expect(form).toHaveTextContent(/в банке 1\s?080,00/)
    await user.click(within(form).getByRole('button', { name: /Причина/ }))
    await user.click(await screen.findByRole('option', { name: 'аванс Betriebskosten §560' }))
    await user.click(within(form).getByRole('button', { name: 'Подтвердить' }))
    await waitFor(() =>
      expect(steps).toContainEqual({ id: 's2', from: '2025-07-01', kind: '560', gross: '1080.00' }),
    )
  })

  it('shows the checks of the landlord letter and the Kaltmiete history', async () => {
    server.use(http.get('*/api/rent', () => HttpResponse.json(overview())))
    renderApp({ modules: [rentModule], path: '/rent?view=increases' })
    const req = await screen.findByTestId('rent-request')
    expect(within(req).getByTestId('rent-reply-by')).toHaveTextContent('Ответить до 31.01.2026')
    expect(req).toHaveTextContent('Kappungsgrenze 15 %: от 800,00')
    expect(req).toHaveTextContent('не больше 920,00')
    expect(within(req).getByTestId('rent-allowed')).toHaveTextContent('920,00')
    const rows = within(screen.getByTestId('rent-steps')).getAllByTestId('rent-step')
    // Newest first: the bank's step waits to be named.
    expect(rows[0]).toHaveTextContent('из банка — что это было?')
    expect(rows[1]).toHaveTextContent('01.03.2022')
    expect(rows[1]).toHaveTextContent('800,00')
  })

  it('opens a statement in its drawer and says one without lines has none', async () => {
    const { objection_by: _o, ...undated } = statement().check
    const bare = statement({
      id: 'st2',
      title: 'Heizkosten 2023',
      period_from: '2023-01-01',
      period_to: '2023-12-31',
      lines: [],
      check: { ...undated, cats: [], total: '0.00', flags: [] },
    })
    server.use(
      http.get('*/api/rent', () =>
        HttpResponse.json({ leases: [lease()], statements: [statement(), bare], unmatched: [] }),
      ),
    )
    const { user } = renderApp({ modules: [rentModule], path: '/rent?view=nk' })
    // The year's lines, grouped, on the page.
    const lines = await screen.findByTestId('rent-lines')
    expect(within(lines).getByTestId('rent-cat-verwaltung')).toHaveTextContent('не Betriebskosten')
    // A group's sum stands under the year, not under «€/м² мес.».
    const header = [...lines.querySelectorAll('thead th')].map((th) => th.textContent)
    const group = within(lines)
      .getAllByRole('row')
      .find((r) => r.dataset.testid?.startsWith('rent-group-'))
    const cells = [...(group?.querySelectorAll('td') ?? [])].map((td) => td.textContent)
    expect(cells).toHaveLength(header.length)
    const year = header.indexOf('2024')
    expect(cells[year]).toMatch(/\d/)
    expect(cells[header.length - 1]).toBe('')
    const rows = within(screen.getByTestId('rent-statements')).getAllByTestId('rent-statement')
    expect(rows).toHaveLength(2)
    await user.click(within(rows[0] as HTMLElement).getByText('Betriebskostenabrechnung 2024'))
    const drawer = await screen.findByTestId('rent-st-drawer')
    expect(within(drawer).getByTestId('rent-heat-cut')).toHaveTextContent('15 %')
    expect(within(drawer).getByTestId('rent-heat-cut')).toHaveTextContent('210,00')
    expect(within(drawer).getByTestId('rent-objection-by')).toHaveTextContent('15.09.2026')
    expect(drawer).toHaveTextContent('Nachzahlung 234,00')

    await user.click(within(rows[1] as HTMLElement).getByText('Heizkosten 2023'))
    await user.click(await screen.findByRole('tab', { name: /Статьи/ }))
    expect(await screen.findByTestId('rent-st-nolines')).toHaveTextContent(
      'строки расчёта не распознаны',
    )
    expect(screen.queryByTestId('scope-switcher')).toBeNull()
  })

  it('deletes a tenancy, a step, a request and a statement only after the dialog', async () => {
    const deleted: string[] = []
    server.use(
      http.get('*/api/rent', () => HttpResponse.json(overview())),
      http.delete('*/api/rent/:what/:id', ({ params }) => {
        deleted.push(`${params.what}/${params.id}`)
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderApp({ modules: [rentModule], path: '/rent' })
    const card = await screen.findByTestId('rent-lease-l1')
    await user.click(within(card).getByTestId('rent-delete'))
    await cancelIn(user, 'Удалить договор «Musterstraße 1»?')
    expect(deleted).toEqual([])
    await user.click(within(card).getByTestId('rent-delete'))
    await confirmIn(
      user,
      'Удалить договор «Musterstraße 1»?',
      'Удалить',
      'История Kaltmiete и требования о повышении удалятся вместе с ним; расчёты Nebenkosten и документы останутся.',
    )
    await waitFor(() => expect(deleted).toEqual(['leases/l1']))

    await user.click(screen.getByRole('radio', { name: /Повышения/ }))
    const steps = await screen.findByTestId('rent-steps')
    await user.click(within(steps).getByRole('button', { name: 'Действия' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Удалить' }))
    await confirmIn(user, 'Удалить ступень с 01.03.2022?', 'Удалить')
    await waitFor(() => expect(deleted).toContain('steps/s1'))

    const req = screen.getByTestId('rent-request')
    await user.click(within(req).getByRole('button', { name: 'Удалить' }))
    await confirmIn(user, 'Удалить требование от 20.11.2025?', 'Удалить')
    await waitFor(() => expect(deleted).toContain('requests/q1'))

    await user.click(screen.getByRole('radio', { name: /Nebenkosten/ }))
    await user.click(await screen.findByText('Betriebskostenabrechnung 2024'))
    const drawer = await screen.findByTestId('rent-st-drawer')
    await user.click(within(drawer).getByRole('button', { name: 'Удалить' }))
    await confirmIn(user, 'Удалить расчёт Nebenkosten?', 'Удалить')
    await waitFor(() => expect(deleted).toContain('statements/st1'))
    expect(deleted).toHaveLength(4)
  })

  it('creates a tenancy with Mietspiegel values in English', async () => {
    let created: unknown
    meInEnglish()
    server.use(
      http.get('*/api/rent', () =>
        HttpResponse.json({ leases: [], statements: [], unmatched: [] }),
      ),
      http.post('*/api/rent/leases', async ({ request: r }) => {
        created = await r.json()
        return HttpResponse.json(lease(), { status: 201 })
      }),
    )
    const { user } = renderApp({ modules: [rentModule], path: '/rent', locale: 'en' })
    expect(await screen.findByTestId('rent-empty')).toHaveTextContent('No tenancy yet')
    await user.click(screen.getByTestId('rent-add'))
    const form = await screen.findByTestId('rent-form')
    await user.type(within(form).getByLabelText(/^Name/), 'Flat')
    await user.type(within(form).getByLabelText(/^Area, m²/), '70.5')
    await user.type(within(form).getByLabelText(/^Net rent at the start/), '1,050.00')
    await user.type(within(form).getByLabelText(/^Mean/), '13.50')
    await user.type(within(form).getByLabelText(/^Landlord's IBAN/), 'de89 3704 0044 0532 0130 00')
    await user.click(within(form).getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(created).toMatchObject({
        title: 'Flat',
        area_m2: '70.5',
        start_rent: '1050.00',
        landlord_iban: 'DE89370400440532013000',
        mietspiegel: { mid: '13.50' },
        city: 'berlin',
        rent_kind: 'standard',
        is_shared: true,
      }),
    )
  })

  it('keeps the tenancy’s contract and document when it is edited', async () => {
    let put: unknown
    const linked = lease({
      contract_id: '7266b42c-0000-4000-8000-000000000001',
      document_id: '7266b42c-0000-4000-8000-000000000002',
    })
    server.use(
      http.get('*/api/rent', () =>
        HttpResponse.json({ leases: [linked], statements: [], unmatched: [] }),
      ),
      http.put('*/api/rent/leases/:id', async ({ request: r }) => {
        put = await r.json()
        return HttpResponse.json(linked)
      }),
    )
    const { user } = renderApp({ modules: [rentModule], path: '/rent' })
    await user.click(await screen.findByTestId('rent-edit', {}, { timeout: 5000 }))
    const form = await screen.findByTestId('rent-form')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() =>
      expect(put).toMatchObject({
        title: 'Musterstraße 1',
        contract_id: '7266b42c-0000-4000-8000-000000000001',
        document_id: '7266b42c-0000-4000-8000-000000000002',
      }),
    )
  })

  it('writes the area and the percentages in the UI’s language and adds a first Kaltmiete', async () => {
    const bare = lease({
      steps: [],
      outlook: { per_m2: '', cap_pct: '15', issues: [] } as never,
      requests: [request({ check: { ...request().check, increase_pct: '14.30' } as never })],
    })
    server.use(
      http.get('*/api/rent', () =>
        HttpResponse.json({ leases: [bare], statements: [], unmatched: [] }),
      ),
    )
    const { user } = renderApp({ modules: [rentModule], path: '/rent' })
    const hint = await screen.findByTestId('rent-no-kalt', {}, { timeout: 5000 })
    expect(screen.getAllByText('70,00 м²').length).toBeGreaterThan(0)
    await user.click(within(hint).getByRole('button', { name: 'Добавить Kaltmiete' }))
    expect(await screen.findByTestId('rent-step-form')).toBeInTheDocument()
    await user.click(
      within(screen.getByTestId('rent-step-form')).getByRole('button', { name: 'Отмена' }),
    )
    await user.click(screen.getByRole('radio', { name: /Повышения/ }))
    expect((await screen.findAllByText(/14,3 %/)).length).toBeGreaterThan(0)
    expect(screen.queryByText(/14\.30 %/)).not.toBeInTheDocument()
  })

  it('shows the area in m² in English', async () => {
    meInEnglish()
    server.use(
      http.get('*/api/rent', () =>
        HttpResponse.json({ leases: [lease()], statements: [], unmatched: [] }),
      ),
    )
    renderApp({ modules: [rentModule], path: '/rent', locale: 'en' })
    expect((await screen.findAllByText('70.00 m²', {}, { timeout: 5000 })).length).toBeGreaterThan(
      0,
    )
    expect(screen.queryByText(/м²/)).not.toBeInTheDocument()
  })

  it('does not send a German-typed «1.200» rent as 1.20 €', async () => {
    let posted = 0
    server.use(
      http.get('*/api/rent', () =>
        HttpResponse.json({ leases: [], statements: [], unmatched: [] }),
      ),
      http.post('*/api/rent/leases', () => {
        posted++
        return HttpResponse.json(lease(), { status: 201 })
      }),
    )
    const { user } = renderApp({ modules: [rentModule], path: '/rent' })
    await screen.findByTestId('rent-empty')
    await user.click(screen.getByTestId('rent-add'))
    const form = await screen.findByTestId('rent-form')
    await user.type(within(form).getByLabelText(/^Название/), 'Квартира')
    await user.type(within(form).getByLabelText(/^Kaltmiete на начало/), '1.200')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    expect(await within(form).findByText('Введите сумму, например 12,50')).toBeInTheDocument()
    expect(posted).toBe(0)
  })
})
