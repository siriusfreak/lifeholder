import type { ServiceImpl } from '@connectrpc/connect'
import { screen, waitFor } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import { GetForecastResponseSchema } from '../../../gen/lifeholder/forecast/v1/forecast_pb.ts'
import { server, setupMswServer } from '../../../test/msw.ts'
import { renderApp } from '../../../test/renderApp.tsx'
import { fromRest } from '../../../test/rest.ts'
import { createTestTransport } from '../../../test/transport.ts'
import { ForecastService } from './queries.ts'

// The main scenario of «Прогноз», written before the page is redesigned (stage 5): the balance
// now, its low point and where it ends, the expected movements (rent out, salary in), a warning
// that the account may run short, and a shorter horizon. It reads the screen as a person does, so
// it holds for the old page and the redesigned one alike.

setupMswServer()

beforeEach(() => {
  server.use(http.get('*/api/finance/accounts', () => HttpResponse.json([])))
})

const ACC = '00000000-0000-4000-8000-00000000c001'

function day(i: number): string {
  const d = new Date(Date.UTC(2026, 10, 21 + i))
  return d.toISOString().slice(0, 10)
}

function series(days: number) {
  return Array.from({ length: days + 1 }, (_, i) => ({
    date: day(i),
    balance: (i < 3 ? 1200 : i < 9 ? 450 : 3850).toFixed(2),
  }))
}

function forecast(days: number) {
  return fromRest(GetForecastResponseSchema, {
    today: day(0),
    until: day(days),
    accounts: [
      {
        id: ACC,
        name: 'Gemeinschaftskonto',
        bank_name: 'Muster Bank',
        iban_tail: '4321',
        kind: 'checking',
        currency: 'EUR',
        is_shared: true,
        is_mine: true,
        balance: '1200.00',
        balance_at: day(0),
        threshold: '500.00',
        threshold_set: true,
        end: '3850.00',
        min: '450.00',
        min_on: day(3),
        points: series(days),
      },
    ],
    total: series(days),
    items: [
      {
        date: day(3),
        account_id: ACC,
        amount: '-750.00',
        kind: 'subscription',
        label: 'Miete Lindenstraße',
        is_shared: true,
        is_mine: true,
        estimated: false,
        amount_unknown: false,
        overdue: false,
      },
      {
        date: day(9),
        account_id: ACC,
        amount: '3400.00',
        kind: 'salary',
        label: 'Gehalt Muster GmbH',
        is_shared: true,
        is_mine: true,
        estimated: false,
        amount_unknown: false,
        overdue: false,
      },
    ],
    warnings: [
      {
        account_id: ACC,
        name: 'Gemeinschaftskonto',
        date: day(3),
        balance: '450.00',
        threshold: '500.00',
        min: '450.00',
        min_on: day(3),
      },
    ],
    in: '3400.00',
    out: '750.00',
    yearly: { items: [], monthly: '0.00', needed: '0.00' },
  })
}

describe('Прогноз: main scenario', () => {
  it('shows the balance, its low point, the expected movements and a shorter horizon', async () => {
    const asked: number[] = []
    const impl: Partial<ServiceImpl<typeof ForecastService>> = {
      getForecast: (req) => {
        asked.push(req.days ?? 0)
        return forecast(req.days ?? 90)
      },
      getNetWorth: () => ({ points: [], estimated: false }),
    }
    const { user } = renderApp({
      path: '/plan/forecast',
      transport: createTestTransport((r) => r.service(ForecastService, impl)),
    })

    // Now, the low point and its day.
    expect((await screen.findAllByText('Сейчас')).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/1\s200,00\s€/).length).toBeGreaterThan(0)
    expect(screen.getAllByText('Минимум').length).toBeGreaterThan(0)
    expect(screen.getAllByText(/450,00\s€/).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/24\.11\.2026/).length).toBeGreaterThan(0)
    // The chart (its code may load after the page), the expected movements and the warning.
    expect(
      (await screen.findAllByRole('img', { name: 'Остаток по всем счетам на ближайшие дни' }))
        .length,
    ).toBeGreaterThan(0)
    expect(screen.getAllByText('Miete Lindenstraße').length).toBeGreaterThan(0)
    expect(screen.getAllByText('Gehalt Muster GmbH').length).toBeGreaterThan(0)
    expect(screen.getAllByText(/Может не хватить денег/).length).toBeGreaterThan(0)

    // A shorter horizon asks for 30 days.
    await user.click(screen.getByText('30 дней'))
    await waitFor(() => expect(asked).toContain(30))
  })
})
