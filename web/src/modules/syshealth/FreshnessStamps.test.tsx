import type { MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { screen, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import {
  type FreshnessSchema,
  SourceHealthService,
  SourceKey,
  Status,
} from '../../gen/lifeholder/syshealth/v1/syshealth_pb.ts'
import { meInEnglish } from '../../test/identity.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport } from '../../test/transport.ts'
import budgetModule from '../budget/index.ts'
import networthModule from '../networth/index.ts'

setupMswServer()

const hoursAgo = (h: number) => timestampFromDate(new Date(Date.now() - h * 3_600_000))

const stamps: MessageInitShape<typeof FreshnessSchema>[] = [
  { source: SourceKey.GMAIL, status: Status.OK, lastSuccessAt: hoursAgo(1) },
  { source: SourceKey.BANK, status: Status.OK, lastSuccessAt: hoursAgo(3) },
  { source: SourceKey.IBKR, status: Status.STALE, lastSuccessAt: hoursAgo(24 * 4) },
  { source: SourceKey.ECB, status: Status.FAILING },
  { source: SourceKey.DRIVE, status: Status.IDLE },
]

const transport = (items: MessageInitShape<typeof FreshnessSchema>[]) =>
  createTestTransport((r) =>
    r.service(SourceHealthService, { getSourceFreshness: () => ({ items }) }),
  )

// The «as of» stamps (§9.58 × §9.53): /networth, /forecast and /budget say how fresh the
// integrations behind their figures are, from SourceHealthService.GetSourceFreshness.
describe('freshness stamps', () => {
  it('shows the bank, broker and ECB stamps on /networth, a stale or failing one marked', async () => {
    renderApp({ modules: [networthModule], path: '/networth', transport: transport(stamps) })
    const line = await screen.findByTestId('freshness-stamps')
    expect(line).toHaveTextContent('Обновлено:')
    expect(within(line).getByTestId('freshness-bank')).toHaveTextContent('Банки: 3 часа назад')
    expect(within(line).getByTestId('freshness-ibkr')).toHaveTextContent(
      'Interactive Brokers: 4 дня назад (давно не обновлялись)',
    )
    expect(within(line).getByTestId('freshness-ecb')).toHaveTextContent(
      'Курсы ЕЦБ: ещё не обновлялись (сбоит)',
    )
    // Mail and Drive say nothing about net worth; an idle source is left out.
    expect(within(line).queryByTestId('freshness-gmail')).toBeNull()
    expect(within(line).queryByTestId('freshness-drive')).toBeNull()
    expect(within(line).getByRole('link', { name: 'Источники' })).toHaveAttribute(
      'href',
      '/system/sources',
    )
  })

  it('shows the bank and ECB stamps on /budget, in English, never IBKR', async () => {
    meInEnglish()
    server.use(
      http.get('*/api/budget/overview', () =>
        HttpResponse.json({ title: 'down', status: 503 }, { status: 503 }),
      ),
      http.get('*/api/finance/categories', () => HttpResponse.json([])),
    )
    renderApp({
      modules: [budgetModule],
      path: '/budget',
      locale: 'en',
      transport: transport(stamps),
    })
    const line = await screen.findByTestId('freshness-stamps')
    expect(line).toHaveTextContent('Updated:')
    expect(within(line).getByTestId('freshness-bank')).toHaveTextContent('Banks: 3 hours ago')
    expect(within(line).queryByTestId('freshness-ibkr')).toBeNull()
    expect(within(line).getByTestId('freshness-ecb')).toHaveTextContent('(failing)')
  })

  it('stays out of the way when no integration of the page is in view', async () => {
    server.use(
      http.get('*/api/budget/overview', () =>
        HttpResponse.json({ title: 'down', status: 503 }, { status: 503 }),
      ),
      http.get('*/api/finance/categories', () => HttpResponse.json([])),
    )
    renderApp({
      modules: [budgetModule],
      path: '/budget',
      transport: transport([
        { source: SourceKey.GMAIL, status: Status.OK, lastSuccessAt: hoursAgo(1) },
      ]),
    })
    await screen.findByTestId('budget-page')
    await screen.findByRole('alert')
    expect(screen.queryByTestId('freshness-stamps')).toBeNull()
  })
})
