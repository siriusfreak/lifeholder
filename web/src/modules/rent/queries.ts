import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { enumName } from '../../api/restShape.ts'
import { svcKey } from '../../api/rpcKeys.ts'
import type { Money } from '../../gen/lifeholder/common/v1/money_pb.ts'
import {
  type Category,
  CategorySchema,
  Decision,
  type IncreaseRequest,
  type Lease,
  LeaseStatus,
  RentKind,
  RentKindSchema,
  RentService,
  type Statement,
  StepStatus,
} from '../../gen/lifeholder/rent/v1/rent_pb.ts'
import { householdDay } from '../../ui/kit/dates.ts'

// «Аренда» on lifeholder.rent.v1 (stage 4): the service, the short names the messages are keyed
// by (kind.standard, cat.heizung) and the sums the page, the drawers and the forms share.

export { RentService }

export const STEP_KINDS = [
  'start',
  '558',
  '557a',
  '557b',
  '559',
  '560',
  'agreement',
  'other',
] as const
export type StepKind = (typeof STEP_KINDS)[number]

export type RentKindName = 'standard' | 'index' | 'staffel'
export const rentKindName = (k: RentKind): RentKindName =>
  (enumName(RentKindSchema, k) || 'standard') as RentKindName

export type CategoryName =
  | 'grundsteuer'
  | 'wasser'
  | 'entwaesserung'
  | 'aufzug'
  | 'strassenreinigung'
  | 'muell'
  | 'hauswart'
  | 'reinigung'
  | 'winterdienst'
  | 'garten'
  | 'beleuchtung'
  | 'schornstein'
  | 'versicherung'
  | 'antenne'
  | 'waesche'
  | 'sonstige'
  | 'heizung'
  | 'warmwasser'
  | 'heiz_sonstige'
  | 'verwaltung'
  | 'instandhaltung'
  | 'unknown'
export const categoryName = (c: Category): CategoryName =>
  (enumName(CategorySchema, c) || 'unknown') as CategoryName

// The Heizkosten categories: the statement groups them apart from the Betriebskosten (BetrKV).
const HEATING = new Set<CategoryName>(['heizung', 'warmwasser', 'heiz_sonstige'])
export const isHeating = (c: Category) => HEATING.has(categoryName(c))

export function useInvalidateRent(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: svcKey(RentService) }),
    [queryClient],
  )
}

export const num = (m: Money | undefined): number => (m ? Number(m.amount) : 0)

// The name a tenancy goes by.
export function leaseName(l: Lease, fallback: string): string {
  return l.title || l.propertyAddress || l.landlord || fallback
}

// Warmmiete: the Kaltmiete now and the two advances.
export function warm(l: Lease): number | null {
  if (!l.outlook?.current) return null
  return num(l.outlook.current) + num(l.prepayOperating) + num(l.prepayHeating)
}

// The tenancy the page shows: the one asked for, else the first running one, else the first.
export function pickLease(leases: readonly Lease[], id: string): Lease | undefined {
  return (
    leases.find((l) => l.id === id) ??
    leases.find((l) => l.status === LeaseStatus.ACTIVE) ??
    leases.find((l) => l.status !== LeaseStatus.DISMISSED)
  )
}

export const isOpenRequest = (r: IncreaseRequest) => r.decision === Decision.OPEN
export const proposedSteps = (l: Lease) => l.steps.filter((s) => s.status === StepStatus.PROPOSED)

// Whether a statement still gives something to object to before its deadline.
export function objectable(s: Statement, today: string): boolean {
  const c = s.check
  if (!c?.objectionBy || c.objectionBy < today) return false
  return (
    num(c.heatCut) > 0 ||
    c.flags.some((f) => f === 'high' || f === 'not_allowed' || f === 'cable_after')
  )
}

// The year a statement settles (its period's end), for its group and the year picker.
export const statementYear = (s: Statement) =>
  (s.periodTo ?? s.periodFrom ?? s.receivedOn ?? '').slice(0, 4)

// Today in the household's zone (Europe/Berlin), not the browser's.
export function todayISO(now: Date = new Date()): string {
  return householdDay(now)
}

export { RentKind }
