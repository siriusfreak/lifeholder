import { useCallback } from 'react'
import type { DecisionKindDef } from '../../app/module.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import type { IconName } from '../../ui/icons.tsx'
import { manifestMessages } from './manifestMessages.ts'

type Key = keyof (typeof manifestMessages)['ru']

// The diff fields the tax plans change (the actions' state, internal/tax/tools_*.go,
// taxworkroom, calendar workdays): their labels; status, title, kind, category and commute_mode
// take the queue's generic ones.
const FIELDS = {
  decision: 'decision.field.decision',
  work_share: 'decision.field.work_share',
  tax_year: 'decision.field.tax_year',
  deductible_eur: 'decision.field.deductible_eur',
  person: 'decision.field.person',
  amount_eur: 'decision.field.amount_eur',
  amount_user: 'decision.field.amount_user',
  amount_estimated: 'decision.field.amount_estimated',
  start_on: 'decision.field.start_on',
  end_on: 'decision.field.end_on',
  destination: 'decision.field.destination',
  rate_key: 'decision.field.rate_key',
  car_km: 'decision.field.car_km',
  breakfasts: 'decision.field.breakfasts',
  lunches: 'decision.field.lunches',
  dinners: 'decision.field.dinners',
  hotel_breakfast: 'decision.field.hotel_breakfast',
  reimbursed_travel: 'decision.field.reimbursed_travel',
  reimbursed_meals: 'decision.field.reimbursed_meals',
  reimbursement_known: 'decision.field.reimbursement_known',
  breakfast: 'decision.field.breakfast',
  share: 'decision.field.share',
  count: 'decision.field.count',
  rate_eur: 'decision.field.rate_eur',
  extra_costs_eur: 'decision.field.extra_costs_eur',
  excluded: 'decision.field.excluded',
  type: 'decision.field.type',
  type_source: 'decision.field.type_source',
  rechtsschutz_work_share: 'decision.field.rechtsschutz_work_share',
  kfz_haftpflicht_share: 'decision.field.kfz_haftpflicht_share',
  unfall_work_share: 'decision.field.unfall_work_share',
  pkv_basis_share: 'decision.field.pkv_basis_share',
  exclusive_use: 'decision.field.exclusive_use',
  not_passage: 'decision.field.not_passage',
  same_work: 'decision.field.same_work',
  mittelpunkt: 'decision.field.mittelpunkt',
  shared_pct: 'decision.field.shared_pct',
  periods: 'decision.field.periods',
  costs: 'decision.field.costs',
  overrides: 'decision.field.overrides',
  joint_return: 'decision.field.joint_return',
  channel: 'decision.field.channel',
  allocation: 'decision.field.allocation',
} as const satisfies Readonly<Record<string, Key>>

// The values each field takes, in the reader's words; any other value stays as the server sent it.
const VALUES: Readonly<Record<string, readonly string[]>> = {
  decision: ['pending', 'accepted', 'rejected', 'private', 'reimbursed'],
  status: [
    'suggested',
    'confirmed',
    'rejected',
    'accepted',
    'open',
    'dismissed',
    'resolved',
    'excluded',
    'linked',
    'detected',
    'ended',
  ],
  kind: [
    'business',
    'interview',
    'transport',
    'lodging',
    'other',
    'reimbursement',
    'removal',
    'office',
    'home_office',
    'business_trip',
    'vacation',
    'sick',
    'holiday',
    'off',
    'weekend',
  ],
  commute_mode: ['auto', 'pauschale'],
  channel: ['bank', 'remittance', 'cash', 'ewallet'],
  allocation: ['abrechnung', 'vorauszahlung'],
  mittelpunkt: ['yes', 'no'],
}

// A tax plan's value in the reader's words (accepted → «принято», true → «да»), undefined to keep
// it as sent.
export function useTaxDecisionValue() {
  const t = useT(manifestMessages)
  return useCallback(
    (field: string, value: string): string | undefined => {
      if (value === 'true' || value === 'false') return t(`decision.value.${value}`)
      if (VALUES[field]?.includes(value)) return t(`decision.value.${value}` as Key)
      return undefined
    },
    [t],
  )
}

type LeadName =
  | 'ItemLead'
  | 'PurchaseLead'
  | 'FindingLead'
  | 'TripLead'
  | 'ApplicationsLead'
  | 'WorkroomLead'
  | 'InsuranceLead'
  | 'CommuteLead'
  | 'WorkdaysLead'
  | 'ExtraLead'

// One chunk with every tax lead: it loads with the first tax card in the queue.
function lead(name: LeadName) {
  return () => import('./decisions/leads.tsx').then((m) => ({ default: m[name] }))
}

function kind(titleKey: Key, icon: IconName, name: LeadName) {
  return { titleKey, icon, fields: FIELDS, useValue: useTaxDecisionValue, lead: lead(name) }
}

// The tax plan kinds (internal/tax/tools_*.go, taxworkroom, calendar workdays) and how a decision
// card renders them: the title, the diff's fields and values in the reader's words, and the lead
// (what the plan does, from its params).
export const TAX_DECISION_KINDS = {
  'tax.item_decide': kind('decision.itemDecide', 'receipt', 'ItemLead'),
  'tax.purchase_decide': kind('decision.purchaseDecide', 'receipt', 'PurchaseLead'),
  'tax.finding_status': kind('decision.findingStatus', 'alert', 'FindingLead'),
  'tax.trip_plan': kind('decision.tripPlan', 'calendar', 'TripLead'),
  'tax.applications_plan': kind('decision.applications', 'file', 'ApplicationsLead'),
  'tax.arbeitszimmer_set': kind('decision.arbeitszimmer', 'home', 'WorkroomLead'),
  'tax.insurance_set': kind('decision.insurance', 'shield', 'InsuranceLead'),
  'tax.person_commute': kind('decision.commute', 'calendar', 'CommuteLead'),
  'calendar.workdays_set': kind('decision.workdays', 'calendar', 'WorkdaysLead'),
  'tax.extra': kind('decision.extra', 'receipt', 'ExtraLead'),
} as const satisfies Readonly<Record<string, DecisionKindDef<Key>>>

// The plan kinds of the tax actions, shown on «Сводка» as the agent's proposals.
export const TAX_PLAN_KINDS: readonly string[] = Object.keys(TAX_DECISION_KINDS)
