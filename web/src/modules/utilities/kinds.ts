import { useCallback } from 'react'
import type { DecisionKindDef } from '../../app/module.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { messages } from './i18n.ts'

type Key = keyof (typeof messages)['ru']

const SOURCES = ['manual', 'photo', 'bill', 'letter', 'portal'] as const
const KINDS = ['actual', 'estimated', 'supplier_estimate'] as const

// A reading plan's values in the reader's words (letter → «из письма», estimated → «оценка»).
function useUtilitiesDecisionValue() {
  const t = useT(messages)
  return useCallback(
    (field: string, value: string): string | undefined => {
      if (field === 'source' && (SOURCES as readonly string[]).includes(value))
        return t(`readings.src.${value as (typeof SOURCES)[number]}`)
      if (field === 'reading_kind' && (KINDS as readonly string[]).includes(value))
        return t(`decision.kind.${value as (typeof KINDS)[number]}`)
      return undefined
    },
    [t],
  )
}

// The utilities module's plan kinds (internal/utilities/tools_reading.go, tools_contract.go,
// tools_switch.go) and how a decision card
// renders them: the title, the diff's fields and values in the reader's words, and the lead (each
// reading with its meter, day and the jump since the meter's previous reading).
export const UTILITIES_DECISION_KINDS = {
  'utilities.reading': {
    titleKey: 'decision.reading',
    icon: 'bolt',
    fields: {
      value: 'decision.field.value',
      reading_kind: 'decision.field.reading_kind',
      source: 'decision.field.source',
    },
    useValue: useUtilitiesDecisionValue,
    lead: () => import('./decisions/ReadingLead.tsx').then((m) => ({ default: m.ReadingLead })),
  },
  'utilities.contract': {
    titleKey: 'decision.contract',
    icon: 'bolt',
    fields: {
      meter: 'decision.field.meter',
      provider: 'decision.field.provider',
      supply_type: 'decision.field.supply_type',
      supply_from: 'decision.field.supply_from',
      supply_to: 'decision.field.supply_to',
      confirmed_on: 'decision.field.confirmed_on',
      contract_number: 'decision.field.contract_number',
      customer_number: 'decision.field.customer_number',
      abschlag: 'decision.field.abschlag',
      bonus_amount: 'decision.field.bonus_amount',
      bonus_due_on: 'decision.field.bonus_due_on',
    },
  },
  'utilities.switch': {
    titleKey: 'decision.switch',
    icon: 'bolt',
    fields: {
      from_contract: 'decision.field.from_contract',
      via_contract: 'decision.field.via_contract',
      to_contract: 'decision.field.to_contract',
      expected_start: 'decision.field.expected_start',
      closed: 'decision.field.closed',
    },
  },
} as const satisfies Readonly<Record<string, DecisionKindDef<Key>>>

// The kinds «Коммуналка» lists as the agent's plans for its meters.
export const UTILITIES_PLAN_KINDS: readonly string[] = Object.keys(UTILITIES_DECISION_KINDS)
