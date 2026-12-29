import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { postForm } from '../../api/plainHttp.ts'
import { enumName } from '../../api/restShape.ts'
import { svcKey } from '../../api/rpcKeys.ts'
import type { Money } from '../../gen/lifeholder/common/v1/money_pb.ts'
import {
  ContractStatus,
  ContractStatusSchema,
  type ContractView,
  type GetUtilitiesResponse,
  Kind,
  KindSchema,
  type MeterView,
  type Reading,
  type Source,
  SourceSchema,
  SupplyType,
  type SwitchView,
  Unit,
  UtilityService,
} from '../../gen/lifeholder/utilities/v1/utilities_pb.ts'
import { householdDay } from '../../ui/kit/dates.ts'

// «Коммуналка» on lifeholder.utilities.v1 (stage 4): the service, the short names the messages are
// keyed by (kind.gas, unit.kwh) and what the list, the drawer and the forms derive from the one
// overview: a row per meter with its contracts, its last reading and its year.

export { UtilityService }

export type KindName = 'electricity' | 'gas' | 'water' | 'heat'
export const kindName = (k: Kind): KindName =>
  (enumName(KindSchema, k) || 'electricity') as KindName
export const unitName = (u: Unit): 'kwh' | 'm3' => (u === Unit.M3 ? 'm3' : 'kwh')
export type SourceName = 'manual' | 'photo' | 'bill' | 'letter' | 'portal'
export const sourceName = (s: Source): SourceName =>
  (enumName(SourceSchema, s) || 'manual') as SourceName
export type StatusName = 'requested' | 'confirmed' | 'active' | 'ended' | 'withdrawn'
export const statusName = (s: ContractStatus): StatusName =>
  (enumName(ContractStatusSchema, s) || 'active') as StatusName

export const KINDS: readonly Kind[] = [Kind.ELECTRICITY, Kind.GAS, Kind.WATER, Kind.HEAT]

export function useInvalidateUtilities(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: svcKey(UtilityService) }),
    [queryClient],
  )
}

export const num = (m: Money | undefined): number => (m ? Number(m.amount) : 0)

// One row of the list: a meter with the contracts that supplied it (in supply order), or a
// contract whose meter the caller does not see.
export interface MeterRow {
  id: string
  kind: Kind
  unit: Unit
  number: string
  meter?: MeterView | undefined
  contracts: ContractView[]
  readings: Reading[]
}

export function meterRows(o: GetUtilitiesResponse): MeterRow[] {
  const byId = new Map(o.contracts.map((c) => [c.contract?.id ?? '', c]))
  const shown = new Set(o.meters.flatMap((m) => m.contractIds))
  const rows: MeterRow[] = o.meters.map((m) => ({
    id: m.meter?.id ?? '',
    kind: m.meter?.kind ?? Kind.ELECTRICITY,
    unit: m.meter?.unit ?? Unit.KWH,
    number: m.meter?.meterNumber ?? '',
    meter: m,
    contracts: m.contractIds.map((id) => byId.get(id)).filter((c): c is ContractView => !!c),
    readings: m.readings,
  }))
  for (const c of o.contracts) {
    const k = c.contract
    if (!k || shown.has(k.id)) continue
    rows.push({
      id: `contract-${k.id}`,
      kind: k.kind,
      unit: k.unit,
      number: k.meterNumber,
      contracts: [c],
      readings: c.readings,
    })
  }
  return rows
}

// The contract supplying the meter now: a running one, else the latest.
export function currentContract(r: MeterRow): ContractView | undefined {
  return (
    [...r.contracts].reverse().find((c) => c.contract?.status === ContractStatus.ACTIVE) ??
    r.contracts.at(-1)
  )
}

export const lastReading = (r: MeterRow): Reading | undefined => r.readings.at(-1)

// The last 365 days and the calendar year before, for the trend.
export function yearUnits(
  r: MeterRow,
): { units: number; before?: number; estimated: boolean } | null {
  const years = r.meter?.years ?? []
  const rolling = years.find((y) => y.rolling)
  if (!rolling) return null
  const full = years.filter((y) => !y.rolling).sort((a, b) => b.year - a.year)[0]
  return {
    units: Number(rolling.units),
    ...(full ? { before: Number(full.units) } : {}),
    estimated: rolling.estimated,
  }
}

// Abschläge a month of the contracts that run now.
export function abschlag(r: MeterRow): number {
  return r.contracts
    .filter((c) => c.contract?.status === ContractStatus.ACTIVE)
    .reduce((sum, c) => sum + num(c.contract?.abschlag), 0)
}

// What the row asks for: a reading (none for over a month), the Abschlag (the projection misses by
// more than the threshold), the basic supply (Grundversorgung costs more), or nothing.
export type RowState = 'abschlag' | 'reading' | 'basic' | 'ok'
export function rowState(r: MeterRow, today: string): RowState {
  const c = currentContract(r)
  const p = c?.projection
  if (p?.overThreshold && num(p.balance) < 0) return 'abschlag'
  const last = lastReading(r)
  if (
    c?.contract?.status === ContractStatus.ACTIVE &&
    (!last || daysBetween(last.readOn, today) > 35)
  )
    return 'reading'
  if (c?.contract && c.contract.supplyType !== SupplyType.NORMAL) return 'basic'
  return 'ok'
}

export function daysBetween(a: string, b: string): number {
  return Math.round((Date.parse(`${b}T12:00:00`) - Date.parse(`${a}T12:00:00`)) / 86_400_000)
}

// Today in the household's zone (Europe/Berlin), not the browser's.
export function todayISO(now: Date = new Date()): string {
  return householdDay(now)
}

// The switches still running (a closed one is history).
export const openSwitches = (o: GetUtilitiesResponse): SwitchView[] =>
  o.switches.filter((s) => !s.switch?.closedAt)

// A step of a switch or an alert still to do.
export const openStep = (s: { state: string }) => s.state === 'due' || s.state === 'overdue'

// What a meter photo says (POST /api/utilities/scan, a plain upload: ARCH-V2 §2.5). It stores
// nothing; the person checks the value and saves it as a reading.
export interface ScanResult {
  readable: boolean
  value?: string
  meter_number: string
  unit?: 'kwh' | 'm3'
  meter_id?: string
  contract_id?: string
}

export function scanPhoto(photo: File): Promise<ScanResult> {
  const form = new FormData()
  form.append('photo', photo, photo.name)
  return postForm<ScanResult>('/utilities/scan', form)
}
