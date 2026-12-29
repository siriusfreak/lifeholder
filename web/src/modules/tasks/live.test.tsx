import { act, screen, waitFor } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { fakeEventSourceFactory } from '../../test/fakeEventSource.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport } from '../../test/transport.ts'
import { ForecastService } from '../money/forecast/queries.ts'
import { TaskService } from './queries.ts'

setupMswServer()

// The pilot's RPC queries follow the SSE bus like their REST keys did (ARCH-V2 §5.1): every event
// refreshes the TaskService queries (the deadlines list reads tasks, subscriptions and tax), and
// finance.*, subscription.* and payroll.* refresh the forecast; other events leave it alone.
describe('live updates of the RPC queries', () => {
  it('refetches TaskService and ForecastService queries on their events', async () => {
    // Two counters read deadlines (Главная's queue for a week, «Сроки» for its horizon).
    const calls = { deadlines: 0, forecast: 0 }
    const horizons = new Set<number>()
    const transport = createTestTransport((router) => {
      router.service(TaskService, {
        listDeadlines: ({ horizonDays }) => {
          calls.deadlines++
          horizons.add(horizonDays ?? 0)
          return { today: '2026-11-20', items: [] }
        },
      })
      router.service(ForecastService, {
        getForecast: () => {
          calls.forecast++
          return { today: '2026-11-20', until: '2026-12-20' }
        },
      })
    })
    const { factory, instances } = fakeEventSourceFactory()
    renderApp({ path: '/money/forecast', transport, createEventSource: factory })
    await screen.findByTestId('forecast-page')
    await waitFor(() => expect(calls.forecast).toBeGreaterThan(0))
    await waitFor(() => expect(horizons.size).toBe(2)) // the sidebar counters
    const es = instances[0]
    if (!es) throw new Error('no event source')
    act(() => es.open())

    const before = { ...calls }
    act(() => es.emit('notice', { kind: 'document.updated' }, 'e1'))
    await waitFor(() => expect(calls.deadlines).toBe(before.deadlines + horizons.size))
    expect(calls.forecast).toBe(before.forecast)

    for (const [i, kind] of [
      'subscription.updated',
      'finance.imported',
      'payroll.matched',
    ].entries()) {
      const n = calls.forecast
      act(() => es.emit('notice', { kind }, `f${i}`))
      await waitFor(() => expect(calls.forecast).toBe(n + 1))
    }
  })
})
