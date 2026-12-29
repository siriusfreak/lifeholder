import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { enumName } from '../../../api/restShape.ts'
import { svcKey } from '../../../api/rpcKeys.ts'
import {
  type Entry,
  EntrySource,
  EntryStatus,
  HealthService,
  Kind,
  KindSchema,
  type Overview,
  type Zusatz,
} from '../../../gen/lifeholder/health/v1/health_pb.ts'

// «Бумаги и дела → Здоровье» on lifeholder.health.v1: the caller's Krankenkasse, private to them.

export type { Entry, Overview, Zusatz }
export { EntrySource, EntryStatus, HealthService, Kind }

export const KINDS: readonly Kind[] = [
  Kind.DENTIST,
  Kind.CHECKUP,
  Kind.VACCINATION,
  Kind.SCREENING,
  Kind.SPORTS,
  Kind.COURSE,
  Kind.OTHER,
]

export type KindName =
  | 'dentist'
  | 'checkup'
  | 'vaccination'
  | 'screening'
  | 'sports'
  | 'course'
  | 'other'

export const kindName = (k: Kind) => (enumName(KindSchema, k) || 'other') as KindName

// todayIso is the browser's calendar day (YYYY-MM-DD).
export function todayIso(now: Date = new Date()): string {
  const m = String(now.getMonth() + 1).padStart(2, '0')
  const d = String(now.getDate()).padStart(2, '0')
  return `${now.getFullYear()}-${m}-${d}`
}

export function useInvalidateHealth(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: svcKey(HealthService) }),
    [queryClient],
  )
}
