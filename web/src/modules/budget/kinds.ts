import { useCallback } from 'react'
import type { DecisionKindDef } from '../../app/module.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { messages } from './i18n.ts'

type Key = keyof (typeof messages)['ru']

// A budget plan's values in the reader's words: a limit as money, rollover as on or off.
function useBudgetDecisionValue() {
  const t = useT(messages)
  const { fmt } = useLocale()
  return useCallback(
    (field: string, value: string): string | undefined => {
      if (field === 'amount' && value !== '' && !Number.isNaN(Number(value)))
        return fmt.money(value)
      if (field === 'rollover' && (value === 'true' || value === 'false'))
        return t(value === 'true' ? 'decision.rollover.on' : 'decision.rollover.off')
      return undefined
    },
    [t, fmt],
  )
}

// The budget module's plan kinds (internal/budget/tools_plan.go) and how a decision card renders
// them: the title, the diff's fields and values in the reader's words, and the lead (each envelope
// with its category, the limit before and after and what the period has spent).
export const BUDGET_DECISION_KINDS = {
  'budget.change': {
    titleKey: 'decision.change',
    icon: 'pie',
    fields: {
      amount: 'decision.field.amount',
      rollover: 'decision.field.rollover',
    },
    useValue: useBudgetDecisionValue,
    lead: () => import('./decisions/EnvelopeLead.tsx').then((m) => ({ default: m.EnvelopeLead })),
  },
} as const satisfies Readonly<Record<string, DecisionKindDef<Key>>>

// The kinds «Бюджет» lists as the agent's plans for its envelopes.
export const BUDGET_PLAN_KINDS: readonly string[] = Object.keys(BUDGET_DECISION_KINDS)
