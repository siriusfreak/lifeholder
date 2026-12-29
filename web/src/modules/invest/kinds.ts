import { useCallback } from 'react'
import type { DecisionKindDef } from '../../app/module.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { navMessages } from './navI18n.ts'

type Key = keyof (typeof navMessages)['ru']

export const FUND_KINDS = ['etf', 'fund'] as const
export const FUND_CATEGORIES = [
  'aktienfonds',
  'mischfonds',
  'immobilienfonds',
  'auslands_immobilienfonds',
  'sonstiger_fonds',
] as const
export type FundCategory = (typeof FUND_CATEGORIES)[number]

// The Teilfreistellung of each InvStG §2 fund category (§20 InvStG), in per cent.
export const TEILFREISTELLUNG: Readonly<Record<FundCategory, number>> = {
  aktienfonds: 30,
  mischfonds: 15,
  immobilienfonds: 60,
  auslands_immobilienfonds: 80,
  sonstiger_fonds: 0,
}

export function isFundCategory(v: string): v is FundCategory {
  return (FUND_CATEGORIES as readonly string[]).includes(v)
}

// A fund type plan's values in the reader's words: the security's kind, the InvStG category with its
// Teilfreistellung, a confirmation as yes or no.
function useInvestDecisionValue() {
  const t = useT(navMessages)
  return useCallback(
    (field: string, value: string): string | undefined => {
      if (field === 'kind' && (FUND_KINDS as readonly string[]).includes(value))
        return t(`decision.kind.${value as (typeof FUND_KINDS)[number]}`)
      if (field === 'fund_category' && isFundCategory(value))
        return t('decision.category', {
          name: t(`decision.category.${value}`),
          pct: TEILFREISTELLUNG[value],
        })
      if (field === 'confirmed' && (value === 'true' || value === 'false'))
        return t(value === 'true' ? 'decision.yes' : 'decision.no')
      return undefined
    },
    [t],
  )
}

// The invest module's plan kinds (internal/invest/fundtype.go) and how a decision card renders them:
// the title, the diff's fields and values in the reader's words, and the lead (what the new fund
// type means for the tax).
export const INVEST_DECISION_KINDS = {
  'invest.fund_type_set': {
    titleKey: 'decision.fundType',
    icon: 'trend',
    fields: {
      kind: 'decision.field.kind',
      fund_category: 'decision.field.fund_category',
      confirmed: 'decision.field.confirmed',
    },
    useValue: useInvestDecisionValue,
    lead: () => import('./decisions/FundTypeLead.tsx').then((m) => ({ default: m.FundTypeLead })),
  },
} as const satisfies Readonly<Record<string, DecisionKindDef<Key>>>

// The kinds «Инвестиции» lists as the agent's plans for its securities.
export const INVEST_PLAN_KINDS: readonly string[] = Object.keys(INVEST_DECISION_KINDS)
