import { create } from '@bufbuild/protobuf'
import { act, screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import type { components } from '../../api/gen/payroll.ts'
import {
  PayslipSchema,
  PayslipStatus,
  WageBasisKind,
  WageBasisSchema,
  WageSummarySchema,
} from '../../gen/lifeholder/payroll/v1/payroll_pb.ts'
import { fakeEventSourceFactory } from '../../test/fakeEventSource.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import type { Transaction } from '../../test/restTypes.ts'
import { chooseScope } from '../../test/shell.ts'
import { financeServer } from '../money/financeTestServer.ts'
import { gapMonths, monthList, parseYear, sumAmounts, yearsOffered } from './queries.ts'

setupMswServer()

// The REST shapes of api/payroll.yaml: the page reads lifeholder.payroll.v1, which the test
// transport answers from these MSW handlers (test/restBacked.ts).
type Payslip = components['schemas']['Payslip']
type WageSummary = components['schemas']['WageSummary']
type SalaryMatch = components['schemas']['SalaryMatch']
type PayslipFix = components['schemas']['PayslipFix']

const year = new Date().getFullYear()
const ME = '00000000-0000-0000-0000-000000000001'
const SPOUSE = '00000000-0000-0000-0000-000000000002'
const id = (n: number) => `00000000-0000-4000-8000-${String(n).padStart(12, '0')}`
const P1 = id(1)
const P2 = id(2)
const D1 = id(11)
const TX = id(21)

function payslip(over: Partial<Payslip>): Payslip {
  const pid = over.id ?? P1
  return {
    id: pid,
    owner_id: ME,
    is_mine: true,
    visibility: 'private',
    document_id: D1,
    employer: 'Muster Software GmbH',
    period: `${year}-10`,
    currency: 'EUR',
    gross: '6528.00',
    lohnsteuer: '1051.25',
    net: '4123.78',
    payout: '3645.78',
    tax_class: 3,
    benefits: [],
    parser: 'datev',
    created_at: `${year}-11-01T08:00:00Z`,
    kind: 'regular',
    review: [],
    status: 'canonical',
    canonical_id: pid,
    copies: 0,
    covered: false,
    ...over,
  }
}

const summary: WageSummary = {
  person_id: ME,
  is_mine: true,
  employer: 'Muster Software GmbH',
  certificate: false,
  months: 10,
  payslip_months: 10,
  payslip_ids: [P1],
  basis: [
    {
      kind: 'payslips',
      from: 1,
      to: 10,
      months: [1, 2, 3, 4, 5, 6, 7, 8, 9, 10],
      gross: '63280.00',
    },
  ],
  needs_review: 0,
  duplicates: 0,
  gross: '63280.00',
  lohnsteuer: '10512.50',
  soli: '0.00',
  kirchensteuer: '841.00',
  rv_employee: '5885.00',
  kv_employee: '4823.40',
  pv_employee: '1157.70',
  av_employee: '822.60',
  bav: '2000.00',
  tax_class: 3,
  visibility: 'private',
}

function match(over: Partial<SalaryMatch>): SalaryMatch {
  return {
    payslip_id: P1,
    document_id: D1,
    person_id: ME,
    is_mine: true,
    employer: 'Muster Software GmbH',
    period: `${year}-10`,
    status: 'differs',
    transaction_id: TX,
    booking_date: `${year}-10-30`,
    expected: '3645.78',
    received: '3525.78',
    difference: '-120.00',
    bonus: false,
    manual: false,
    visibility: 'private',
    ...over,
  }
}

// An employer credit no payslip explains: no payslip, document, expected amount or difference.
function extra(): SalaryMatch {
  const {
    payslip_id: _p,
    document_id: _d,
    expected: _e,
    difference: _x,
    ...rest
  } = match({
    status: 'extra',
    transaction_id: id(23),
    received: '800.00',
    bonus: true,
    period: `${year}-11`,
    booking_date: `${year}-11-05`,
  })
  return rest
}

function handlers(
  slips: () => Payslip[],
  opts: { summaries?: WageSummary[]; matches?: () => SalaryMatch[] } = {},
) {
  return [
    http.get('*/api/payroll/payslips', () => HttpResponse.json(slips())),
    http.get('*/api/payroll/summary', () => HttpResponse.json(opts.summaries ?? [summary])),
    http.get('*/api/payroll/notices', () => HttpResponse.json([])),
    http.get('*/api/payroll/salary', () => HttpResponse.json(opts.matches?.() ?? [])),
    // The workday card is not under test here: it shows its error state.
    http.get('*/api/calendar/workdays', () =>
      HttpResponse.json({ type: 'about:blank', title: 'not found', status: 404 }, { status: 404 }),
    ),
  ]
}

describe('IncomePage', () => {
  it('opens from the old payroll filter and lists payslips per person with the year totals', async () => {
    server.use(
      ...handlers(() => [
        payslip({}),
        payslip({
          id: P2,
          period: `${year}-09`,
          parser: 'llm',
          is_mine: false,
          owner_id: SPOUSE,
          visibility: 'household',
        }),
      ]),
    )
    // The documents' old «Зарплата» filter lands here.
    const { router, user } = renderApp({ path: '/documents?filter=payroll' })
    await waitFor(() => expect(router.state.location.pathname).toBe('/plan/income'))

    const rows = await screen.findAllByTestId('payslip-row')
    expect(rows).toHaveLength(2)
    expect(rows[0]).toHaveTextContent('октябрь')
    expect(rows[0]).toHaveTextContent(/6\s528,00/)
    expect(rows[1]).toHaveTextContent('распознано моделью')
    expect(rows[1]).toHaveTextContent('партнёр')
    // Mine and the partner's apart.
    const list = screen.getByTestId('payslips')
    expect(list).toHaveTextContent('Мои')
    expect(list).toHaveTextContent('Партнёра')

    const card = await screen.findByTestId('payroll-summary')
    expect(card).toHaveTextContent('сумма 10 расчётных листов')
    // KV + PV + RV + AV, added exactly.
    expect(card).toHaveTextContent(/12\s688,70/)
    const kpis = screen.getByTestId('income-kpis')
    expect(kpis).toHaveTextContent(/63\s280,00/)
    expect(kpis).toHaveTextContent(/11\s353,50/)

    // A row opens the payslip's drawer, which links its document.
    await user.click(within(rows[0] as HTMLElement).getByRole('button', { name: /октябрь/ }))
    const drawer = await screen.findByTestId('payslip-drawer')
    expect(router.state.location.search).toContain(`open=payslip%3A${P1}`)
    expect(drawer).toHaveTextContent(/1\s051,25/)
    expect(within(drawer).getByTestId('payslip-document')).toHaveAttribute(
      'href',
      `/papers/documents/${D1}`,
    )
    // The partner's payslip cannot be corrected.
    await user.keyboard('j')
    await waitFor(() => expect(router.state.location.search).toContain(`open=payslip%3A${P2}`))
    expect(within(drawer).queryByTestId('payslip-fix-open')).toBeNull()
  })

  it('shows only the caller’s own year under «Мои»', async () => {
    const spouseSummary = { ...summary, person_id: SPOUSE, is_mine: false, employer: 'Beta AG' }
    server.use(...handlers(() => [payslip({})], { summaries: [summary, spouseSummary] }))
    const { user } = renderApp({ path: '/plan/income' })
    expect(await screen.findAllByTestId('payroll-summary')).toHaveLength(2)
    await chooseScope(user, /Мои/)
    await waitFor(() => expect(screen.getAllByTestId('payroll-summary')).toHaveLength(1))
    expect(screen.getByTestId('payroll-summary')).toHaveTextContent('Muster Software GmbH')
  })

  it('sums «Общие» on the server and shows no gaps there nor on the partner’s card', async () => {
    const asked: (string | null)[] = []
    const spouseSlip = payslip({
      id: P2,
      period: `${year}-01`,
      is_mine: false,
      owner_id: SPOUSE,
      visibility: 'household',
    })
    const spouseSummary = {
      ...summary,
      person_id: SPOUSE,
      is_mine: false,
      employer: 'Beta AG',
      payslip_ids: [P2],
      visibility: 'household' as const,
    }
    server.use(
      // The first handler of a path wins.
      http.get('*/api/payroll/summary', ({ request }) => {
        asked.push(new URL(request.url).searchParams.get('scope'))
        return HttpResponse.json([summary, spouseSummary])
      }),
      ...handlers(() => [payslip({}), spouseSlip]),
    )
    const { user } = renderApp({ path: '/plan/income' })
    const cards = await screen.findAllByTestId('payroll-summary')
    const partner = cards.find((c) => c.textContent?.includes('Beta AG')) as HTMLElement
    // January only: the partner's other months may be private, so no gap is named on their card.
    expect(within(partner).queryByTestId('payroll-gaps')).toBeNull()
    await chooseScope(user, /Общие/)
    await waitFor(() => expect(asked).toContain('household'))
    for (const c of screen.getAllByTestId('payroll-summary')) {
      expect(within(c).queryByTestId('payroll-gaps')).toBeNull()
    }
  })

  it('opens a payslip of another year from a link without its year', async () => {
    const old = payslip({ id: P2, period: `${year - 1}-12` })
    server.use(
      http.get('*/api/payroll/payslips', ({ request }) =>
        HttpResponse.json(
          new URL(request.url).searchParams.get('year') === String(year - 1)
            ? [old]
            : [payslip({})],
        ),
      ),
      ...handlers(() => [payslip({})]),
    )
    const { router } = renderApp({ path: `/plan/income?open=payslip:${P2}` })
    const drawer = await screen.findByTestId('payslip-drawer')
    expect(drawer).toHaveTextContent('декабрь')
    expect(new URLSearchParams(router.state.location.search).get('year')).toBe(String(year - 1))
  })

  it('shows the DATEV notice and dismisses it', async () => {
    let notices = [{ id: id(31), received_at: `${year}-10-30T07:00:00Z` }]
    const dismissed: string[] = []
    server.use(
      http.get('*/api/payroll/notices', () => HttpResponse.json(notices)),
      http.post('*/api/payroll/notices/:id/dismiss', ({ params }) => {
        dismissed.push(String(params.id))
        notices = []
        return new HttpResponse(null, { status: 204 })
      }),
      ...handlers(() => []),
    )
    const { user } = renderApp({ path: '/plan/income' })
    const notice = await screen.findByTestId('payroll-notice')
    expect(notice).toHaveTextContent('DATEV: новый расчётный лист')
    expect(within(notice).getByRole('link')).toHaveAttribute('href', 'https://apps.datev.de/ano')
    expect(await screen.findByTestId('payslips-empty')).toHaveTextContent(`За ${year} год`)
    const strip = screen.getByTestId('income-actions')
    await user.click(within(strip).getByRole('button', { name: 'Скрыть' }))
    await waitFor(() => expect(screen.queryByTestId('payroll-notice')).not.toBeInTheDocument())
    expect(dismissed).toEqual([id(31)])
  })

  it('refetches on payroll events and reports load errors', async () => {
    let slips: Payslip[] = []
    server.use(...handlers(() => slips))
    const { factory, instances } = fakeEventSourceFactory()
    renderApp({ path: '/plan/income', createEventSource: factory })
    await screen.findByTestId('payslips-empty')
    slips = [payslip({})]
    act(() => {
      instances[0]?.open()
      instances[0]?.emit(
        'notice',
        { kind: 'payroll.payslip_imported', subject_kind: 'payslip', subject_id: P1 },
        'e1',
      )
    })
    expect(await screen.findAllByTestId('payslip-row')).toHaveLength(1)

    server.use(
      http.get('*/api/payroll/payslips', () =>
        HttpResponse.json({ type: 'about:blank', title: 'Error', status: 500 }, { status: 500 }),
      ),
    )
    act(() => {
      instances[0]?.emit(
        'notice',
        { kind: 'document.updated', subject_kind: 'document', subject_id: D1 },
        'e2',
      )
    })
    expect(await screen.findByTestId('payslips-error')).toBeInTheDocument()
  })

  it('shows the salary credit per payslip, the one-off payments, and takes «всё верно»', async () => {
    let matches = [
      match({}),
      match({
        payslip_id: P2,
        period: `${year}-09`,
        status: 'matched',
        transaction_id: id(22),
        received: '3645.78',
        difference: '0.00',
        bonus: true,
      }),
      extra(),
    ]
    const puts: unknown[] = []
    server.use(
      ...handlers(() => [payslip({}), payslip({ id: P2, period: `${year}-09` })], {
        matches: () => matches,
      }),
      http.put('*/api/payroll/payslips/:id/salary', async ({ params, request }) => {
        puts.push({ id: params.id, body: await request.json() })
        matches = matches.map((m) =>
          m.payslip_id === params.id ? { ...m, status: 'dismissed', manual: true } : m,
        )
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderApp({ path: '/plan/income' })
    const rows = await screen.findAllByTestId('payslip-row')
    const oct = rows[0] as HTMLElement
    await within(oct).findByTestId('salary-differs')
    expect(within(rows[1] as HTMLElement).getByTestId('salary-matched')).toHaveTextContent('пришла')
    // The difference is something to do.
    expect(screen.getByTestId('income-actions')).toHaveTextContent(/разница\s−?-?120,00/)
    expect(await screen.findByTestId('salary-extra')).toHaveTextContent(/800,00/)

    await user.click(within(oct).getByRole('button', { name: /октябрь/ }))
    const drawer = await screen.findByTestId('payslip-drawer')
    await user.click(within(drawer).getByRole('tab', { name: /Зарплата/ }))
    const cell = await within(drawer).findByTestId('salary-cell')
    expect(cell).toHaveTextContent('другая сумма')
    expect(cell).toHaveTextContent(/разница\s-120,00/)
    expect(within(cell).getByTestId('salary-tx')).toHaveAttribute(
      'href',
      `/money?open=transaction%3A${TX}`,
    )
    await user.click(within(cell).getByTestId('salary-ok'))
    await waitFor(() => expect(puts).toEqual([{ id: P1, body: { action: 'dismiss' } }]))
    await within(drawer).findByTestId('salary-dismissed')
    expect(within(drawer).getByTestId('salary-auto')).toBeInTheDocument()
  })

  it('shows the payslip in the drawer of the salary credit', async () => {
    const t: Transaction = {
      id: TX,
      owner_id: ME,
      is_mine: true,
      visibility: 'private',
      account_id: id(41),
      account_name: 'Giro',
      booking_date: '2026-10-30',
      amount: { amount: '3525.78', currency: 'EUR' },
      counterparty: 'Muster Software GmbH',
      display_name: '',
      receipt_count: 0,
      purpose: 'Gehalt 10/2026',
      merchant: '',
      needs_review: false,
      is_transfer: false,
      source: 'enablebanking',
      created_at: '2026-10-30T10:00:00Z',
    }
    const asked: string[] = []
    const { transport } = financeServer({ transactions: [t] })
    server.use(
      http.get('*/api/payroll/salary/transactions/:id', ({ params }) => {
        asked.push(String(params.id))
        return HttpResponse.json([match({ period: '2026-10' })])
      }),
    )
    renderApp({ path: `/money?period=2026-10&open=transaction:${TX}`, transport })
    const drawer = await screen.findByTestId('tx-detail')
    const section = await within(drawer).findByTestId('tx-salary')
    expect(section).toHaveTextContent('Расчётный лист октябрь 2026')
    expect(section).toHaveTextContent(/3\s645,78/)
    expect(section).toHaveTextContent(/разница\s-120,00/)
    // The payslip opens on «Доходы».
    expect(within(section).getByTestId('tx-salary-doc')).toHaveAttribute(
      'href',
      `/plan/income?year=2026&open=payslip%3A${P1}`,
    )
    expect(asked).toEqual([TX])
  })
})

// Two LStB meeting inside June (01.01–15.06, 16.06–30.06), payslips Jul–Aug on top (July with a
// Sonderabrechnung); payslips differ from line 3 by 120 €; one misread payslip is left out.
const MAR = id(51)
const MAR_EN = id(52)
const MAR_OLD = id(53)
const JUL = id(54)
const JUL_S = id(55)
const OTHER = id(56)
const SEP = id(57)

function slip(over: Partial<Payslip>): Payslip {
  const pid = over.id ?? MAR
  return payslip({
    document_id: id(60),
    employer: 'Muster Werke GmbH',
    period: `${year}-03`,
    gross: '9550.00',
    tax_gross: '9500.00',
    lohnsteuer: '1700.00',
    net: '6896.70',
    payout: '6159.81',
    canonical_id: pid,
    ...over,
  })
}

const cloud: WageSummary = {
  person_id: ME,
  is_mine: true,
  employer: 'Muster Werke GmbH',
  certificate: true,
  months: 4,
  payslip_months: 2,
  basis: [
    {
      kind: 'certificate',
      from: 1,
      to: 6,
      months: [],
      gross: '50000.00',
      period_from: `${year}-01-01`,
      period_to: `${year}-06-15`,
    },
    {
      kind: 'certificate',
      from: 6,
      to: 6,
      months: [],
      gross: '7000.00',
      period_from: `${year}-06-16`,
      period_to: `${year}-06-30`,
    },
    { kind: 'payslips', from: 7, to: 8, months: [7, 8], gross: '19000.00' },
  ],
  needs_review: 1,
  duplicates: 2,
  mismatch: '-120.00',
  uncovered: '9000.00',
  uncovered_before: 2,
  derived_months: [9],
  gross: '76000.00',
  lohnsteuer: '13600.00',
  soli: '0.00',
  kirchensteuer: '0.00',
  rv_employee: '0.00',
  kv_employee: '0.00',
  pv_employee: '0.00',
  av_employee: '0.00',
  bav: '0.00',
  visibility: 'private',
  payslip_ids: [MAR, MAR_EN, MAR_OLD, JUL, JUL_S, SEP],
}

const slips: Payslip[] = [
  slip({ id: MAR, period: `${year}-03`, covered: true, copies: 2 }),
  slip({ id: MAR_EN, period: `${year}-03`, status: 'duplicate', canonical_id: MAR }),
  slip({
    id: MAR_OLD,
    period: `${year}-03`,
    status: 'replaced',
    canonical_id: MAR,
    gross: '9400.00',
  }),
  slip({ id: JUL, period: `${year}-07`, equity: '30000.00', gross: '39550.00' }),
  slip({
    id: JUL_S,
    period: `${year}-07`,
    kind: 'supplement',
    gross: '1000.00',
    tax_gross: '1000.00',
    net: '500.00',
  }),
  // Another employer's payslip: not in this summary's grid.
  slip({ id: OTHER, period: `${year}-10`, employer: 'Beta AG', is_mine: false, owner_id: SPOUSE }),
  slip({
    id: SEP,
    period: `${year}-09`,
    tax_gross: '95000.00',
    review: ['tax_gross_exceeds_gross'],
  }),
]

describe('wage basis', () => {
  function wageHandlers(fixes: { id: string; body: PayslipFix }[]) {
    return [
      ...handlers(() => slips, { summaries: [cloud] }),
      http.put('*/api/payroll/payslips/:id', async ({ params, request }) => {
        fixes.push({ id: String(params.id), body: (await request.json()) as PayslipFix })
        return new HttpResponse(null, { status: 204 })
      }),
    ]
  }

  it('shows the basis per employer, the months with their gaps and collapses copies', async () => {
    server.use(...wageHandlers([]))
    const { user } = renderApp({ path: '/plan/income' })
    const card = await screen.findByTestId('payroll-summary', {}, { timeout: 5000 })
    const certLines = within(card).getAllByTestId('wage-basis-certificate')
    expect(certLines[0]).toHaveTextContent('по Lohnsteuerbescheinigung 01.01–15.06')
    expect(certLines[1]).toHaveTextContent('по Lohnsteuerbescheinigung 16.06–30.06')
    expect(within(card).getByTestId('wage-basis-payslips')).toHaveTextContent(
      'по расчётным листкам 07–08',
    )
    expect(within(card).getByTestId('wage-mismatch')).toHaveTextContent(/120,00/)
    expect(within(card).getByTestId('wage-uncovered')).toHaveTextContent(/9\s000,00.*до месяца 02/)
    expect(within(card).getByTestId('wage-derived')).toHaveTextContent('Steuer-Brutto за 09')
    expect(within(card).getByTestId('wage-review')).toHaveTextContent('1')
    expect(within(card).getByTestId('wage-duplicates')).toHaveTextContent('2')

    const grid = within(card).getByTestId('months-grid')
    expect(within(grid).getByTestId('mg-3')).toHaveAttribute('data-covered')
    expect(within(grid).getByTestId('mg-copies-3')).toHaveTextContent('×3')
    expect(within(grid).getByTestId('mg-9')).toHaveAttribute('data-state', 'review')
    expect(within(grid).getByTestId('mg-12')).toHaveAttribute('data-state', 'empty')
    const bars = within(grid).getAllByTestId('mg-cert')
    expect(bars[0]).toHaveTextContent('LStB 01.01–15.06')
    expect(bars[1]).toHaveTextContent('LStB 16.06–30.06')
    // July: the regular payslip and the Sonderabrechnung next to it.
    expect(within(grid).getByTestId('mg-supplement-7')).toBeInTheDocument()
    expect(within(grid).getByTestId('mg-value-7')).toHaveTextContent(/^10\s500$/)
    expect(within(grid).getByTestId('mg-10')).toHaveAttribute('data-state', 'empty')

    // Only canonical payslips are rows; the March copies are in its drawer.
    const rows = await screen.findAllByTestId('payslip-row')
    expect(rows).toHaveLength(5)
    const march = rows.find((r) => r.textContent?.includes('март')) as HTMLElement
    expect(march).toHaveTextContent('копии: 2')
    await user.click(within(march).getByRole('button', { name: /март/ }))
    const drawer = await screen.findByTestId('payslip-drawer')
    await user.click(within(drawer).getByRole('tab', { name: /Копии/ }))
    const copies = within(drawer).getAllByTestId('payslip-copy-row')
    expect(copies).toHaveLength(2)
    expect(copies[0]).toHaveTextContent('копия')
    expect(copies[1]).toHaveTextContent('заменён')
    const july = rows.find((r) => r.textContent?.includes('июль')) as HTMLElement
    expect(within(july).getByTestId('payslip-equity')).toHaveTextContent(/RSU\/ESPP 30\s000,00/)
  })

  it('fixes a payslip: values, employer and month; copies too', async () => {
    const fixes: { id: string; body: PayslipFix }[] = []
    server.use(...wageHandlers(fixes))
    const { user } = renderApp({ path: '/plan/income' })
    const rows = await screen.findAllByTestId('payslip-row', {}, { timeout: 5000 })
    const sep = rows.find((r) => r.textContent?.includes('сентябрь')) as HTMLElement
    expect(within(sep).getByTestId('payslip-review')).toHaveAttribute(
      'title',
      'Steuer-Brutto больше брутто',
    )
    // The payslip to correct is the first thing to do.
    const strip = screen.getByTestId('income-actions')
    expect(strip).toHaveTextContent('Steuer-Brutto больше брутто')
    await user.click(within(strip).getByRole('button', { name: 'Исправить' }))
    const form = await screen.findByTestId('payslip-fix')
    const tg = within(form).getByLabelText(/^Steuer-Brutto/)
    await user.clear(tg)
    await user.type(tg, '9.500,00')
    await user.clear(within(form).getByLabelText(/^Soli/))
    const emp = within(form).getByLabelText(/^Работодатель/)
    await user.clear(emp)
    await user.type(emp, 'Muster Werke AG')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(fixes).toHaveLength(1))
    expect(fixes[0]).toEqual({
      id: SEP,
      body: {
        gross: '9550.00',
        net: '6896.70',
        tax_gross: '9500.00',
        lohnsteuer: '1700.00',
        payout: '6159.81',
        employer: 'Muster Werke AG',
      },
    })
    await waitFor(() => expect(screen.queryByTestId('payslip-fix')).not.toBeInTheDocument())

    // A copy can be fixed too (it then counts for its month).
    const march = rows.find((r) => r.textContent?.includes('март')) as HTMLElement
    await user.click(within(march).getByRole('button', { name: /март/ }))
    const drawer = await screen.findByTestId('payslip-drawer')
    await user.click(within(drawer).getByRole('tab', { name: /Копии/ }))
    const copy = within(drawer).getAllByTestId('payslip-copy-row')[1] as HTMLElement
    await user.click(within(copy).getByTestId('payslip-copy-fix-open'))
    const copyForm = await screen.findByTestId('payslip-fix')
    await user.click(within(copyForm).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(fixes).toHaveLength(2))
    expect(fixes[1]?.id).toBe(MAR_OLD)
  })
})

describe('payroll helpers', () => {
  it('adds amounts exactly, lists months and keeps the year within the offered range', () => {
    expect(sumAmounts('4823.40', '1157.70', '5885.00', '822.60')).toBe('12688.70')
    expect(sumAmounts('0.10', '0.20')).toBe('0.30')
    expect(sumAmounts('-1.5', '1.25')).toBe('-0.25')
    expect(monthList([7, 8, 9, 11, 1])).toBe('01, 07–09, 11')
    const now = new Date(2026, 10, 20)
    expect(yearsOffered(now)).toEqual([2024, 2025, 2026])
    expect(parseYear('2025', now)).toBe(2025)
    expect(parseYear('1999', now)).toBe(2026)
    expect(parseYear(null, now)).toBe(2026)
  })

  it('finds the months no payslip or certificate covers, from the first one on', () => {
    const s = create(WageSummarySchema, {
      payslipIds: ['a', 'b', 'c'],
      basis: [create(WageBasisSchema, { kind: WageBasisKind.CERTIFICATE, from: 3, to: 4 })],
    })
    const slip = (pid: string, period: string) =>
      create(PayslipSchema, { id: pid, period, status: PayslipStatus.CANONICAL })
    const list = [slip('a', '2026-05'), slip('b', '2026-07'), slip('c', '2026-08')]
    // March–April by the certificate, May, July, August by payslips; June and September–October
    // (the month before November is the last one that is over) have nothing.
    expect(gapMonths(s, list, 2026, new Date(2026, 10, 20))).toEqual([6, 9, 10])
    // A past year: up to December.
    expect(gapMonths(s, list, 2025, new Date(2026, 10, 20))).toEqual([6, 9, 10, 11, 12])
  })
})
