import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { defaultBaseUrl } from '../../api/client.ts'
import { enumName } from '../../api/restShape.ts'
import { svcKey } from '../../api/rpcKeys.ts'
import {
  AttachmentRole,
  AttachmentRoleSchema,
  Category,
  CategorySchema,
  type Finding,
  FindingCode,
  FindingCodeSchema,
  FindingSeverity,
  InventoryService,
  type Item,
} from '../../gen/lifeholder/inventory/v1/inventory_pb.ts'
import { householdDay } from '../../ui/kit/dates.ts'

// «Страхование» (inventory and the Hausrat check) on lifeholder.inventory.v1 (stage 4): the
// service, the short names the messages are keyed by (cat.electronics, role.photo) and the helpers
// the list, the drawer and the forms share.

export { InventoryService }

export type CategoryName =
  | 'electronics'
  | 'computer'
  | 'phone'
  | 'appliance'
  | 'kitchen'
  | 'furniture'
  | 'textiles'
  | 'clothing'
  | 'jewellery'
  | 'watch'
  | 'art'
  | 'bike'
  | 'sports'
  | 'tools'
  | 'media'
  | 'music'
  | 'baby'
  | 'other'
export const categoryName = (c: Category): CategoryName =>
  (enumName(CategorySchema, c) || 'other') as CategoryName
export const CATEGORIES: readonly Category[] = Object.values(Category).filter(
  (c): c is Category => typeof c === 'number' && c !== Category.UNSPECIFIED,
)

export type RoleName = 'photo' | 'receipt' | 'manual' | 'other'
export const roleName = (r: AttachmentRole): RoleName =>
  (enumName(AttachmentRoleSchema, r) || 'other') as RoleName
export const ROLES: readonly AttachmentRole[] = [
  AttachmentRole.PHOTO,
  AttachmentRole.RECEIPT,
  AttachmentRole.MANUAL,
  AttachmentRole.OTHER,
]

export type FindingName =
  | 'ok'
  | 'no_sum'
  | 'no_area'
  | 'below_items'
  | 'below_items_waived'
  | 'below_rule'
  | 'verzicht_void'
  | 'ask_verzicht'
  | 'valuables_cap'
export const findingName = (f: FindingCode): FindingName =>
  (enumName(FindingCodeSchema, f) || 'ok') as FindingName

// A finding that asks for something (a sum below the things, a missing area …), not the «all
// good» one.
export const isProblem = (f: Finding) =>
  f.severity === FindingSeverity.WARNING || f.severity === FindingSeverity.CRITICAL

// Wertsachen by default (the server applies the same rule when valuable is not sent).
export function defaultValuable(c: Category): boolean {
  return c === Category.JEWELLERY || c === Category.WATCH || c === Category.ART
}

export function useInvalidateInventory(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: svcKey(InventoryService) }),
    [queryClient],
  )
}

// The later of the Gewährleistung and the Garantie.
export function warrantyEnd(it: Pick<Item, 'warrantyUntil' | 'garantieUntil'>): string | null {
  const dates = [it.warrantyUntil, it.garantieUntil].filter((d): d is string => !!d).sort()
  return dates.at(-1) ?? null
}

// The same-origin link to the claim pack (a plain download, ARCH-V2 §2.5): the selected items,
// else every item (of a room).
export function claimPackUrl(
  kind: 'html' | 'zip',
  ids: readonly string[],
  room: string,
  base: string = defaultBaseUrl(),
): string {
  const q = new URLSearchParams()
  if (ids.length > 0) q.set('ids', ids.join(','))
  if (room) q.set('room', room)
  const qs = q.toString()
  return `${base}/inventory/claim-pack.${kind}${qs ? `?${qs}` : ''}`
}

// A policy's name, once when it is the insurer's.
export function policyLabel(p: { name: string; insurer?: string; numberTail?: string }): string {
  const parts = [p.name]
  if (p.insurer && p.insurer.trim().toLowerCase() !== p.name.trim().toLowerCase()) {
    parts.push(p.insurer)
  }
  if (p.numberTail) parts.push(`…${p.numberTail}`)
  return parts.join(' · ')
}

// Today in the household's zone (Europe/Berlin), not the browser's.
export function todayISO(now: Date = new Date()): string {
  return householdDay(now)
}

export { FindingCode }
