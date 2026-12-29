import type { DecisionKindDef } from '../../../app/module.ts'
import { useMoneyDecisionValue } from '../decisionValues.ts'
import type { messages } from '../i18n.ts'

type Key = keyof (typeof messages)['ru']

// The money module's plan kinds and how a decision card renders each (app/module.ts
// DecisionKindDef): title, icon, field labels, values in the reader's words, and the kind's own
// lead above the diff (loaded with the first card of the kind).
export const MONEY_DECISION_KINDS = {
  'finance.bulk_edit': {
    titleKey: 'decision.bulkEdit',
    icon: 'card',
    fields: { kind: 'decision.field.op' },
    useValue: useMoneyDecisionValue,
    lead: () => import('./Leads.tsx').then((m) => ({ default: m.BulkEditLead })),
  },
  'finance.set_category': {
    titleKey: 'decision.setCategory',
    icon: 'tag',
    useValue: useMoneyDecisionValue,
  },
  'finance.receipt_resolve': {
    titleKey: 'decision.receiptResolve',
    icon: 'receipt',
    lead: () => import('./Leads.tsx').then((m) => ({ default: m.ReceiptResolveLead })),
  },
  'finance.klarna_split': {
    titleKey: 'decision.klarnaSplit',
    icon: 'receipt',
  },
  'finance.links': {
    titleKey: 'decision.links',
    icon: 'link',
    fields: { link: 'decision.field.link', receipt: 'decision.field.receipt' },
    useValue: useMoneyDecisionValue,
    lead: () => import('./Leads.tsx').then((m) => ({ default: m.LinksLead })),
  },
  'finance.merchant_rule': {
    titleKey: 'decision.merchantRule',
    icon: 'rule',
    fields: { match: 'decision.field.match', no_auto: 'decision.field.no_auto' },
    useValue: useMoneyDecisionValue,
    lead: () => import('./Leads.tsx').then((m) => ({ default: m.MerchantRuleLead })),
  },
} as const satisfies Readonly<Record<string, DecisionKindDef<Key>>>

export type MoneyPlanKind = keyof typeof MONEY_DECISION_KINDS

// The kinds «На проверке» lists as the agent's money plans.
export const MONEY_PLAN_KINDS = Object.keys(MONEY_DECISION_KINDS) as readonly MoneyPlanKind[]
