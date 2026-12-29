import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useEffect, useState } from 'react'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { question, useConfirm } from '../../ui/kit/Dialog.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordDrawer, type RecordNav, type RecordTab } from '../../ui/kit/RecordDrawer.tsx'
import { Switch } from '../../ui/kit/Toggle.tsx'
import { messages } from './i18n.ts'
import { eventLabel } from './labels.ts'
import {
  DryRunSummary,
  pluralForm,
  RunStatusChip,
  RunSteps,
  runTime,
  StepLine,
  type T,
  WhoChip,
} from './parts.tsx'
import s from './pipelines.module.css'
import {
  DRY_RUN_EVENTS,
  isEditable,
  Origin,
  PipelineService,
  type Rule,
  useInvalidatePipelines,
} from './queries.ts'

type Tab = 'rule' | 'runs'

// One rule (?rule=<id>): Когда / Если / Тогда with a dry run over the last events, and its recent
// runs. The owner switches it, edits and deletes it (a built-in rule only switches); the partner's
// shared rule is only to look at.
export function RuleDetail({
  rule,
  nav,
  onEdit,
  onClose,
}: {
  rule: Rule | undefined
  nav: RecordNav
  onEdit: () => void
  onClose: () => void
}) {
  const t = useT(messages)
  const [tab, setTab] = useState<Tab>('rule')
  // biome-ignore lint/correctness/useExhaustiveDependencies: a fresh tab per rule.
  useEffect(() => setTab('rule'), [rule?.id])
  const common = {
    open: true,
    onClose,
    kind: t('drawer.kind'),
    icon: 'rule' as const,
    nav,
    testId: 'rule-detail',
    closeTestId: 'rule-detail-close',
  }
  if (!rule)
    return <RecordDrawer {...common} status={<p className={s.muted}>{t('drawer.gone')}</p>} />
  const tabs: RecordTab<Tab>[] = [
    { id: 'rule', label: t('drawer.tab.rule'), render: () => <RuleTab t={t} rule={rule} /> },
    {
      id: 'runs',
      label: t('drawer.tab.runs'),
      ...(rule.runCount > 0 ? { count: rule.runCount } : {}),
      render: () => <RunsTab t={t} rule={rule} />,
    },
  ]
  return (
    <RecordDrawer<Tab>
      {...common}
      title={rule.name}
      meta={<Meta t={t} rule={rule} />}
      notice={<Notice t={t} rule={rule} />}
      tabs={tabs}
      tab={tab}
      onTabChange={setTab}
      {...(rule.isMine
        ? { footer: <Foot t={t} rule={rule} onEdit={onEdit} onGone={onClose} /> }
        : {})}
    />
  )
}

function Meta({ t, rule }: { t: T; rule: Rule }) {
  return (
    <>
      <WhoChip t={t} rule={rule} />
      {rule.origin === Origin.SYSTEM && <Chip>{t('origin.system')}</Chip>}
      {rule.origin === Origin.AGENT && <Chip tone="agent">{t('origin.agent')}</Chip>}
      {rule.trial ? (
        <Chip tone="warn">{t('chip.trial')}</Chip>
      ) : !rule.enabled ? (
        <Chip tone="outline">{t('chip.off')}</Chip>
      ) : null}
    </>
  )
}

function Notice({ t, rule }: { t: T; rule: Rule }) {
  let text = ''
  if (!rule.isMine) text = t('detail.partner')
  else if (rule.origin === Origin.SYSTEM) text = t('detail.system')
  else if (rule.trial) text = t('detail.trial')
  return text ? <p className={s.muted}>{text}</p> : null
}

function RuleTab({ t, rule }: { t: T; rule: Rule }) {
  const { locale } = useLocale()
  const errorText = useDescribeError(messages)
  const catalog = useQuery(PipelineService.method.getCatalog, {}, { staleTime: 5 * 60_000 })
  const dryRun = useMutation(PipelineService.method.dryRunRule)
  const actionInfo = (kind: string) => catalog.data?.actions.find((a) => a.kind === kind)
  const result = dryRun.data?.dryRunResult
  return (
    <div className={s.tab}>
      <h3 className={s.label}>{t('detail.when')}</h3>
      <div className={s.trigger}>
        <Chip tone="info">{t('detail.event')}</Chip>
        <span>{eventLabel(locale, rule.triggerKind)}</span>
        <span className={s.mono}>{rule.triggerKind}</span>
      </div>
      <h3 className={s.label}>{t('detail.if')}</h3>
      <pre className={s.code} data-testid="rule-condition">
        {rule.condition.trim() || t('detail.always')}
      </pre>
      <h3 className={s.label}>{t('detail.then')}</h3>
      {rule.steps.map((st, i) => (
        <StepLine
          // biome-ignore lint/suspicious/noArrayIndexKey: steps are ordered and have no id
          key={i}
          t={t}
          index={i}
          step={st}
          action={actionInfo(st.action)}
        />
      ))}
      <h3 className={s.label}>{t('dry.title', { n: DRY_RUN_EVENTS })}</h3>
      {result ? (
        <DryRunSummary t={t} result={result} />
      ) : dryRun.isError ? (
        <p className={s.error} role="alert">
          {errorText(dryRun.error)}
        </p>
      ) : null}
      <span>
        <Button
          isDisabled={dryRun.isPending}
          onPress={() => dryRun.mutate({ id: rule.id, limit: DRY_RUN_EVENTS })}
          data-testid="rule-dry-run"
        >
          {dryRun.isPending ? t('dry.running') : t('dry.run')}
        </Button>
      </span>
    </div>
  )
}

function RunsTab({ t, rule }: { t: T; rule: Rule }) {
  const { fmt, locale } = useLocale()
  const runs = useQuery(PipelineService.method.listRuns, { ruleId: rule.id, limit: 10 })
  const last = rule.lastRunAt ? timestampDate(rule.lastRunAt) : undefined
  if (runs.isPending) return <Skeleton rows={3} label={t('state.loading')} />
  if (runs.isError) return <ErrorState error={runs.error} onRetry={() => void runs.refetch()} />
  const items = runs.data.items
  return (
    <div className={s.tab} data-testid="rule-runs">
      {rule.runCount > 0 && (
        <p className={s.muted}>
          {t(`chip.runs.${pluralForm(locale, rule.runCount)}`, { n: rule.runCount })}
          {last ? ` · ${t('detail.lastRun', { when: fmt.dateTime(last) })}` : ''}
        </p>
      )}
      {items.length === 0 ? (
        <p className={s.muted}>{t('runs.empty')}</p>
      ) : (
        <ul className={s.runs}>
          {items.map((r) => {
            const at = runTime(r)
            return (
              <li key={r.id} className={s.run} data-testid="run-row">
                <RunStatusChip t={t} run={r} />
                <span className={s.runWhat}>
                  <span title={r.eventKind}>{eventLabel(locale, r.eventKind)}</span>
                  {r.error ? <span className={s.error}> · {r.error}</span> : null}
                </span>
                <RunSteps t={t} run={r} />
                {at && <span className={`${s.muted} ${s.num}`}>{fmt.dateTime(at)}</span>}
              </li>
            )
          })}
        </ul>
      )}
    </div>
  )
}

// The owner's actions: the switch, Изменить and Удалить (not for a built-in rule).
function Foot({
  t,
  rule,
  onEdit,
  onGone,
}: {
  t: T
  rule: Rule
  onEdit: () => void
  onGone: () => void
}) {
  const errorText = useDescribeError(messages)
  const invalidate = useInvalidatePipelines()
  const { confirm, dialog } = useConfirm()
  const toggle = useMutation(PipelineService.method.updateRule, { onSettled: invalidate })
  const remove = useMutation(PipelineService.method.deleteRule, {
    onSuccess: onGone,
    onSettled: invalidate,
  })
  const failure = toggle.error ?? remove.error
  return (
    <div className={s.foot}>
      <Switch
        isSelected={rule.enabled}
        isDisabled={toggle.isPending}
        onChange={(on) => toggle.mutate({ id: rule.id, enabled: on })}
        description={t('switch.labelHint')}
        data-testid="rule-toggle"
      >
        {t('switch.label')}
      </Switch>
      {isEditable(rule) && (
        <span className={s.footEnd}>
          <Button onPress={onEdit} data-testid="rule-edit">
            {t('action.edit')}
          </Button>
          <Button
            variant="danger-soft"
            isDisabled={remove.isPending}
            onPress={() =>
              confirm({
                ...question(t('action.confirmDelete', { name: rule.name })),
                icon: <Icon name="trash" />,
                onConfirm: () => remove.mutateAsync({ id: rule.id }),
              })
            }
            data-testid="rule-delete"
          >
            {t('action.delete')}
          </Button>
        </span>
      )}
      {failure && (
        <p className={s.error} role="alert">
          {errorText(failure)}
        </p>
      )}
      {dialog}
    </div>
  )
}
