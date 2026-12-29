import type { JsonObject, JsonValue } from '@bufbuild/protobuf'
import { PlanLead, paramList, paramObj, paramStr } from '../../../components/decisions/PlanLead.tsx'
import type { Decision } from '../../../components/decisions/queries.ts'
import { type TFunction, useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { useTaxDecisionValue } from '../kinds.ts'
import { type LeadKey, leadMessages } from './i18n.ts'

// The leads of the tax decision cards (kinds.ts): what a plan does, from its params (the
// author's; the spouse's card shows the server's diff alone), one line per kind of change with
// how many records it touches. The records themselves are the diff's rows below, named by the
// server. Whatever the agent wrote (a trip's title) is plain text, never a link.

type Props = { decision: Decision }

function paramNum(v: JsonValue | undefined): number | undefined {
  return typeof v === 'number' ? v : undefined
}

// Counts the entries of a list by a key; the lines keep the order of keys.
function counted<K extends string>(
  t: TFunction<LeadKey>,
  list: readonly JsonObject[],
  keyOf: (x: JsonObject) => string,
  keys: readonly K[],
  label: (k: K) => LeadKey,
): string[] {
  const n = new Map<string, number>()
  for (const x of list) n.set(keyOf(x), (n.get(keyOf(x)) ?? 0) + 1)
  return keys.filter((k) => n.get(k)).map((k) => t(label(k), { n: n.get(k) ?? 0 }))
}

function yearNote(t: TFunction<LeadKey>, params: JsonObject | undefined): string | undefined {
  const year = paramNum(params?.year)
  return year ? t('year', { year }) : undefined
}

function Lead({
  items,
  note,
  testId,
}: {
  items: string[]
  note?: string | undefined
  testId: string
}) {
  const t = useT(leadMessages)
  return <PlanLead label={t('label')} items={items} note={note} testId={testId} />
}

// tax.item_decide: {year, items[{id, decision: accept|decline|undecided}]}.
export function ItemLead({ decision: d }: Props) {
  const t = useT(leadMessages)
  const items = counted(
    t,
    paramList(d.params?.items),
    (x) => paramStr(x.decision),
    ['accept', 'decline', 'undecided'] as const,
    (k) => `item.${k}`,
  )
  return <Lead items={items} note={yearNote(t, d.params)} testId="tax-item-lead" />
}

// tax.purchase_decide: {year, lines[{id, decision?, work_share?, category?, amount_eur?,
// person_user_id?}]}.
export function PurchaseLead({ decision: d }: Props) {
  const t = useT(leadMessages)
  const lines = paramList(d.params?.lines)
  const items = counted(
    t,
    lines,
    (x) => paramStr(x.decision),
    ['accept', 'reject', 'private', 'reimbursed', 'undecided'] as const,
    (k) => `purchase.${k}`,
  )
  const has = (f: string) => lines.filter((x) => x[f] !== undefined && x[f] !== null).length
  for (const [f, key] of [
    ['work_share', 'purchase.share'],
    ['category', 'purchase.category'],
    ['amount_eur', 'purchase.amount'],
    ['person_user_id', 'purchase.person'],
  ] as const) {
    const n = has(f)
    if (n > 0) items.push(t(key, { n }))
  }
  return <Lead items={items} note={yearNote(t, d.params)} testId="tax-purchase-lead" />
}

// tax.finding_status: {ids, status: open|dismissed}.
export function FindingLead({ decision: d }: Props) {
  const t = useT(leadMessages)
  const status = paramStr(d.params?.status)
  const n = Array.isArray(d.params?.ids) ? d.params.ids.length : 0
  const items =
    n > 0 && (status === 'open' || status === 'dismissed') ? [t(`finding.${status}`, { n })] : []
  return <Lead items={items} testId="tax-finding-lead" />
}

function claimLine(t: TFunction<LeadKey>, claim: JsonObject | undefined): string[] {
  if (!claim) return []
  const out: string[] = []
  const status = paramStr(claim.status)
  if (status === 'accepted' || status === 'dismissed' || status === 'suggested')
    out.push(t(`claim.${status}`))
  if (typeof claim.share === 'boolean') out.push(t(claim.share ? 'claim.share' : 'claim.private'))
  return out
}

// tax.trip_plan: {year, trip_id?, create?, trip{title, destination, start_on, end_on, …},
// add_costs[], costs[], claim{status, share}}.
export function TripLead({ decision: d }: Props) {
  const t = useT(leadMessages)
  const { fmt } = useLocale()
  const p = d.params
  const trip = paramObj(p?.trip)
  const title = paramStr(trip?.title)
  const create = p?.create === true
  const items: string[] = []
  if (create) items.push(title ? t('trip.create', { title }) : t('trip.createBare'))
  else if (trip && Object.keys(trip).length > 0)
    items.push(title ? t('trip.change', { title }) : t('trip.changeBare'))
  const from = paramStr(trip?.start_on)
  const to = paramStr(trip?.end_on)
  if (from && to)
    items.push(
      t('trip.when', { from: fmt.date(`${from}T12:00:00`), to: fmt.date(`${to}T12:00:00`) }),
    )
  const place = paramStr(trip?.destination)
  if (place) items.push(t('trip.where', { place }))
  const added = paramList(p?.add_costs).length
  if (added > 0) items.push(t('trip.addCosts', { n: added }))
  const costs = paramList(p?.costs).length
  if (costs > 0) items.push(t('trip.costs', { n: costs }))
  items.push(...claimLine(t, paramObj(p?.claim)))
  return <Lead items={items} note={yearNote(t, p)} testId="tax-trip-lead" />
}

// tax.applications_plan: {year, claim{status, share, count, …}, mails[{id, excluded}]}.
export function ApplicationsLead({ decision: d }: Props) {
  const t = useT(leadMessages)
  const p = d.params
  const claim = paramObj(p?.claim)
  const items = claimLine(t, claim)
  const count = paramNum(claim?.count)
  if (count !== undefined) items.push(t('apps.count', { n: count }))
  items.push(
    ...counted(
      t,
      paramList(p?.mails),
      (x) => (x.excluded === true ? 'excluded' : 'included'),
      ['excluded', 'included'] as const,
      (k) => `apps.${k}`,
    ),
  )
  return <Lead items={items} note={yearNote(t, p)} testId="tax-applications-lead" />
}

// tax.arbeitszimmer_set: {year, setup|null, base}.
export function WorkroomLead({ decision: d }: Props) {
  const t = useT(leadMessages)
  const year = paramNum(d.params?.year) ?? 0
  const setup = paramObj(d.params?.setup)
  const items = setup
    ? [
        t('room.set', {
          year,
          periods: Array.isArray(setup.periods) ? setup.periods.length : 0,
          costs: Array.isArray(setup.costs) ? setup.costs.length : 0,
        }),
      ]
    : [t('room.clear', { year })]
  return <Lead items={items} testId="tax-workroom-lead" />
}

const SHARES = [
  'rechtsschutz_work_share',
  'kfz_haftpflicht_share',
  'unfall_work_share',
  'pkv_basis_share',
] as const

// tax.insurance_set: {id, type?, status?, <share>?…}.
export function InsuranceLead({ decision: d }: Props) {
  const t = useT(leadMessages)
  const p = d.params
  const items: string[] = []
  const status = paramStr(p?.status)
  if (
    status === 'confirmed' ||
    status === 'dismissed' ||
    status === 'ended' ||
    status === 'detected'
  )
    items.push(t(`insurance.${status}`))
  const type = paramStr(p?.type)
  if (type) items.push(t('insurance.type', { type }))
  const shares = SHARES.filter((k) => p?.[k] !== undefined && p[k] !== null).length
  if (shares > 0) items.push(t('insurance.shares', { n: shares }))
  return <Lead items={items} testId="tax-insurance-lead" />
}

// tax.person_commute: {year, user_id, commute_mode: auto|pauschale}.
export function CommuteLead({ decision: d }: Props) {
  const t = useT(leadMessages)
  const mode = paramStr(d.params?.commute_mode)
  const year = paramNum(d.params?.year) ?? 0
  const items = mode === 'auto' || mode === 'pauschale' ? [t(`commute.${mode}`, { year })] : []
  return <Lead items={items} testId="tax-commute-lead" />
}

// calendar.workdays_set: {days[{day, kind}]}: how many days become each kind.
export function WorkdaysLead({ decision: d }: Props) {
  const t = useT(leadMessages)
  const value = useTaxDecisionValue()
  const n = new Map<string, number>()
  for (const x of paramList(d.params?.days)) {
    const k = paramStr(x.kind)
    if (k) n.set(k, (n.get(k) ?? 0) + 1)
  }
  const items = [...n].map(([k, c]) => t('days.kind', { kind: value('kind', k) ?? k, n: c }))
  return <Lead items={items} testId="tax-workdays-lead" />
}

const EXTRA_OPS = {
  medical_line: 'extra.medical',
  care_share: 'extra.care',
  unterhalt_payment: 'extra.unterhalt',
  nebenkosten_allocation: 'extra.nebenkosten',
} as const satisfies Readonly<Record<string, LeadKey>>

// tax.extra (tax_plan_extra): {year, changes[{op, id, …}]}.
export function ExtraLead({ decision: d }: Props) {
  const t = useT(leadMessages)
  const items = counted(
    t,
    paramList(d.params?.changes),
    (x) => paramStr(x.op),
    Object.keys(EXTRA_OPS) as (keyof typeof EXTRA_OPS)[],
    (k) => EXTRA_OPS[k],
  )
  return <Lead items={items} note={yearNote(t, d.params)} testId="tax-extra-lead" />
}
