import { useCallback } from 'react'
import type { DecisionKindDef } from '../../app/module.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { messages } from './i18n.ts'

type Key = keyof (typeof messages)['ru']

const STATUSES = ['suggested', 'active', 'ignored', 'cancelled'] as const
const OPS = ['confirm', 'ignore', 'rename'] as const

// A plan's status and operation values in the reader's words (active → «активна»).
function useSubsDecisionValue() {
  const t = useT(messages)
  return useCallback(
    (field: string, value: string): string | undefined => {
      if (field === 'status' && (STATUSES as readonly string[]).includes(value))
        return t(`status.${value as (typeof STATUSES)[number]}`)
      if (field === 'op' && (OPS as readonly string[]).includes(value))
        return t(`decision.op.${value as (typeof OPS)[number]}`)
      return undefined
    },
    [t],
  )
}

// The subscriptions module's plan kinds (internal/subscriptions/tools_plan.go) and how a decision
// card renders them: the title, the diff's fields and values in the reader's words, and the lead
// (the operations and each new name in full).
export const SUBS_DECISION_KINDS = {
  'subscriptions.change': {
    titleKey: 'decision.change',
    icon: 'repeat',
    fields: {
      status: 'decision.field.status',
      name: 'decision.field.name',
      op: 'decision.field.op',
    },
    useValue: useSubsDecisionValue,
    lead: () => import('./decisions/ChangeLead.tsx').then((m) => ({ default: m.ChangeLead })),
  },
} as const satisfies Readonly<Record<string, DecisionKindDef<Key>>>

// The kinds «Подписки» lists as the agent's plans for its records.
export const SUBS_PLAN_KINDS: readonly string[] = Object.keys(SUBS_DECISION_KINDS)
