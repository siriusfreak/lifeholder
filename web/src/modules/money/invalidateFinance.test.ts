import type { DescMethodUnary } from '@bufbuild/protobuf'
import { createConnectQueryKey } from '@connectrpc/connect-query'
import { QueryClient } from '@tanstack/react-query'
import { describe, expect, it } from 'vitest'
import { CashService } from '../../gen/lifeholder/cash/v1/cash_pb.ts'
import { FeeService } from '../../gen/lifeholder/fees/v1/fees_pb.ts'
import { ForecastService } from '../../gen/lifeholder/forecast/v1/forecast_pb.ts'
import { ReportService } from '../../gen/lifeholder/reports/v1/reports_pb.ts'
import { invalidateCash } from '../cash/keys.ts'
import { financeKeys, invalidateFinance } from './financeApi.ts'

const key = (schema: DescMethodUnary) =>
  createConnectQueryKey({ schema, input: {}, cardinality: 'finite' })

describe('invalidateFinance', () => {
  // The forecast's RPC keys no longer sit under ['finance']: a finance edit must reach them
  // itself, so the forecast is fresh even while the event stream is down. So must the services
  // that read bookings: the wallets, Анализ and the fee audit.
  it('marks finance, forecast and the booking readers stale, nothing else', async () => {
    const qc = new QueryClient()
    const forecast = createConnectQueryKey({
      schema: ForecastService.method.getForecast,
      input: { days: 90 },
      cardinality: 'finite',
    })
    const keys = [
      [...financeKeys.all, 'accounts'],
      forecast,
      key(CashService.method.getCashOverview),
      key(ReportService.method.getReview),
      key(FeeService.method.getFees),
      ['tasks', 'list'],
    ]
    for (const k of keys) qc.setQueryData(k, { v: 1 })
    await invalidateFinance(qc)
    expect(keys.map((k) => qc.getQueryState(k)?.isInvalidated)).toEqual([
      true,
      true,
      true,
      true,
      true,
      false,
    ])
  })

  // A cash entry, count or offline flush refreshes cash.v1 (the wallets the sheet reads) as well
  // as the REST keys still under ['cash'].
  it('invalidateCash reaches the wallets on cash.v1', async () => {
    const qc = new QueryClient()
    const keys = [key(CashService.method.getCashOverview), ['cash', 'overview'], ['tasks']]
    for (const k of keys) qc.setQueryData(k, { v: 1 })
    await invalidateCash(qc)
    expect(keys.map((k) => qc.getQueryState(k)?.isInvalidated)).toEqual([true, true, false])
  })
})
