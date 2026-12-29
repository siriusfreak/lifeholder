import { useCallback, useMemo } from 'react'
import { memberName, useMe } from '../../app/me.ts'
import type { DecisionKindDef, ModuleManifest } from '../../app/module.ts'
import { useNav } from '../../app/nav.tsx'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { translate } from '../../i18n/messages.ts'
import type { IconName } from '../../ui/icons.tsx'
import { type DecisionKey, decisionMessages } from './i18n.ts'
import { Consent, type Decision, DecisionStatus, Origin, Surface } from './queries.ts'

// The registry of decision kinds: every module manifest names the kinds its actions make
// (decisionKinds); the first manifest that names a kind renders it.
export interface KindRenderer {
  module: ModuleManifest
  def: DecisionKindDef
}

export function kindRegistry(
  modules: readonly ModuleManifest[],
): ReadonlyMap<string, KindRenderer> {
  const out = new Map<string, KindRenderer>()
  for (const m of modules) {
    for (const [kind, def] of Object.entries(m.decisionKinds ?? {})) {
      if (!out.has(kind)) out.set(kind, { module: m, def })
    }
  }
  return out
}

export interface DecisionLabels {
  // The plan's title: its kind's renderer, else the generic one.
  title(d: Pick<Decision, 'kind' | 'diffRecords' | 'diff'>): string
  icon(kind: string): IconName
  // «Помощник · чат», «MCP · Ноутбук Анны», «Расписание · Закрыть месяц», «Правило».
  author(d: Pick<Decision, 'author' | 'origin'>): string
  // The other member's name (Борис), or '' in a one-person household.
  spouse: string
  // How many other members the household has (0 for one person).
  others: number
  consent(c: Consent): string
  // A diff field's label: the kind's own, the generic one, or the field as sent.
  field(kind: string, field: string): string
  // A record kind's name for a row without a label («Событие календаря»), '' when unknown.
  entity(entity: string): string
  // The kind's value hook (see DecisionKindDef.useValue), or one that keeps every value.
  valueHook(kind: string): () => (field: string, value: string) => string | undefined
  // The kind's lead loader (DecisionKindDef.lead), if it has one.
  lead(kind: string): DecisionKindDef['lead']
}

const keepAll = (_field: string, _value: string): string | undefined => undefined
// The value hook of a kind that declares none: every value stays as the server sent it.
const useKeepValues = () => keepAll

// The platform's own kind that no module renders: a change of the household's approval policy
// (lifeholder.actions.v1.ActionsService/SetApprovalPolicy, ADR 0008 §2).
export const APPROVAL_POLICY_KIND = 'actions.approval_policy'

// The approval policy's rules in words (policy.<field>.<value>), or undefined for another field.
function useApprovalPolicyValues(): (field: string, value: string) => string | undefined {
  const t = useT(decisionMessages)
  return useCallback(
    (field: string, value: string) => {
      const key = `policy.${field}.${value}` as DecisionKey
      return key in decisionMessages.ru ? t(key) : undefined
    },
    [t],
  )
}

// The approvals chip of a plan the approval quorum governs: with one other member the words of
// the two-member household («2 утверждения: вы, затем Борис»), with more «утвердили 1 из 2».
export function approvalsChip(
  t: TFunction<DecisionKey>,
  d: Pick<Decision, 'needsSecond' | 'spouseApproved' | 'approvalsNeeded' | 'approvalsGiven'>,
  spouse: string,
  others: number,
  mine: boolean,
): { tone: 'ok' | 'info'; text: string } | undefined {
  if (d.approvalsNeeded > 0 && (d.approvalsNeeded > 1 || others > 1)) {
    return {
      tone: d.approvalsGiven >= d.approvalsNeeded ? 'ok' : 'info',
      text: t('quorum.given', { n: d.approvalsGiven, m: d.approvalsNeeded }),
    }
  }
  if (d.spouseApproved && spouse) return { tone: 'ok', text: t('spouseApproved', { name: spouse }) }
  if (d.needsSecond && spouse)
    return {
      tone: 'info',
      text: mine ? t('second', { name: spouse }) : t('secondWaiting', { name: spouse }),
    }
  return undefined
}

// The note under the author's own open plan that waits for others: who approves it after them.
export function approvalsNote(
  t: TFunction<DecisionKey>,
  d: Pick<Decision, 'needsSecond' | 'approvalsNeeded'>,
  spouse: string,
  others: number,
): string | undefined {
  if (!d.needsSecond) return undefined
  if (d.approvalsNeeded > 1 || others > 1)
    return t('note.quorumNeeded', { n: Math.max(1, d.approvalsNeeded) })
  return spouse ? t('note.secondNeeded', { name: spouse }) : undefined
}

// A record's label from its resolver's facts, in the reader's locale («REWE · 06.11.»), the year
// only when it is not this one; undefined when the resolver gave none.
export function recordLabel(
  ref: { name?: string; date?: string } | undefined,
  fmt: { date(value: string): string },
  now = new Date(),
): string | undefined {
  if (!ref?.name) return undefined
  if (!ref.date) return ref.name
  const day = fmt.date(`${ref.date}T12:00:00`)
  const short = ref.date.startsWith(String(now.getFullYear())) ? day.slice(0, 5) : day
  return `${ref.name} · ${short}`
}

export function records(d: Pick<Decision, 'diffRecords' | 'diff'>): number {
  if (d.diffRecords > 0) return d.diffRecords
  return new Set(d.diff.map((r) => `${r.entity}:${r.id || r.label}`)).size
}

export function surfaceLabel(t: TFunction<DecisionKey>, surface: Surface, client: string): string {
  switch (surface) {
    case Surface.MCP:
      return client ? t('author.mcp', { client }) : t('author.mcpBare')
    case Surface.CHAT:
      return t('author.chat')
    case Surface.SCHEDULE:
      return client ? t('author.schedule', { client }) : t('author.scheduleBare')
    case Surface.RULE:
      return t('author.rule')
  }
  return client || t('author.user')
}

export function useDecisionLabels(): DecisionLabels {
  const t = useT(decisionMessages)
  const { locale } = useLocale()
  const { modules } = useNav()
  const me = useMe()
  const registry = useMemo(() => kindRegistry(modules), [modules])
  const otherMembers = me.data?.household?.members.filter((m) => !m.isMe) ?? []
  const other = otherMembers[0]
  const spouse = other ? memberName(other) : ''
  const others = otherMembers.length
  return useMemo<DecisionLabels>(
    () => ({
      title(d) {
        const n = records(d)
        const r = registry.get(d.kind)
        if (r) return translate(r.module.messages, locale, r.def.titleKey, { n })
        if (d.kind === APPROVAL_POLICY_KIND) return t('title.approvalPolicy')
        return d.kind ? t('title.kind', { kind: d.kind, n }) : t('title.generic', { n })
      },
      icon: (kind) => registry.get(kind)?.def.icon ?? registry.get(kind)?.module.icon ?? 'spark',
      author(d) {
        const a = d.author
        if (!a) return t('author.user')
        if (!a.isMe && spouse) return t('author.spouse', { name: spouse })
        if (a.surface === Surface.UNSPECIFIED) return a.clientLabel || t('author.user')
        return surfaceLabel(t, a.surface, a.clientLabel)
      },
      spouse,
      others,
      field(kind, field) {
        const own = registry.get(kind)
        const key = own?.def.fields?.[field]
        if (own && key) return translate(own.module.messages, locale, key)
        const generic = `field.${field}` as DecisionKey
        return generic in decisionMessages.ru ? t(generic) : field
      },
      entity(entity) {
        const key = `entity.${entity}` as DecisionKey
        return key in decisionMessages.ru ? t(key) : ''
      },
      valueHook: (kind) =>
        registry.get(kind)?.def.useValue ??
        (kind === APPROVAL_POLICY_KIND ? useApprovalPolicyValues : useKeepValues),
      lead: (kind) => registry.get(kind)?.def.lead,
      consent(c) {
        switch (c) {
          case Consent.APP:
            return t('consent.app')
          case Consent.CONVERSATION:
            return t('consent.conversation')
          case Consent.POLICY:
            return t('consent.policy')
        }
        return ''
      },
    }),
    [registry, locale, t, spouse, others],
  )
}

// Why a run failed, in words: the stored class starts with a reason the module named
// (calendar_needs_reauth …) or is only an error type, which is never shown as it is.
const FAIL_KEY: Readonly<Record<string, DecisionKey>> = {
  calendar_not_connected: 'fail.calendar_not_connected',
  calendar_needs_reauth: 'fail.calendar_needs_reauth',
  calendar_not_configured: 'fail.calendar_not_configured',
  timeout: 'fail.timeout',
}

export function failedText(t: TFunction<DecisionKey>, error: string): string {
  const head = error.split(/[\s(]/, 1)[0] ?? ''
  const key = FAIL_KEY[head]
  return t(key ?? 'fail.other')
}

const WHY_KEY: Readonly<Record<string, DecisionKey>> = {
  expired: 'why.expired',
  stale_plan: 'why.stale_plan',
  discarded: 'why.discarded',
  superseded: 'why.superseded',
}

// Who decided a plan and how, or why nobody did: a plan that expired, was replaced or withdrawn
// has no decider (decided_by NULL), and is never put on the other member.
export function decidedText(
  t: TFunction<DecisionKey>,
  d: Decision,
  spouse: string,
  consent: string,
): string {
  const rejected = d.status === DecisionStatus.REJECTED || d.status === DecisionStatus.SUPERSEDED
  if (d.decidedByMe) return rejected ? t('rejected.byMe') : t('decided.byMe', { consent })
  if (d.decidedByOther)
    return rejected
      ? t('rejected.byOther', { name: spouse })
      : t('decided.byOther', { name: spouse, consent })
  const why = WHY_KEY[d.error]
  if (rejected) return why ? t(why) : ''
  if (d.origin === Origin.RULE && (d.decidedAt || d.executedAt)) return t('decided.auto')
  return ''
}
