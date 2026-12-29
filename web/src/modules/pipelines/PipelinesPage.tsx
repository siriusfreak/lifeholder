import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useMemo } from 'react'
import { Outlet, useNavigate } from 'react-router'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { DecisionCard } from '../../components/decisions/DecisionCard.tsx'
import { ActionsService } from '../../components/decisions/queries.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { Locale } from '../../i18n/messages.ts'
import { Icon } from '../../ui/icons.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { householdDay } from '../../ui/kit/dates.ts'
import { EmptyState, ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { type RecordGroup, RecordList } from '../../ui/kit/RecordTracker.tsx'
import { SectionTabs } from '../../ui/kit/SectionTabs.tsx'
import { Switch } from '../../ui/kit/Toggle.tsx'
import { PageHeader } from '../../ui/PageHeader.tsx'
import { messages } from './i18n.ts'
import { eventLabel } from './labels.ts'
import { pluralForm, RunStatusChip, RunSteps, runTime, type T, WhoChip } from './parts.tsx'
import s from './pipelines.module.css'
import { Origin, PipelineService, type Rule, type Run, useInvalidatePipelines } from './queries.ts'
import { RuleDetail } from './RuleDetail.tsx'
import { RuleEditor } from './RuleEditor.tsx'

const BASE = '/system/automation'
// ?rule=new opens the form of a new rule; ?rule=<id> the rule's drawer, &edit=1 its form.
export const NEW_RULE = 'new'
const schema = { rule: param.string({ max: 64 }), edit: param.flag() }

// «Система → Автоматизация» (PLAN §2.2): rules that turn events into proposed or applied actions,
// the actions they and the agents proposed, and the run journal, each its own sub-page. Rules are
// not scope-filtered: the page shows my rules and the household's, each marked.
export function PipelinesLayout() {
  const t = useT(messages)
  const navigate = useNavigate()
  // What waits for the caller: their own open plans and the partner's waiting for a second «да».
  const count = useQuery(ActionsService.method.countDecisions, {})
  const waiting = count.data?.total ?? 0
  return (
    <div className={s.page}>
      <PageHeader title={t('nav.title')}>
        <span className={s.head}>
          <Button
            variant="pri"
            onPress={() => navigate({ pathname: BASE, search: `?rule=${NEW_RULE}` })}
            data-testid="rule-new"
          >
            <Icon name="plus" size={16} />
            {t('rules.new')}
          </Button>
        </span>
      </PageHeader>
      <div className={s.tabs}>
        <SectionTabs
          label={t('tabs.label')}
          size="sm"
          items={[
            {
              id: 'rules',
              label: t('tab.rules'),
              to: BASE,
              end: true,
              testId: 'pipelines-tab-rules',
            },
            {
              id: 'proposals',
              label: t('tab.proposals'),
              to: `${BASE}/proposals`,
              ...(waiting > 0 ? { count: waiting, attn: true } : {}),
              testId: 'pipelines-tab-proposals',
            },
            { id: 'runs', label: t('tab.runs'), to: `${BASE}/runs`, testId: 'pipelines-tab-runs' },
          ]}
        />
      </div>
      <Outlet />
    </div>
  )
}

type Group = 'trial' | 'rules' | 'system'

function groupOf(r: Rule): Group {
  if (r.trial) return 'trial'
  return r.origin === Origin.SYSTEM ? 'system' : 'rules'
}

export function RulesTab() {
  const t = useT(messages)
  const { locale } = useLocale()
  const [p, set] = useUrlState(schema)
  const q = useQuery(PipelineService.method.listRules, {})

  const groups = useMemo(() => {
    const items = q.data?.items ?? []
    const by: Record<Group, Rule[]> = { trial: [], rules: [], system: [] }
    for (const r of items) by[groupOf(r)].push(r)
    const present = (['trial', 'rules', 'system'] as const).filter((g) => by[g].length > 0)
    return present.map(
      (g): RecordGroup<Rule> => ({
        id: g,
        ...(present.length > 1 ? { label: t(`group.${g}`) } : {}),
        rows: by[g],
      }),
    )
  }, [q.data, t])
  const rows = groups.flatMap((g) => g.rows)
  const ids = rows.map((r) => r.id)
  const opened = p.rule && p.rule !== NEW_RULE ? rows.find((r) => r.id === p.rule) : undefined
  const at = opened ? ids.indexOf(opened.id) : -1
  const nav = {
    onPrev: at > 0 ? () => set({ rule: ids[at - 1] ?? '', edit: false }) : undefined,
    onNext:
      at >= 0 && at < ids.length - 1
        ? () => set({ rule: ids[at + 1] ?? '', edit: false })
        : undefined,
    ...(at >= 0 ? { index: at, total: ids.length } : {}),
  }
  const on = rows.filter((r) => r.enabled).length

  const status = q.isPending ? (
    <Skeleton rows={4} label={t('state.loading')} />
  ) : q.isError ? (
    <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  ) : rows.length === 0 ? (
    <p className={s.empty} data-testid="empty">
      {t('rules.empty')}
    </p>
  ) : undefined

  return (
    <>
      <RecordList<Rule>
        label={t('rules.label')}
        testId="rules-list"
        rowTestId="rule-row"
        rows={rows}
        groups={groups}
        rowKey={(r) => r.id}
        rowName={(r) => r.name}
        titleLabel={t('col.rule')}
        title={(r) => r.name}
        sub={(r) => ruleSub(t, locale, r)}
        lead={() => <Icon name="rule" size={16} />}
        columns={[
          {
            id: 'who',
            label: t('col.who'),
            width: 'md',
            priority: 'low',
            render: (r) => <WhoChip t={t} rule={r} />,
          },
          {
            id: 'runs',
            label: t('col.runs'),
            width: 'md',
            render: (r) => <RunsCell t={t} rule={r} />,
          },
        ]}
        menu={(r) => <RuleSwitch t={t} rule={r} />}
        tone={(r) => (r.trial ? 'agent' : !r.enabled ? 'dim' : undefined)}
        openId={opened?.id ?? null}
        onOpen={(id) => set({ rule: id, edit: false })}
        {...(status ? { status } : {})}
        foot={t('rules.foot', { n: rows.length, on })}
      />
      {p.rule !== '' && p.rule !== NEW_RULE && q.isSuccess && (
        <RuleDetail
          rule={opened}
          nav={nav}
          onEdit={() => set({ edit: true })}
          onClose={() => set({ rule: '', edit: false })}
        />
      )}
      <RuleEditor
        open={p.rule === NEW_RULE || (p.edit && opened !== undefined)}
        rule={p.rule === NEW_RULE ? undefined : opened}
        onDone={(id) => set({ rule: id, edit: false })}
        onClose={() => set(p.rule === NEW_RULE ? { rule: '' } : { edit: false })}
      />
    </>
  )
}

// The line under a rule's name: its event and who made it when not the person.
function ruleSub(t: T, locale: Locale, r: Rule): string {
  const parts = [eventLabel(locale, r.triggerKind)]
  if (r.origin === Origin.SYSTEM) parts.push(t('origin.system'))
  if (r.origin === Origin.AGENT) parts.push(t('origin.agent'))
  return parts.join(' · ')
}

function RunsCell({ t, rule }: { t: T; rule: Rule }) {
  const { locale } = useLocale()
  if (rule.trial) return <Chip tone="warn">{t('chip.trial')}</Chip>
  if (!rule.enabled) return <Chip tone="outline">{t('chip.off')}</Chip>
  if (rule.runCount === 0) return null
  return (
    <span className={`${s.muted} ${s.num}`}>
      {t(`chip.runs.${pluralForm(locale, rule.runCount)}`, { n: rule.runCount })}
    </span>
  )
}

// The rule's switch in its row; the partner's rule cannot be switched by me. Enabling a trial
// rule accepts it.
function RuleSwitch({ t, rule }: { t: T; rule: Rule }) {
  const invalidate = useInvalidatePipelines()
  const toggle = useMutation(PipelineService.method.updateRule, { onSettled: invalidate })
  return (
    <span className={s.switchCell}>
      <Switch
        isSelected={rule.enabled}
        isDisabled={!rule.isMine || toggle.isPending}
        onChange={(on) => toggle.mutate({ id: rule.id, enabled: on })}
        data-testid="rule-switch"
      >
        <span className="visually-hidden">{t('switch.rule', { name: rule.name })}</span>
      </Switch>
    </span>
  )
}

// The actions waiting for approval — of the rules, the agents and the MCP clients — as the
// decision cards of Home's queue: the server's diff, who proposed it, its class, and what the
// caller may do (approve, reject with a reason, object to the partner's).
export function ProposalsTab() {
  const t = useT(messages)
  const q = useQuery(ActionsService.method.listDecisions, { pageSize: 100 })
  if (q.isPending) return <Skeleton rows={3} label={t('state.loading')} />
  if (q.isError) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  const items = q.data.items
  return (
    <section className={s.cards} aria-label={t('proposals.label')} data-testid="proposals">
      {items.length === 0 ? (
        <div data-testid="empty">
          <EmptyState title={t('proposals.empty')} />
        </div>
      ) : (
        items.map((d) => <DecisionCard key={d.id} decision={d} />)
      )}
    </section>
  )
}

// The run journal, newest first by day: outcome, rule and event, what became of each proposal.
// A run opens its rule.
export function RunsTab() {
  const t = useT(messages)
  const { fmt, locale } = useLocale()
  const navigate = useNavigate()
  const q = useQuery(PipelineService.method.listRuns, { limit: 100 })
  const rows = q.data?.items ?? []
  const status = q.isPending ? (
    <Skeleton rows={4} label={t('state.loading')} />
  ) : q.isError ? (
    <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  ) : rows.length === 0 ? (
    <p className={s.empty} data-testid="empty">
      {t('runs.empty')}
    </p>
  ) : undefined
  const byId = new Map(rows.map((r) => [r.id, r]))
  return (
    <RecordList<Run>
      label={t('tab.runs')}
      testId="runs"
      rowTestId="run-row"
      rows={rows}
      groupBy={{
        date: (r) => {
          const at = runTime(r)
          return at ? householdDay(at) : undefined
        },
        unit: 'day',
      }}
      rowKey={(r) => r.id}
      rowName={(r) => r.ruleName}
      titleLabel={t('col.rule')}
      title={(r) => r.ruleName}
      sub={(r) => (
        <>
          <span title={r.eventKind}>{eventLabel(locale, r.eventKind)}</span>
          {r.error ? <span className={s.error}> · {r.error}</span> : null}
        </>
      )}
      columns={[
        {
          id: 'status',
          label: t('col.status'),
          width: 'sm',
          render: (r) => <RunStatusChip t={t} run={r} />,
        },
        {
          id: 'steps',
          label: t('col.steps'),
          width: 'lg',
          priority: 'low',
          render: (r) => <RunSteps t={t} run={r} />,
        },
        {
          id: 'time',
          label: t('col.time'),
          width: 'xs',
          render: (r) => {
            const at = runTime(r)
            return at ? <span className={`${s.muted} ${s.num}`}>{fmt.time(at)}</span> : null
          },
        },
      ]}
      onOpen={(id) => {
        const run = byId.get(id)
        if (run) navigate({ pathname: BASE, search: `?rule=${encodeURIComponent(run.ruleId)}` })
      }}
      {...(status ? { status } : {})}
      foot={t('runs.foot', { n: rows.length })}
    />
  )
}
