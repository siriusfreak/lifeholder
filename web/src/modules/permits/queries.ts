import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { enumName } from '../../api/restShape.ts'
import { svcKey } from '../../api/rpcKeys.ts'
import {
  type Check,
  Decision,
  DocKind,
  DocKindSchema,
  DocState,
  DocStateSchema,
  type Document,
  type Holder,
  ItemStatus,
  type Overview,
  PermitsService,
  SettlementTrack,
  SettlementTrackSchema,
  type Trip,
  TripSource,
} from '../../gen/lifeholder/permits/v1/permits_pb.ts'

// «Бумаги и дела → Личные документы» on lifeholder.permits.v1: the service, the short names the
// messages are keyed by (kind.passport, state.expiring) and the refresh after a change.

export type { Check, Document, Holder, Overview, Trip }
export { Decision, DocKind, DocState, ItemStatus, PermitsService, SettlementTrack, TripSource }

export const KINDS: readonly DocKind[] = [
  DocKind.PASSPORT,
  DocKind.RESIDENCE_PERMIT,
  DocKind.BLUE_CARD,
  DocKind.SETTLEMENT_PERMIT,
  DocKind.EU_PERMANENT,
  DocKind.FIKTION,
  DocKind.ID_CARD,
  DocKind.DRIVING_LICENCE,
  DocKind.HEALTH_CARD,
  DocKind.EAT_PIN_LETTER,
  DocKind.OTHER,
]

export type KindName =
  | 'passport'
  | 'residence_permit'
  | 'blue_card'
  | 'settlement_permit'
  | 'eu_permanent'
  | 'fiktion'
  | 'id_card'
  | 'driving_licence'
  | 'health_card'
  | 'eat_pin_letter'
  | 'other'
export type StateName =
  | 'valid'
  | 'expiring'
  | 'expired'
  | 'superseded'
  | 'unlimited'
  | 'undated'
  | 'proposed'
  | 'dismissed'

export const kindName = (k: DocKind) => (enumName(DocKindSchema, k) || 'other') as KindName
export const stateName = (s: DocState) => (enumName(DocStateSchema, s) || 'undated') as StateName
export const trackName = (s: SettlementTrack) =>
  (enumName(SettlementTrackSchema, s) || 'general') as 'blue_card' | 'skilled' | 'general'

export const LEVELS = ['', 'a1', 'a2', 'b1', 'b2', 'c1', 'c2'] as const

// Residence titles carry a title validity, a legal basis and may be unlimited.
export const RESIDENCE: ReadonlySet<DocKind> = new Set([
  DocKind.RESIDENCE_PERMIT,
  DocKind.BLUE_CARD,
  DocKind.SETTLEMENT_PERMIT,
  DocKind.EU_PERMANENT,
  DocKind.FIKTION,
])

// needsAction: the document has to be renewed (soon or already).
export const needsAction = (d: Document) =>
  d.status === ItemStatus.CONFIRMED &&
  (d.state === DocState.EXPIRING || d.state === DocState.EXPIRED)

// The date a document runs out: the residence title's, else the card's.
export function validUntil(d: Document): string | undefined {
  if (RESIDENCE.has(d.kind) && d.titleValidUntil) return d.titleValidUntil
  return d.expiresOn
}

// OPEN_TRIP_GRACE_DAYS mirrors the server (openTripGraceDays): a trip without a return date that
// started longer ago needs an explicit «still abroad», so a calendar trip whose return was not
// found is not confirmed as a stay of many months by one tap.
const OPEN_TRIP_GRACE_DAYS = 14

export function needsReturnChoice(
  leftOn: string,
  back: string | undefined,
  today: string,
): boolean {
  if (!leftOn || back) return false
  const limit = new Date(`${today}T00:00:00Z`)
  limit.setUTCDate(limit.getUTCDate() - OPEN_TRIP_GRACE_DAYS)
  return leftOn < limit.toISOString().slice(0, 10)
}

// useInvalidatePermits refreshes the overview after a change.
export function useInvalidatePermits(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: svcKey(PermitsService) }),
    [queryClient],
  )
}
