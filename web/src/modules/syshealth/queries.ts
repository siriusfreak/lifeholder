import { type Timestamp, timestampDate } from '@bufbuild/protobuf/wkt'
import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { enumName } from '../../api/restShape.ts'
import { svcKey } from '../../api/rpcKeys.ts'
import {
  type FailedJob,
  FailedJobState,
  FailedJobStateSchema,
  type Freshness,
  type GetSourceHealthResponse,
  type KindHealth,
  type LlmSpend,
  type Source,
  SourceHealthService,
  SourceKey,
  SourceKeySchema,
  Status,
  StatusSchema,
} from '../../gen/lifeholder/syshealth/v1/syshealth_pb.ts'
import { intlLocale } from '../../i18n/format.ts'

// «Источники» on lifeholder.syshealth.v1.SourceHealthService: the service, the short names the
// messages are keyed by (source.gmail, status.failing) and the refresh after a change.

export type { FailedJob, Freshness, GetSourceHealthResponse, KindHealth, LlmSpend, Source }
export { FailedJobState, SourceHealthService, SourceKey, Status }

export type SourceName =
  | 'gmail'
  | 'drive'
  | 'calendar'
  | 'bank'
  | 'ibkr'
  | 'dhl'
  | 'embeddings'
  | 'ecb'
  | 'llm'
  | 'jobs'
export type StatusName = 'ok' | 'failing' | 'stale' | 'idle'
export type JobStateName = 'retryable' | 'discarded' | 'cancelled'

// The source's id in links and messages ('gmail'); 'jobs' for a value this build does not know.
export const sourceName = (k: SourceKey) => (enumName(SourceKeySchema, k) || 'jobs') as SourceName
export const statusName = (s: Status) => (enumName(StatusSchema, s) || 'idle') as StatusName
export const jobStateName = (s: FailedJobState) =>
  (enumName(FailedJobStateSchema, s) || 'retryable') as JobStateName

export const tsDate = (t: Timestamp | undefined): Date | undefined =>
  t ? timestampDate(t) : undefined

// useInvalidateSyshealth refreshes every query of the service after a change.
export function useInvalidateSyshealth(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: svcKey(SourceHealthService) }),
    [queryClient],
  )
}

// ago is a relative time («3 дня назад» / «3 days ago») from now, in the largest whole unit.
export function ago(at: Date, now: Date, locale: string): string {
  const diff = (at.getTime() - now.getTime()) / 1000
  const rtf = new Intl.RelativeTimeFormat(intlLocale(locale), { numeric: 'auto' })
  const abs = Math.abs(diff)
  if (abs < 60) return rtf.format(Math.round(diff), 'second')
  if (abs < 3600) return rtf.format(Math.round(diff / 60), 'minute')
  if (abs < 86400) return rtf.format(Math.round(diff / 3600), 'hour')
  return rtf.format(Math.round(diff / 86400), 'day')
}
