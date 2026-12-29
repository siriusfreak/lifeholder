import type { JsonObject, JsonValue } from '@bufbuild/protobuf'
import type { Decision } from '../../../components/decisions/queries.ts'
import { useT } from '../../../i18n/I18nProvider.tsx'
import { useMoneyDecisionValue } from '../decisionValues.ts'
import { messages } from '../i18n.ts'
import s from './Leads.module.css'

// The leads of the money plans on a decision card (kinds.ts): what the plan decides, in the
// module's words, read from its params. Params are the author's only; the spouse's card shows the
// server's diff alone. Whatever the agent wrote (a rule's text) is plain text in full.

type Key = keyof (typeof messages)['ru']
type T = ReturnType<typeof useT<Key>>

function obj(v: JsonValue | undefined): JsonObject | undefined {
  return v !== null && typeof v === 'object' && !Array.isArray(v) ? v : undefined
}

function list(v: JsonValue | undefined): JsonObject[] {
  if (!Array.isArray(v)) return []
  const out: JsonObject[] = []
  for (const x of v) {
    const o = obj(x)
    if (o) out.push(o)
  }
  return out
}

function str(v: JsonValue | undefined): string {
  return typeof v === 'string' ? v : ''
}

// A key the dictionary lacks is shown as sent (a kind newer than this page).
function has(key: string): key is Key {
  return key in messages.ru
}

// The counts of a plan's decisions («Подтвердить перевод между счетами · 2»), in a stable order.
function Counts({ t, counts }: { t: T; counts: ReadonlyMap<string, number> }) {
  if (counts.size === 0) return null
  return (
    <section className={s.lead} aria-label={t('decision.lead.label')}>
      <ul className={s.list}>
        {[...counts].map(([key, n]) => (
          <li key={key}>{t('decision.lead.count', { what: has(key) ? t(key) : key, n })}</li>
        ))}
      </ul>
    </section>
  )
}

function bump(m: Map<string, number>, key: string) {
  m.set(key, (m.get(key) ?? 0) + 1)
}

export function LinksLead({ decision: d }: { decision: Decision }) {
  const t = useT(messages)
  const counts = new Map<string, number>()
  for (const l of list(d.params?.links)) {
    bump(counts, `decision.lead.${l.confirm === true ? 'confirm' : 'reject'}.${str(l.kind)}`)
  }
  for (const r of list(d.params?.receipts)) bump(counts, `decision.lead.receipt.${str(r.action)}`)
  return <Counts t={t} counts={counts} />
}

export function ReceiptResolveLead({ decision: d }: { decision: Decision }) {
  const t = useT(messages)
  const counts = new Map<string, number>()
  for (const r of list(d.params?.items)) bump(counts, `decision.lead.receipt.${str(r.action)}`)
  return <Counts t={t} counts={counts} />
}

export function BulkEditLead({ decision: d }: { decision: Decision }) {
  const t = useT(messages)
  const value = useMoneyDecisionValue()
  const op = obj(d.params?.op)
  const ids = d.params?.ids
  if (!op) return null
  const kind = str(op.kind)
  const opKey = `decision.op.${kind}`
  const target =
    kind === 'set_category'
      ? (value('category', str(op.category)) ?? str(op.category))
      : kind === 'set_tax_tag'
        ? (value('tax_tag', str(op.tax_tag)) ?? str(op.tax_tag))
        : ''
  const what = has(opKey) ? t(opKey) : kind
  return (
    <section className={s.lead} aria-label={t('decision.lead.label')}>
      <p className={s.note}>
        {target ? t('decision.lead.op', { op: what, value: target }) : what}
        {Array.isArray(ids) && ` · ${t('decision.lead.records', { n: ids.length })}`}
      </p>
    </section>
  )
}

const FIELDS = ['merchant', 'counterparty', 'purpose', 'iban', 'creditor_id'] as const
const OPS = ['equals', 'contains'] as const

export function MerchantRuleLead({ decision: d }: { decision: Decision }) {
  const t = useT(messages)
  const nameOf = useMoneyDecisionValue()
  const p = d.params
  if (!p) return null
  const field = str(p.field)
  const fieldText = (FIELDS as readonly string[]).includes(field)
    ? t(`decision.lead.field.${field as (typeof FIELDS)[number]}`)
    : field
  const value = str(p.value)
  if (str(p.kind) === 'no_auto') {
    return (
      <section className={s.lead} aria-label={t('decision.lead.label')}>
        <p className={s.text}>{t('decision.lead.noAuto', { field: fieldText, value })}</p>
        <p className={s.note}>{t('decision.lead.noAutoNote')}</p>
      </section>
    )
  }
  const op = str(p.op) || 'equals'
  const opText = (OPS as readonly string[]).includes(op)
    ? t(`decision.lead.op.${op as (typeof OPS)[number]}`)
    : op
  const category = str(p.category)
  const tag = str(p.tax_tag)
  const shared = p.shared === true
  const result =
    t('decision.lead.ruleThen', { category: nameOf('category', category) ?? category }) +
    (tag ? t('decision.lead.ruleTag', { tag: nameOf('tax_tag', tag) ?? tag }) : '') +
    `, ${t('decision.lead.ruleWhose', {
      whose: t(shared ? 'decision.lead.whose.shared' : 'decision.lead.whose.private'),
    })}`
  return (
    <section className={s.lead} aria-label={t('decision.lead.ruleText')}>
      <span className={s.label}>{t('decision.lead.ruleText')}</span>
      <p className={s.text}>
        {t('decision.lead.ruleIf', { field: fieldText, op: opText, value })}
        {'\n'}
        {result}
      </p>
      <p className={s.note}>
        {t(
          p.apply_to_existing === true ? 'decision.lead.ruleExisting' : 'decision.lead.ruleFuture',
        )}
        {shared && ` ${t('decision.lead.ruleShared')}`}
      </p>
    </section>
  )
}
