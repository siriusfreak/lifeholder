import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { enumName } from '../../api/restShape.ts'
import { svcKey } from '../../api/rpcKeys.ts'
import {
  DeliverySource,
  type Purchase,
  type Return,
  ReturnStatus,
  ReturnStatusSchema,
  type Shipment,
  ShipmentService,
  Status,
  StatusSchema,
} from '../../gen/lifeholder/shipments/v1/shipments_pb.ts'
import { householdDaysUntil } from '../../ui/kit/dates.ts'

// «Гарантии и возвраты» and the parcels on lifeholder.shipments.v1 (stage 4): the service, the
// short names the messages are keyed by (status.in_transit, status.awaiting) and the dates, names
// and groups the page, the drawers, the forms and the mail tabs' parcel card share.

export { ShipmentService }

export function useInvalidateShipments(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: svcKey(ShipmentService) }),
    [queryClient],
  )
}

// ---- purchases and returns ----

// Household calendar days from today to an ISO date (negative when past).
export function daysUntil(iso: string, now: Date = new Date()): number {
  return householdDaysUntil(iso, now)
}

export type DateKind = 'withdrawal' | 'presumption' | 'warranty' | 'garantie'

// The purchase's nearest consumer-law date still ahead (the one to act on).
export function nextDeadline(
  p: Purchase,
  now: Date = new Date(),
): { kind: DateKind; date: string } | undefined {
  const w = p.warranty
  if (!w) return undefined
  const dates: { kind: DateKind; date: string | undefined }[] = [
    // A Widerruf date counted from the order day (no delivery known) is not shown as a deadline.
    {
      kind: 'withdrawal',
      date: p.delivery === DeliverySource.ESTIMATED ? undefined : w.withdrawalUntil,
    },
    { kind: 'presumption', date: w.presumptionUntil },
    { kind: 'warranty', date: w.warrantyUntil },
    { kind: 'garantie', date: w.garantieUntil },
  ]
  let best: { kind: DateKind; date: string } | undefined
  for (const d of dates) {
    if (!d.date || daysUntil(d.date, now) < 0) continue
    if (!best || d.date < best.date) best = { kind: d.kind, date: d.date }
  }
  return best
}

// A purchase by its first item, else its shop (the order number then stays in the line under
// it), else the order number.
export function purchaseTitle(p: Pick<Purchase, 'items' | 'shopName' | 'orderRef'>): string {
  return p.items[0]?.trim() || p.shopName.trim() || p.orderRef
}

// The warranty list's search, case-insensitive over the items, the shop and the order number;
// every word of the query has to match.
export function matchesPurchase(p: Purchase, query: string): boolean {
  const words = query.toLocaleLowerCase().split(/\s+/).filter(Boolean)
  if (words.length === 0) return true
  const hay = [...p.items, p.shopName, p.orderRef].join(' ').toLocaleLowerCase()
  return words.every((w) => hay.includes(w))
}

export type ReturnStatusName = 'awaiting' | 'announced' | 'refunded' | 'dismissed'
export const returnStatusName = (s: ReturnStatus): ReturnStatusName =>
  (enumName(ReturnStatusSchema, s) || 'awaiting') as ReturnStatusName

// Still waiting for its money.
export const isOpenReturn = (r: Pick<Return, 'status'>) =>
  r.status === ReturnStatus.AWAITING || r.status === ReturnStatus.ANNOUNCED

// A return by its shop and item, else its order number; "" when the mail gave none of them
// (blank strings included), so callers fall back to «Возврат от <date>».
export function returnTitle(r: Pick<Return, 'merchant' | 'item' | 'orderRef'>): string {
  const parts = [r.merchant, r.item].map(visible).filter(Boolean)
  return parts.join(' · ') || visible(r.orderRef)
}

// What would render as nothing: spaces and zero-width characters.
function visible(s: string | undefined): string {
  return (s ?? '').replace(/[​-‍⁠﻿]/g, '').trim()
}

// ---- parcels ----

export type StatusName =
  | 'pending'
  | 'in_transit'
  | 'out_for_delivery'
  | 'ready_for_pickup'
  | 'delivered'
  | 'exception'
  | 'returned'
  | 'expired'
export const statusName = (s: Status): StatusName =>
  (enumName(StatusSchema, s) || 'pending') as StatusName

export function isActive(s: Status): boolean {
  return s !== Status.DELIVERED && s !== Status.RETURNED && s !== Status.EXPIRED
}

// The progress of Inbox.dc.html: five steps from «announced» to «delivered».
export function statusStep(s: Status): number {
  switch (s) {
    case Status.PENDING:
      return 1
    case Status.OUT_FOR_DELIVERY:
    case Status.READY_FOR_PICKUP:
      return 4
    case Status.DELIVERED:
    case Status.RETURNED:
      return 5
    default:
      return 3
  }
}

export type ParcelGroupId = 'active' | 'delivered' | 'closed'
export function parcelGroup(s: Pick<Shipment, 'status'>): ParcelGroupId {
  if (isActive(s.status)) return 'active'
  return s.status === Status.DELIVERED ? 'delivered' : 'closed'
}

// Legal-form suffixes written in their usual case when a shop key is turned back into a name.
const LEGAL_FORMS: Record<string, string> = {
  gmbh: 'GmbH',
  ag: 'AG',
  kg: 'KG',
  se: 'SE',
  ug: 'UG',
  ohg: 'OHG',
  co: 'Co.',
  ltd: 'Ltd',
  llc: 'LLC',
  inc: 'Inc.',
  bv: 'B.V.',
}

// A shop the server knows only by its key («example_shop_gmbh») as a name («Example Shop GmbH»),
// a one-word key capitalised; a real name passes through unchanged.
export function shopLabel(name: string): string {
  if (!/^[a-z][a-z0-9]*(?:_[a-z0-9]+)*$/.test(name)) return name
  return name
    .split('_')
    .map((w) => LEGAL_FORMS[w] ?? w.charAt(0).toUpperCase() + w.slice(1))
    .join(' ')
}

// A parcel on the way shows «нет новостей N дней» once the silence is this long; a closed one always.
export const QUIET_DAYS = 5

export function showsNoNews(s: Pick<Shipment, 'status' | 'daysSinceNews'>): boolean {
  return s.status === Status.EXPIRED || (isActive(s.status) && s.daysSinceNews >= QUIET_DAYS)
}

// Last digits only in lists («00340434…0781»): the full number is in the drawer.
export function shortNumber(n: string): string {
  return n.length > 14 ? `${n.slice(0, 8)}…${n.slice(-4)}` : n
}

// The name a parcel goes by: what is inside and the shop, else its short number.
export function parcelTitle(s: Shipment): string {
  return (
    [s.label, s.order?.shopName ? shopLabel(s.order.shopName) : ''].filter(Boolean).join(' · ') ||
    shortNumber(s.trackingNumber)
  )
}

export { ReturnStatus, Status }
