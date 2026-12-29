import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import type { ServiceImpl } from '@connectrpc/connect'
import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import { ListScope } from '../../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  GetForecastResponseSchema,
  SetThresholdRequestSchema,
} from '../../../gen/lifeholder/forecast/v1/forecast_pb.ts'
import {
  SourceHealthService,
  SourceKey,
  Status,
} from '../../../gen/lifeholder/syshealth/v1/syshealth_pb.ts'
import { server, setupMswServer } from '../../../test/msw.ts'
import { renderApp } from '../../../test/renderApp.tsx'
import { fromRest, toRest } from '../../../test/rest.ts'
import { hubTab } from '../../../test/shell.ts'
import { createTestTransport } from '../../../test/transport.ts'
import { accountLabel, dayMonth, monthYear, wholeEuros } from './format.ts'
import { dueToday, ForecastService, nowTotal, scenarioTotal } from './queries.ts'

setupMswServer()

beforeEach(() => {
  server.use(http.get('*/api/finance/accounts', () => HttpResponse.json([])))
})

const ACC = '00000000-0000-0000-0000-00000000a001'
const SUB = '00000000-0000-0000-0000-00000000b001'

function forecastTransport(impl: Partial<ServiceImpl<typeof ForecastService>>) {
  return createTestTransport((router) => router.service(ForecastService, impl))
}

function points(start: number, step: number, n: number) {
  return Array.from({ length: n }, (_, i) => ({
    date: `2026-11-${String(20 + i).padStart(2, '0')}`,
    balance: (start + step * i).toFixed(2),
  }))
}

const forecast = {
  today: '2026-11-20',
  until: '2026-11-25',
  accounts: [
    {
      id: ACC,
      name: 'Gemeinschaftskonto',
      bank_name: 'Muster Bank',
      iban_tail: '2051',
      kind: 'checking',
      currency: 'EUR',
      is_shared: true,
      is_mine: true,
      // The bank's 580 €; the line's first point (the end of today) has the overdue invoice.
      balance: '580.00',
      balance_at: '2026-11-20',
      now: '580.00',
      threshold: '0.00',
      threshold_set: false,
      end: '-250.00',
      min: '-250.00',
      min_on: '2026-11-25',
      points: points(500, -150, 6),
    },
  ],
  total: points(500, -150, 6),
  items: [
    {
      date: '2026-11-22',
      account_id: ACC,
      amount: '-750.00',
      total_effect: '-750.00',
      kind: 'subscription',
      label: 'Miete',
      source_kind: 'subscription',
      source_id: SUB,
      is_shared: true,
      is_mine: true,
      estimated: false,
      amount_unknown: false,
      overdue: false,
    },
    {
      date: '2026-11-20',
      account_id: ACC,
      amount: '-80.00',
      total_effect: '-80.00',
      kind: 'invoice',
      label: 'Stadtwerke',
      is_shared: false,
      is_mine: true,
      estimated: true,
      amount_unknown: false,
      overdue: true,
    },
    {
      date: '2026-11-24',
      account_id: ACC,
      amount: '1000.00',
      total_effect: '1000.00',
      kind: 'salary',
      label: 'Gehalt Muster GmbH',
      is_shared: true,
      is_mine: true,
      estimated: false,
      amount_unknown: false,
      overdue: false,
    },
    {
      // The spouse's salary on their private account: listed, never in the total.
      date: '2026-11-23',
      amount: '2000.00',
      kind: 'salary',
      label: 'Gehalt Beispiel AG',
      is_shared: true,
      is_mine: false,
      estimated: true,
      amount_unknown: false,
      overdue: false,
    },
  ],
  warnings: [
    {
      account_id: ACC,
      name: 'Gemeinschaftskonto',
      date: '2026-11-24',
      balance: '-100.00',
      threshold: '0.00',
      min: '-250.00',
      min_on: '2026-11-25',
    },
  ],
  yearly: {
    items: [
      {
        subscription_id: '00000000-0000-0000-0000-00000000c001',
        name: 'Haftpflicht',
        category: 'insurance',
        cadence: 'yearly',
        is_shared: true,
        is_mine: true,
        amount: '120.00',
        per_year: '120.00',
        monthly: '10.00',
        next_charge: '2027-03-01',
        months_left: 4,
        needed: '30.00',
      },
    ],
    monthly: '10.00',
    needed: '30.00',
  },
  in: '1000.00',
  out: '-830.00',
  // The bank's 580 € before today's overdue invoice.
  now: '580.00',
  due_in: '0.00',
  due_out: '-80.00',
}

describe('ForecastPage', () => {
  it('shows the warning, the figures, the items by month, the accounts and the yearly set-aside', async () => {
    const asked: { scope: ListScope; days: number }[] = []
    const transport = forecastTransport({
      getForecast: (req) => {
        asked.push({ scope: req.scope, days: req.days ?? 0 })
        return fromRest(GetForecastResponseSchema, forecast)
      },
    })
    const { user, router } = renderApp({ path: '/plan/forecast?scope=household', transport })
    const warn = await screen.findByTestId('forecast-warnings')
    expect(warn).toHaveTextContent('Может не хватить денег')
    expect(warn).toHaveTextContent('Gemeinschaftskonto')
    expect(asked[0]).toEqual({ scope: ListScope.HOUSEHOLD, days: 90 })
    const kpis = screen.getByTestId('forecast-kpis')
    // «Сейчас» is before today's overdue invoice (−80 €), which is said apart.
    expect(kpis).toHaveTextContent(/580,00/)
    expect(kpis).toHaveTextContent(/ожидается списаний: 80,00/)
    expect(kpis).toHaveTextContent(/250,00/)
    expect(kpis).toHaveTextContent('25.11.2026')
    expect(kpis).toHaveTextContent(/10,00/)

    const items = screen.getAllByTestId('forecast-item')
    expect(items).toHaveLength(4)
    expect(screen.getByTestId('forecast-items')).toHaveTextContent('Ноябрь 2026')
    // The month's header names the year: a row's date is its day and month, in full on a phone.
    const miete0 = items.find((x) => x.textContent?.includes('Miete')) as HTMLElement
    const day = within(miete0).getByText('22.11.')
    expect(day).toHaveAttribute('datetime', '2026-11-22')
    expect(day).toHaveAttribute('title', '22.11.2026')
    const stadtwerke = items.find((x) => x.textContent?.includes('Stadtwerke'))
    expect(stadtwerke).toHaveTextContent('просрочено')
    expect(stadtwerke).toHaveTextContent('только вам')
    expect(within(screen.getByTestId('forecast-yearly')).getByText('Haftpflicht')).toBeTruthy()
    // March is four months away: 30 € a month, more than a year's 10 €.
    expect(screen.getByTestId('forecast-yearly-needed')).toHaveTextContent(
      /Нужно в месяц к сроку: 30,00/,
    )
    // Projected from the bank's balance as is: no second figure. The account's «Сейчас» is the
    // KPI's, before the overdue invoice, not the end of today.
    expect(screen.queryByTestId('forecast-bank-balance')).toBeNull()
    expect(screen.getByTestId('forecast-accounts')).toHaveTextContent(/Сейчас\s*580,00/)
    expect(await screen.findByTestId('forecast-chart')).toBeTruthy()
    expect(screen.getByTestId('forecast-chart-table')).toBeInTheDocument()
    expect(screen.queryByTestId('forecast-excluded')).toBeNull()

    // A row opens its record: the rent's subscription.
    const miete = items.find((x) => x.textContent?.includes('Miete')) as HTMLElement
    await user.click(within(miete).getByRole('button', { name: /^Miete/ }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/obligations/subscriptions'))
    expect(new URLSearchParams(router.state.location.search).get('open')).toBe(
      `subscription:${SUB}`,
    )
  })

  it('switches the horizon and the scenario in the URL; the scenario redraws the balance', async () => {
    const asked: number[] = []
    const transport = forecastTransport({
      getForecast: (req) => {
        asked.push(req.days ?? 0)
        return fromRest(GetForecastResponseSchema, forecast)
      },
    })
    const { user, router } = renderApp({ path: '/plan/forecast', transport })
    await screen.findByTestId('forecast-kpis')
    await user.click(screen.getByRole('radio', { name: '30 дней' }))
    await waitFor(() => expect(asked).toContain(30))
    expect(new URLSearchParams(router.state.location.search).get('days')).toBe('30')

    // Without the salary the balance ends 1 000 € lower; «как есть» stays beside it, dashed.
    await user.click(await screen.findByRole('radio', { name: 'Без поступлений' }))
    expect(new URLSearchParams(router.state.location.search).get('scenario')).toBe('no_income')
    expect(screen.getByTestId('forecast-scenario-hint')).toHaveTextContent('зарплата')
    const kpis = screen.getByTestId('forecast-kpis')
    await waitFor(() => expect(kpis).toHaveTextContent(/1\s250,00/))
    expect(await screen.findByTestId('chart-compare')).toBeInTheDocument()
    const salary = screen
      .getAllByTestId('forecast-item')
      .find((x) => x.textContent?.includes('Gehalt'))
    expect(salary).toHaveTextContent('не в сценарии')
  })

  it('computes a scenario from the total and the items it leaves out', () => {
    const f = fromRest(GetForecastResponseSchema, forecast)
    expect(scenarioTotal(f, 'base').map((p) => p.value)).toEqual([500, 350, 200, 50, -100, -250])
    // The estimated invoice (−80 € today) is not taken: the balance is 80 € higher throughout.
    expect(scenarioTotal(f, 'no_estimates').map((p) => p.value)).toEqual([
      580, 430, 280, 130, -20, -170,
    ])
    // The salary on the 24th is not coming.
    expect(scenarioTotal(f, 'no_income').map((p) => p.value)).toEqual([
      500, 350, 200, 50, -1100, -1250,
    ])
    // «Сейчас» is before today's overdue invoice, in every scenario; what is said due under it
    // follows the scenario: «Без оценок» drops the estimated invoice.
    expect(nowTotal(f)).toBe(580)
    expect(dueToday(f)).toEqual({ in: 0, out: 80 })
    expect(dueToday(f, 'no_estimates')).toEqual({ in: 0, out: 0 })
    expect(dueToday(f, 'no_income')).toEqual({ in: 0, out: 80 })
  })

  it('names the bank’s own balance when the projection starts elsewhere', async () => {
    const acc = forecast.accounts[0]
    const transport = forecastTransport({
      getForecast: () =>
        fromRest(GetForecastResponseSchema, {
          ...forecast,
          accounts: [{ ...acc, balance: '400.00', balance_at: '2026-11-18' }],
        }),
    })
    renderApp({ path: '/plan/forecast', transport })
    expect(await screen.findByTestId('forecast-bank-balance')).toHaveTextContent(
      /банк: 400,00\s€ на 18\.11\.2026/,
    )
  })

  it('shows no balance figures when the bank reports no balance for any account', async () => {
    const { balance: _b, balance_at: _at, ...acc } = forecast.accounts[0] ?? {}
    const transport = forecastTransport({
      getForecast: () =>
        fromRest(GetForecastResponseSchema, {
          ...forecast,
          accounts: [{ ...acc, points: [], end: '0.00', min: '0.00' }],
          total: points(0, 0, 6),
          items: forecast.items.map(({ total_effect: _, ...it }) => it),
          warnings: [],
        }),
    })
    const { user } = renderApp({ path: '/plan/forecast', transport })
    const kpis = await screen.findByTestId('forecast-kpis')
    expect(kpis).toHaveTextContent('остаток счетов неизвестен')
    expect(kpis).toHaveTextContent(/Сейчас—/)
    expect(kpis).toHaveTextContent(/Через 90 дней—/)
    expect(screen.getByTestId('forecast-no-balance')).toHaveTextContent('Gemeinschaftskonto')
    // No flat line at 0 €: a note says when the chart comes.
    expect(screen.getByTestId('forecast-chart-unknown')).toHaveTextContent(
      'График появится, когда банк сообщит остаток',
    )
    expect(screen.queryByTestId('forecast-chart')).toBeNull()
    // The account's movements still change the money: the table says by how much from today,
    // not a balance. The spouse's salary on their private account is listed, never added up.
    const table = screen.getByTestId('forecast-chart-table')
    expect(table.closest('details')?.querySelector('summary')).toHaveTextContent('Таблицей')
    expect(
      within(table).getByRole('columnheader', { name: 'Изменение с сегодня' }),
    ).toBeInTheDocument()
    const rows = within(table)
      .getAllByRole('row')
      .slice(1)
      .map((r) => r.textContent?.replace(/\s/g, ' '))
    expect(rows).toEqual(['20.11.2026−80,00 €', '25.11.2026+170,00 €'])
    // The items are still listed.
    expect(screen.getAllByTestId('forecast-item')).toHaveLength(4)
    // «Без поступлений»: the salary leaves the change too.
    await user.click(screen.getByRole('radio', { name: 'Без поступлений' }))
    expect(
      within(screen.getByTestId('forecast-chart-table'))
        .getAllByRole('row')
        .at(-1)
        ?.textContent?.replace(/\s/g, ' '),
    ).toBe('25.11.2026−830,00 €')
  })

  it('shows neither chart nor table without a balance when nothing in scope moves money', async () => {
    const { balance: _b, balance_at: _at, ...acc } = forecast.accounts[0] ?? {}
    const noEffect = forecast.items.map(({ total_effect: _, ...it }) => it)
    const transport = forecastTransport({
      getForecast: () =>
        fromRest(GetForecastResponseSchema, {
          ...forecast,
          accounts: [{ ...acc, points: [], end: '0.00', min: '0.00' }],
          total: points(0, 0, 6),
          // An amount not known yet, one of 0 € and the spouse's private account: no table of zeros.
          items: [
            { ...noEffect[0], amount: '0.00' },
            { ...noEffect[1], amount_unknown: true },
            noEffect[3],
          ],
          warnings: [],
        }),
    })
    renderApp({ path: '/plan/forecast', transport })
    expect(await screen.findByTestId('forecast-chart-unknown')).toBeInTheDocument()
    expect(screen.queryByTestId('forecast-chart')).toBeNull()
    expect(screen.queryByTestId('forecast-chart-table')).toBeNull()
    expect(screen.getAllByTestId('forecast-item')).toHaveLength(3)
  })

  it('does not project a stale account (feed guard)', async () => {
    const acc = forecast.accounts[0]
    const synced = timestampFromDate(new Date('2026-11-01T10:00:00Z'))
    const transport = createTestTransport((router) => {
      router.service(ForecastService, {
        getForecast: () =>
          fromRest(GetForecastResponseSchema, {
            ...forecast,
            accounts: [{ ...acc, feed_health: 'stale', points: [], end: '0.00', min: '0.00' }],
            warnings: [],
          }),
      })
      router.service(SourceHealthService, {
        getSourceFreshness: () => ({
          items: [
            { source: SourceKey.BANK, status: Status.STALE, lastSuccessAt: synced },
            { source: SourceKey.IBKR, status: Status.OK, lastSuccessAt: synced },
          ],
        }),
      })
    })
    renderApp({ path: '/plan/forecast', transport })
    const cell = await screen.findByTestId('forecast-unreliable')
    expect(cell.textContent).toContain('прогноз по этому счёту не строим')
    const stamp = await screen.findByTestId('freshness-bank')
    expect(stamp).toHaveTextContent('(давно не обновлялись)')
    expect(screen.queryByTestId('freshness-ibkr')).toBeNull()
    const note = await screen.findByTestId('forecast-excluded')
    expect(note.textContent).toContain(acc?.name ?? 'missing')
    expect(screen.getByTestId('forecast-kpis')).not.toContainElement(note)
    // An account the total leaves out keeps its items out of a scenario's sums too.
    const f = fromRest(GetForecastResponseSchema, {
      ...forecast,
      accounts: [{ ...acc, feed_health: 'stale' }],
      items: forecast.items.map(({ total_effect: _, ...it }) => it),
    })
    expect(scenarioTotal(f, 'no_income')).toEqual(scenarioTotal(f, 'base'))
  })

  it('sets a threshold in «⚙ Настроить → Пороги остатка»', async () => {
    let saved: unknown
    const transport = forecastTransport({
      getForecast: () => fromRest(GetForecastResponseSchema, forecast),
      setThreshold: (req) => {
        saved = toRest(SetThresholdRequestSchema, req)
        return {}
      },
    })
    const { user, router } = renderApp({ path: '/plan/forecast', transport })
    const link = await screen.findByTestId('forecast-thresholds-link')
    expect(link).toHaveTextContent(/^Пороги остатка$/)
    await user.click(link)
    expect(new URLSearchParams(router.state.location.search).get('configure')).toBe('thresholds')
    const input = await screen.findByLabelText(/^Порог для «Gemeinschaftskonto\s·2051», €$/)
    const form = input.closest('form') as HTMLFormElement
    await user.type(input, '200')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(saved).toEqual({ account_id: ACC, low_balance: '200' }))
    // The kit's amount parser reads the input, and it goes out in Money.amount's form.
    await user.clear(input)
    await user.type(input, ',5')
    await user.click(within(form).getByRole('button', { name: /^(Сохранить|Сохранено)$/ }))
    await waitFor(() => expect(saved).toEqual({ account_id: ACC, low_balance: '0.5' }))
    // «1.200» is not an amount for the kit (Money.amount would store it as 1.20 €): refused.
    saved = undefined
    await user.clear(input)
    await user.type(input, '1.200')
    await user.click(within(form).getByRole('button', { name: /^(Сохранить|Сохранено)$/ }))
    expect(await within(form).findByText(/проверьте введённые данные/)).toBeInTheDocument()
    expect(saved).toBeUndefined()
  })

  it('names the thresholds link and the missing chart in English', async () => {
    const { balance: _b, balance_at: _at, ...acc } = forecast.accounts[0] ?? {}
    const transport = forecastTransport({
      getForecast: () =>
        fromRest(GetForecastResponseSchema, {
          ...forecast,
          accounts: [{ ...acc, points: [], end: '0.00', min: '0.00' }],
          total: points(0, 0, 6),
          warnings: [],
        }),
    })
    renderApp({ path: '/plan/forecast', transport, locale: 'en' })
    expect(await screen.findByTestId('forecast-thresholds-link')).toHaveTextContent(
      /^Balance thresholds$/,
    )
    expect(screen.getByTestId('forecast-chart-unknown')).toHaveTextContent(
      'The chart appears once a bank reports the balance of an account.',
    )
    expect(screen.queryByTestId('forecast-chart')).toBeNull()
  })

  it('is a tab of «План и капитал»; the old Money address leads there', async () => {
    const { router } = renderApp({ path: '/money/forecast' })
    await waitFor(() => expect(router.state.location.pathname).toBe('/plan/forecast'))
    expect(await screen.findByTestId('page-title')).toHaveTextContent('План и капитал')
    expect(hubTab('Прогноз')).toHaveAttribute('aria-current', 'page')
    expect(screen.getByTestId('hub-plan')).toHaveAttribute('aria-current', 'page')
  })
})

describe('forecast labels', () => {
  it('ties the IBAN tail to the name, drops «г.» and the cents of round ticks', () => {
    expect(accountLabel({ name: 'Girokonto', ibanTail: '1234' })).toBe('Girokonto ·1234')
    expect(accountLabel({ name: 'Giro 1234', ibanTail: '1234' })).toBe('Giro 1234')
    expect(monthYear('ru', '2025-01-15')).toBe('янв. 2025')
    expect(monthYear('en', '2025-01-15')).toBe('Jan 2025')
    expect(wholeEuros('25 000,00 €')).toBe('25 000 €')
    expect(wholeEuros('€25,000.00')).toBe('€25,000')
    expect(dayMonth('05.12.2026')).toBe('05.12.')
    expect(dayMonth('05/12/2026')).toBe('05/12')
  })
})
