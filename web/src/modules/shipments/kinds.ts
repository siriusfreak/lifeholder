import { useCallback } from 'react'
import type { DecisionKindDef } from '../../app/module.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import type { messages } from './i18n.ts'
import { parcelMessages } from './parcelMessages.ts'

type Key = keyof (typeof messages)['ru']

const STATUSES = [
  'pending',
  'in_transit',
  'out_for_delivery',
  'ready_for_pickup',
  'delivered',
  'exception',
  'returned',
  'expired',
] as const

// A parcel plan's status values in the reader's words (delivered → «доставлено»).
function useShipmentsDecisionValue() {
  const t = useT(parcelMessages)
  return useCallback(
    (field: string, value: string): string | undefined =>
      field === 'status' && (STATUSES as readonly string[]).includes(value)
        ? t(`status.${value as (typeof STATUSES)[number]}`)
        : undefined,
    [t],
  )
}

// The shipments module's plan kinds (internal/shipments/tools_plan.go) and how a decision card
// renders them: the title, the diff's fields and values in the reader's words, and the lead (what
// is settled about each parcel). A plan never carries a tracking number; the card names a parcel
// by the server's record label, the person's own.
export const SHIPMENTS_DECISION_KINDS = {
  'shipments.change': {
    titleKey: 'decision.change',
    icon: 'box',
    fields: {
      status: 'decision.field.status',
      delivered_on: 'decision.field.delivered_on',
      order: 'decision.field.order',
    },
    useValue: useShipmentsDecisionValue,
    lead: () => import('./decisions/ParcelLead.tsx').then((m) => ({ default: m.ParcelLead })),
  },
} as const satisfies Readonly<Record<string, DecisionKindDef<Key>>>

// The kinds «Гарантии и возвраты» lists as the agent's plans for its parcels.
export const SHIPMENTS_PLAN_KINDS: readonly string[] = Object.keys(SHIPMENTS_DECISION_KINDS)
