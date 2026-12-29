import { screen, waitFor, within } from '@testing-library/react'
import type { UserEvent } from '@testing-library/user-event'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import type { components } from '../../../api/gen/pension.ts'
import { cancelIn, confirmIn } from '../../../test/confirm.ts'
import { meInEnglish } from '../../../test/identity.ts'
import { server, setupMswServer } from '../../../test/msw.ts'
import { renderApp } from '../../../test/renderApp.tsx'
import pensionModule from './index.ts'

setupMswServer()

// The REST shape of the overview: the page reads lifeholder.pension.v1, which the test transport
// answers from these MSW handlers (test/restBacked.ts).
type Overview = components['schemas']['Overview']

const S1 = '00000000-0000-4000-8000-00000000d001'
const S2 = '00000000-0000-4000-8000-00000000d002'
const P1 = '00000000-0000-4000-8000-00000000d003'
const P2 = '00000000-0000-4000-8000-00000000d004'
const D1 = '00000000-0000-4000-8000-00000000d005'

function overview(over: Partial<Overview> = {}): Overview {
  return {
    profile: {
      birth_date: '1987-03-22',
      target_mode: 'share',
      target_share: '0.800',
      future_mode: 'auto',
      foreign_countries: ['PL', 'GE'],
      foreign_reported: false,
      info_reminder: true,
      saved: true,
    },
    statements: [
      {
        id: S2,
        kind: 'renteninformation',
        issued_on: '2026-06-12',
        entitlement: '497.43',
        projected: '1874.90',
        disability: '963.41',
        entgeltpunkte: '12.1949',
        ep_delta: '1.2100',
        retirement_on: '2054-04-01',
        contributions: [{ year: 2025, employee: '5902.30', employer: '5902.30' }],
        status: 'parsed',
        edited: false,
        from_document: true,
        document_id: D1,
        periods_count: 0,
      },
      {
        id: S1,
        kind: 'renteninformation',
        issued_on: '2025-06-01',
        entitlement: '540.00',
        contributions: [],
        status: 'manual',
        edited: true,
        from_document: false,
        periods_count: 0,
      },
    ],
    periods: [
      {
        from: '2015-09-01',
        to: '2019-12-31',
        kind: 'contribution',
        label: 'Pflichtbeitragszeit Beschäftigung',
        country: '',
      },
    ],
    gaps: {
      findings: [
        {
          kind: 'contribution_mismatch',
          months: 0,
          year: 2025,
          drv: '5902.30',
          payroll: '6120.40',
        },
        { kind: 'verlauf_gap', months: 2, from: '2020-01-01', to: '2020-02-01' },
        { kind: 'foreign_unreported', months: 0, country: 'PL', regime: 'eu' },
      ],
      has_verlauf: true,
      cutoff: '2025-12-01',
      waiting_months: 133,
      waiting_needed: 60,
      contribution_months: 133,
    },
    info: {
      status: 'ok',
      kind: 'renteninformation',
      latest_on: '2026-06-12',
      next_due: '2027-06-12',
      age: 39,
      interval_months: 12,
    },
    projection: {
      retirement_on: '2054-04-01',
      retirement_from: 'statement',
      years_left: '28.25',
      ep_now: '12.1949',
      ep_now_from: 'entitlement',
      ep_per_year: '1.9521',
      ep_per_year_from: 'payroll',
      ep_now_unknown: false,
      ep_at_retirement: '67.3417',
      rentenwert: '42.52',
      gross: '2863.37',
      net: '2492.56',
      products: [{ product_id: P1, monthly: '150.00', estimated: false }],
      products_total: '150.00',
      target: '3600.00',
      target_from: 'share',
      net_pay_median: '4500.00',
      total: '2642.56',
      gap: '957.44',
      statement_projected: '1874.90',
    },
    products: [
      {
        id: P1,
        kind: 'riester',
        name: 'Riester-Rente',
        provider: 'Allianz',
        source: 'register',
        monthly_contribution: '100.00',
        expected_monthly: '150.00',
        status: 'active',
      },
    ],
    countries: [
      { code: 'PL', regime: 'eu' },
      { code: 'GE', regime: 'none' },
    ],
    params: {
      rentenwert: '42.52',
      rentenwert_from: '2026-07-01',
      rentenwert_source: 'RWBestV 2026',
      average_wage: '51944',
      average_wage_year: 2026,
      average_wage_provisional: true,
      bbg_year: '101400',
      employee_rate: '0.093',
      deductions: '0.1295',
      real_return: '0.010',
      payout_rate: '0.035',
    },
    ...over,
  }
}

// A kit date field: its day segment, then the digits (dd mm yyyy).
async function typeDate(user: UserEvent, field: HTMLElement, ddmmyyyy: string) {
  const [day] = within(field).getAllByRole('spinbutton')
  await user.click(day as HTMLElement)
  await user.keyboard(ddmmyyyy)
}

describe('PensionPage', () => {
  it('shows the projection, the letters, the gap check and corrects a letter and a product', async () => {
    const added: unknown[] = []
    const patched: unknown[] = []
    server.use(
      http.get('*/api/pension/overview', () => HttpResponse.json(overview())),
      http.post('*/api/pension/statements', async ({ request }) => {
        added.push(await request.json())
        return HttpResponse.json(overview().statements[1], { status: 201 })
      }),
      http.patch('*/api/pension/statements/:id', async ({ request, params }) => {
        patched.push({ id: params.id, ...((await request.json()) as object) })
        return HttpResponse.json(overview().statements[0])
      }),
      http.patch('*/api/pension/products/:id', async ({ request, params }) => {
        patched.push({ id: params.id, ...((await request.json()) as object) })
        return HttpResponse.json(overview().products[0])
      }),
    )
    const { user } = renderApp({ modules: [pensionModule], path: '/plan/pension' })
    const kpis = await screen.findByTestId('pension-kpis')
    expect(within(kpis).getByTestId('pension-gap')).toHaveTextContent('957,44')
    expect(kpis).toHaveTextContent('Rentenlücke')
    expect(within(kpis).getByTestId('pension-total')).toHaveTextContent('642,56')
    const sum = screen.getByTestId('pension-summary')
    expect(sum).toHaveTextContent('Цель (80 % от нетто')
    expect(sum).toHaveTextContent('по расчётным листкам')
    expect(screen.getByTestId('pension-info')).toHaveTextContent('12.06.2027')

    const st = screen.getByTestId('pension-statements')
    const rows = within(st).getAllByTestId('pension-statement')
    expect(rows).toHaveLength(2)
    expect(within(rows[0] as HTMLElement).getByTestId('pension-ep-delta')).toHaveTextContent(
      '+1,21',
    )

    const gaps = screen.getByTestId('pension-gaps')
    const findings = within(gaps).getByTestId('pension-findings')
    expect(findings).toHaveTextContent('2025: DRV')
    expect(findings).toHaveTextContent('Пробел в Verlauf 01.2020–02.2020 (2 мес.)')
    expect(within(gaps).getByTestId('pension-countries')).toHaveTextContent('§210 Abs. 1 Nr. 1')
    expect(gaps).toHaveTextContent('allgemeine Wartezeit (60 месяцев, §50 SGB VI) выполнена')

    // Correct the parsed letter's entitlement: its drawer, then the form.
    await user.click(
      within(rows[0] as HTMLElement).getByRole('button', { name: /Renteninformation/ }),
    )
    const drawer = await screen.findByTestId('pension-statement-drawer')
    expect(drawer).toHaveTextContent('Взносы за 2025')
    expect(within(drawer).getByTestId('pension-statement-document')).toHaveAttribute(
      'href',
      `/papers/documents/${D1}`,
    )
    await user.click(within(drawer).getByTestId('pension-statement-edit'))
    const form = await screen.findByTestId('pension-statement-form')
    const ent = within(form).getByLabelText(/Уже заработано/)
    await user.clear(ent)
    await user.type(ent, '501,20')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() =>
      expect(patched).toContainEqual({
        id: S2,
        issued_on: '2026-06-12',
        entitlement: '501.20',
        projected: '1874.90',
        entgeltpunkte: '12.1949',
        retirement_on: '2054-04-01',
      }),
    )
    await waitFor(() => expect(screen.queryByTestId('pension-statement-form')).toBeNull())

    // Add one by hand.
    await user.click(screen.getByTestId('pension-statement-add'))
    const addForm = await screen.findByTestId('pension-statement-form')
    await typeDate(user, within(addForm).getByRole('group', { name: /^Дата/ }), '01062024')
    await user.type(within(addForm).getByLabelText(/Уже заработано/), '480')
    await user.click(within(addForm).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() =>
      expect(added).toContainEqual({
        kind: 'renteninformation',
        issued_on: '2024-06-01',
        entitlement: '480',
      }),
    )

    // Enter the Standmitteilung's pension of the Riester product.
    const prod = screen.getByTestId('pension-products')
    expect(prod).toHaveTextContent('150,00')
    await user.click(within(prod).getByRole('button', { name: /Riester-Rente/ }))
    const pdrawer = await screen.findByTestId('pension-product-drawer')
    await user.click(within(pdrawer).getByTestId('pension-product-edit'))
    const pform = await screen.findByTestId('pension-product-form')
    const exp = within(pform).getByLabelText(/Пенсия по Standmitteilung/)
    await user.clear(exp)
    await user.type(exp, '175')
    await user.click(within(pform).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() =>
      expect(patched).toContainEqual({
        id: P1,
        kind: 'riester',
        name: 'Riester-Rente',
        provider: 'Allianz',
        monthly_contribution: '100.00',
        expected_monthly: '175',
        capital: '',
      }),
    )
  })

  it('deletes a letter entered by hand only after the dialog', async () => {
    const deleted: string[] = []
    server.use(
      http.get('*/api/pension/overview', () => HttpResponse.json(overview())),
      http.delete('*/api/pension/statements/:id', ({ params }) => {
        deleted.push(String(params.id))
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderApp({
      modules: [pensionModule],
      path: `/plan/pension?statement=${S1}`,
    })
    const drawer = await screen.findByTestId('pension-statement-drawer')
    const del = within(drawer).getByRole('button', { name: 'Удалить' })
    await user.click(del)
    await cancelIn(user, 'Удалить Renteninformation от 01.06.2025?')
    expect(deleted).toEqual([])
    await user.click(del)
    await confirmIn(user, 'Удалить Renteninformation от 01.06.2025?', 'Удалить')
    await waitFor(() => expect(deleted).toEqual([S1]))
  })

  it('hides a found product with an undo, deletes a manual one after the dialog', async () => {
    const patched: unknown[] = []
    const deleted: string[] = []
    const base = overview()
    const found = base.products[0] as Overview['products'][number]
    const manual = { ...found, id: P2, name: 'Sparplan', source: 'manual' as const }
    server.use(
      http.get('*/api/pension/overview', () =>
        HttpResponse.json({ ...base, products: [found, manual] }),
      ),
      http.delete('*/api/pension/products/:id', ({ params }) => {
        deleted.push(String(params.id))
        return new HttpResponse(null, { status: 204 })
      }),
      http.patch('*/api/pension/products/:id', async ({ request, params }) => {
        patched.push({ id: params.id, ...((await request.json()) as object) })
        return HttpResponse.json(found)
      }),
    )
    const { user } = renderApp({ modules: [pensionModule], path: `/plan/pension?product=${P1}` })
    const drawer = await screen.findByTestId('pension-product-drawer')

    // Found in the register: hidden at once, «Отменить» in the toast brings it back.
    await user.click(within(drawer).getByRole('button', { name: 'Скрыть' }))
    await waitFor(() => expect(deleted).toEqual([P1]))
    expect(screen.queryByRole('alertdialog', { name: /Удалить/ })).not.toBeInTheDocument()
    const toast = await screen.findByRole('alertdialog', { name: /Скрыто: «Riester-Rente»/ })
    await user.click(within(toast).getByRole('button', { name: 'Отменить' }))
    await waitFor(() => expect(patched).toEqual([{ id: P1, dismissed: false }]))

    // Entered by hand: asked first.
    const rows = screen.getAllByTestId('pension-product')
    await user.click(within(rows[1] as HTMLElement).getByRole('button', { name: /Sparplan/ }))
    const manualDrawer = await screen.findByTestId('pension-product-drawer')
    await waitFor(() => expect(manualDrawer).toHaveTextContent('Sparplan'))
    await user.click(within(manualDrawer).getByRole('button', { name: 'Удалить' }))
    await confirmIn(user, 'Удалить «Sparplan»?', 'Удалить')
    await waitFor(() => expect(deleted).toEqual([P1, P2]))
  })

  it('flags a letter of someone else and says when letters stop', async () => {
    const base = overview()
    const [first, ...rest] = base.statements
    server.use(
      http.get('*/api/pension/overview', () =>
        HttpResponse.json(
          overview({
            statements: [
              {
                ...(first as (typeof base.statements)[number]),
                status: 'review',
                other_person: true,
              },
              ...rest,
            ],
            info: { status: 'ended', kind: 'renteninformation', interval_months: 12 },
          }),
        ),
      ),
    )
    renderApp({ modules: [pensionModule], path: '/plan/pension' })
    const st = await screen.findByTestId('pension-statements')
    expect(screen.getByTestId('pension-info')).toHaveTextContent('Regelaltersgrenze')
    const rows = within(st).getAllByTestId('pension-statement')
    expect(rows[0]).toHaveTextContent('письмо другого человека')
    // The letter to check is the first thing to do.
    expect(screen.getByTestId('pension-actions')).toHaveTextContent('письмо другого человека')
    expect(screen.getByTestId('pension-countries')).toHaveTextContent(
      'Wartezeit для этого не важна',
    )
  })

  it('shows the empty state in English and saves the settings', async () => {
    let saved: unknown
    const { projection } = overview()
    meInEnglish()
    server.use(
      http.get('*/api/pension/overview', () =>
        HttpResponse.json(
          overview({
            statements: [],
            periods: [],
            products: [],
            countries: [],
            gaps: {
              findings: [],
              has_verlauf: false,
              waiting_months: 20,
              waiting_needed: 60,
              contribution_months: 20,
            },
            info: { status: 'due', kind: 'renteninformation', interval_months: 12 },
            projection: {
              years_left: '0',
              ep_per_year: '0',
              ep_per_year_from: 'none',
              ep_now_unknown: false,
              rentenwert: projection.rentenwert,
              products: [],
              products_total: '0.00',
            },
            profile: {
              target_mode: 'share',
              target_share: '0.800',
              future_mode: 'auto',
              foreign_countries: [],
              foreign_reported: false,
              info_reminder: true,
              saved: false,
            },
          }),
        ),
      ),
      http.put('*/api/pension/profile', async ({ request }) => {
        saved = await request.json()
        return HttpResponse.json(overview().profile)
      }),
    )
    const { user } = renderApp({ modules: [pensionModule], path: '/plan/pension', locale: 'en' })
    expect(await screen.findByTestId('pension-summary')).toHaveTextContent('Nothing to project yet')
    expect(screen.getByTestId('pension-info')).toHaveTextContent('No Renteninformation yet')
    // Due: the strip offers adding the letter.
    expect(screen.getByTestId('pension-actions')).toHaveTextContent('No Renteninformation yet')
    // Without a Versicherungsverlauf the months are the payslips' only, not «20 of 60».
    expect(screen.getByTestId('pension-gaps')).toHaveTextContent(
      'The payslips here show 20 contribution months',
    )
    expect(screen.getByTestId('pension-gaps')).not.toHaveTextContent('20 of 60')
    await user.click(screen.getByTestId('pension-settings'))
    const form = await screen.findByTestId('pension-settings-form')
    await typeDate(user, within(form).getByRole('group', { name: /^Birth date/ }), '22031987')
    await user.click(within(form).getByRole('button', { name: /Target/ }))
    await user.click(await screen.findByRole('option', { name: 'Amount a month' }))
    await user.type(within(form).getByLabelText(/^Amount, €/), '3000')
    await user.type(within(form).getByLabelText(/Countries/), 'pl, ge')
    await user.click(within(form).getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(saved).toEqual({
        birth_date: '1987-03-22',
        target_mode: 'amount',
        target_share: '0.800',
        target_amount: '3000',
        future_mode: 'auto',
        foreign_countries: ['PL', 'GE'],
        // false is the message's default: the RPC leaves it out.
        info_reminder: true,
      }),
    )
  })

  it('says the earned points are unknown instead of projecting from zero', async () => {
    // The server leaves out what it cannot compute.
    const { ep_now, ep_now_from, ep_at_retirement, gross, net, total, gap, ...known } =
      overview().projection
    server.use(
      http.get('*/api/pension/overview', () =>
        HttpResponse.json(overview({ projection: { ...known, ep_now_unknown: true } })),
      ),
    )
    renderApp({ modules: [pensionModule], path: '/plan/pension' })
    const sum = await screen.findByTestId('pension-summary')
    expect(within(sum).getByTestId('pension-ep-unknown')).toHaveTextContent('неизвестно')
    expect(within(sum).getByTestId('pension-points')).toHaveTextContent('сейчас неизвестно')
    expect(screen.queryByTestId('pension-gap')).toBeNull()
    expect(screen.queryByTestId('pension-total')).toBeNull()
  })

  it('offers adding a DRV letter when the points are unknown and there is none', async () => {
    const { ep_now, ep_now_from, ep_at_retirement, gross, net, total, gap, ...known } =
      overview().projection
    server.use(
      http.get('*/api/pension/overview', () =>
        HttpResponse.json(
          overview({
            statements: [],
            projection: {
              ...known,
              ep_now_unknown: true,
              ep_per_year: '0',
              ep_per_year_from: 'none',
            },
          }),
        ),
      ),
    )
    renderApp({ modules: [pensionModule], path: '/plan/pension' })
    const sum = await screen.findByTestId('pension-summary')
    const notice = within(sum).getByTestId('pension-ep-unknown')
    expect(notice).toHaveTextContent('писем DRV пока нет')
    expect(notice).not.toHaveTextContent('откройте Renteninformation')
    // No future points either: no "+0 a year" line.
    expect(within(sum).queryByTestId('pension-points')).toBeNull()
    expect(screen.queryByTestId('pension-gap')).toBeNull()
  })

  it('shows a Versicherungsverlauf without Renteninformation rows and periods without raw amounts', async () => {
    const base = overview()
    server.use(
      http.get('*/api/pension/overview', () =>
        HttpResponse.json(
          overview({
            statements: [
              {
                id: S1,
                kind: 'versicherungsverlauf',
                issued_on: '2026-03-01',
                contributions: [],
                status: 'review',
                edited: false,
                from_document: true,
                periods_count: 1,
              },
            ],
            periods: [
              {
                from: '2019-01-01',
                to: '2019-12-31',
                kind: 'contribution',
                label: '12.345,00 EUR - Beitragszeit mit Pflichtbeiträgen',
                earnings: '12345.00',
                country: '',
              },
            ],
            projection: base.projection,
          }),
        ),
      ),
    )
    const { user } = renderApp({ modules: [pensionModule], path: '/plan/pension' })
    const row = await screen.findByTestId('pension-statement')
    expect(within(row).queryByText(/EP/)).toBeNull()
    expect(screen.queryByTestId('scope-switcher')).toBeNull()
    const gaps = screen.getByTestId('pension-gaps')
    await user.click(within(gaps).getByText(/Versicherungsverlauf \(1\)/))
    expect(gaps).toHaveTextContent('Beitragszeit mit Pflichtbeiträgen · 12 345,00 €')
    expect(gaps).not.toHaveTextContent('12.345,00 EUR')
  })
})
