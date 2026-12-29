import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useState } from 'react'
import { Link } from 'react-router'
import { param, useUrlState } from '../../app/useUrlState.ts'
import {
  type AgentSchedule,
  type ScheduleRun,
  ScheduleRunStatus,
} from '../../gen/lifeholder/agent/v1/schedules_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Button, ButtonLink } from '../../ui/kit/Button.tsx'
import { Card } from '../../ui/kit/Card.tsx'
import { Chip, StatusChip, type StatusTone } from '../../ui/kit/Chip.tsx'
import { question, useConfirm } from '../../ui/kit/Dialog.tsx'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import { NumberField } from '../../ui/kit/NumberField.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordList } from '../../ui/kit/RecordTracker.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import { TextField } from '../../ui/kit/TextField.tsx'
import { TimeField } from '../../ui/kit/TimeField.tsx'
import { Checkbox, Switch } from '../../ui/kit/Toggle.tsx'
import { DAYS, type Day, DEFAULT_WHEN, type Freq, parseRRule, toRRule, type When } from './rrule.ts'
import s from './SystemAgentsPage.module.css'
import { AgentScheduleService, type ST, useInvalidateAgents } from './systemApi.ts'
import { codeText, systemMessages } from './systemI18n.ts'

const schema = { schedule: param.string({ max: 36 }) }

const RUN_TONE: Readonly<Record<number, StatusTone>> = {
  [ScheduleRunStatus.RUNNING]: 'info',
  [ScheduleRunStatus.DONE]: 'ok',
  [ScheduleRunStatus.WAITING]: 'agent',
  [ScheduleRunStatus.BUDGET]: 'warn',
  [ScheduleRunStatus.FAILED]: 'danger',
  [ScheduleRunStatus.SUPERSEDED]: 'neutral',
}
const RUN_KEY = {
  [ScheduleRunStatus.UNSPECIFIED]: 'run.status.running',
  [ScheduleRunStatus.RUNNING]: 'run.status.running',
  [ScheduleRunStatus.DONE]: 'run.status.done',
  [ScheduleRunStatus.WAITING]: 'run.status.waiting',
  [ScheduleRunStatus.BUDGET]: 'run.status.budget',
  [ScheduleRunStatus.FAILED]: 'run.status.failed',
  [ScheduleRunStatus.SUPERSEDED]: 'run.status.superseded',
} as const

// «Расписания» (agents/system-agents.html, AGENT-FIRST §4): the caller's scenarios the assistant runs
// without them: when, the next run, what it may read, its budget and how the last run ended; a row
// shows its history (each run's plans open in /decide, its transcript in the assistant). A run
// only plans: its plans wait in «Нужно решить», the next run replaces the ones still open.
export function SchedulesTab() {
  const t = useT(systemMessages)
  const { fmt } = useLocale()
  const [url, setUrl] = useUrlState(schema)
  const q = useQuery(AgentScheduleService.method.listSchedules, {})
  const [editing, setEditing] = useState<AgentSchedule | 'new' | null>(null)
  const rows = q.data?.items ?? []
  const opened = rows.find((x) => x.id === url.schedule)
  const paused = rows.filter((x) => x.paused).length
  const status = q.isPending ? (
    <Skeleton rows={3} />
  ) : q.isError ? (
    <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  ) : rows.length === 0 ? (
    <p className={s.text} data-testid="agents-schedules-empty">
      {t('sched.empty')}
    </p>
  ) : undefined
  return (
    <div className={s.tab} data-testid="agents-schedules">
      <p className={s.info}>
        <Icon name="info" size={16} />
        {t('sched.banner')}
      </p>
      <RecordList<AgentSchedule>
        label={t('sched.label')}
        testId="agents-schedules-list"
        rowTestId="agents-schedule"
        rows={rows}
        rowKey={(x) => x.id}
        rowName={(x) => x.name}
        titleLabel={t('sched.col.name')}
        title={(x) => x.name}
        sub={(x) => describeWhen(t, x)}
        lead={() => <Icon name="clock" size={16} />}
        columns={[
          {
            id: 'next',
            label: t('sched.col.next'),
            width: 'md',
            render: (x) =>
              x.paused ? (
                <Chip tone="neutral">{t('sched.paused')}</Chip>
              ) : (
                <span className={s.muted}>
                  {x.nextRunAt ? fmt.dateTime(timestampDate(x.nextRunAt)) : '—'}
                </span>
              ),
          },
          {
            id: 'reads',
            label: t('sched.col.reads'),
            width: 'md',
            priority: 'low',
            render: (x) =>
              x.allowMail ? (
                <Chip tone="private" icon={<Icon name="lock" size={12} />}>
                  {t('sched.mail')}
                </Chip>
              ) : (
                <span className={s.muted}>{t('sched.noMail')}</span>
              ),
          },
          {
            id: 'budget',
            label: t('sched.col.budget'),
            width: 'md',
            priority: 'low',
            render: (x) => (
              <span className={s.muted}>
                {t('sched.budget', {
                  tokens: fmt.number(x.tokenBudget),
                  steps: x.maxSteps,
                  plans: x.maxPlans,
                })}
              </span>
            ),
          },
          {
            id: 'last',
            label: t('sched.col.last'),
            width: 'md',
            render: (x) => (x.lastRun ? <RunChip t={t} run={x.lastRun} /> : '—'),
          },
        ]}
        rowData={(x) => ({ paused: x.paused ? 'yes' : 'no' })}
        openId={opened?.id ?? null}
        onOpen={(id) => setUrl({ schedule: id })}
        toolbar={
          <div className={s.toolbar}>
            <span className={s.muted}>{t('sched.count', { n: rows.length, paused })}</span>
            <Button
              size="sm"
              variant="pri"
              icon={<Icon name="plus" size={16} />}
              onPress={() => setEditing('new')}
              data-testid="agents-schedule-new"
            >
              {t('sched.new')}
            </Button>
          </div>
        }
        {...(status ? { status } : {})}
      />
      {opened && <History t={t} sched={opened} onEdit={() => setEditing(opened)} />}
      <ScheduleDrawer t={t} editing={editing} onClose={() => setEditing(null)} />
    </div>
  )
}

const DAY_KEY = {
  MO: 'day.MO',
  TU: 'day.TU',
  WE: 'day.WE',
  TH: 'day.TH',
  FR: 'day.FR',
  SA: 'day.SA',
  SU: 'day.SU',
} as const

function hhmm(minutes: number): string {
  return `${String(Math.floor(minutes / 60)).padStart(2, '0')}:${String(minutes % 60).padStart(2, '0')}`
}

// «каждый день 07:00», «по пн, ср 08:00», «1-го числа 06:00».
function describeWhen(t: ST, x: AgentSchedule): string {
  const w = parseRRule(x.rrule)
  const at = hhmm(w.time)
  switch (w.freq) {
    case 'WEEKLY':
      return t('when.weekly', { days: w.days.map((d) => t(DAY_KEY[d])).join(', '), at })
    case 'MONTHLY':
      return w.monthDay === -1
        ? t('when.lastDay', { at })
        : t('when.monthly', { day: w.monthDay, at })
  }
  return t('when.daily', { at })
}

function RunChip({ t, run }: { t: ST; run: ScheduleRun }) {
  const { fmt } = useLocale()
  const when = run.startedAt ? fmt.dateTime(timestampDate(run.startedAt)) : ''
  return (
    <span className={s.cluster}>
      <StatusChip tone={RUN_TONE[run.status] ?? 'neutral'}>{t(RUN_KEY[run.status])}</StatusChip>
      <span className={s.muted}>
        {when}
        {run.plans > 0 && ` · ${t('run.plans', { n: run.plans })}`}
      </span>
    </span>
  )
}

// The chosen schedule: its prompt, actions (run now, pause, edit, delete) and the history of runs.
function History({ t, sched, onEdit }: { t: ST; sched: AgentSchedule; onEdit: () => void }) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateAgents()
  const { confirm, dialog } = useConfirm()
  const runs = useQuery(AgentScheduleService.method.listScheduleRuns, {
    scheduleId: sched.id,
    pageSize: 20,
  })
  const runNow = useMutation(AgentScheduleService.method.runScheduleNow, { onSettled: invalidate })
  const update = useMutation(AgentScheduleService.method.updateSchedule, { onSettled: invalidate })
  const remove = useMutation(AgentScheduleService.method.deleteSchedule, { onSettled: invalidate })
  const failed = runNow.error ?? update.error ?? remove.error
  const items = runs.data?.items ?? []
  return (
    <Card
      title={t('sched.history', { name: sched.name })}
      actions={
        <span className={s.cluster}>
          <Button
            size="sm"
            onPress={() => runNow.mutate({ id: sched.id })}
            isDisabled={runNow.isPending}
            data-testid="agents-schedule-run-now"
          >
            {t('sched.runNow')}
          </Button>
          <Button
            size="sm"
            onPress={() =>
              update.mutate({
                id: sched.id,
                schedule: { ...inputOf(sched), paused: !sched.paused },
              })
            }
            isDisabled={update.isPending}
            data-testid="agents-schedule-pause"
          >
            {sched.paused ? t('sched.resume') : t('sched.pause')}
          </Button>
          <Button size="sm" onPress={onEdit} data-testid="agents-schedule-edit">
            {t('sched.edit')}
          </Button>
          <Button
            size="sm"
            variant="danger-soft"
            data-testid="agents-schedule-delete"
            onPress={() =>
              confirm({
                ...question(t('sched.deleteConfirm', { name: sched.name })),
                confirmLabel: t('sched.deleteYes'),
                onConfirm: () => remove.mutateAsync({ id: sched.id }),
              })
            }
          >
            {t('sched.delete')}
          </Button>
        </span>
      }
    >
      <div className={s.stack} data-testid="agents-schedule-history">
        <p className={s.prompt}>{sched.prompt}</p>
        {failed && (
          <p className={s.error} role="alert">
            {errorText(failed)}
          </p>
        )}
        {runs.isPending ? (
          <Skeleton rows={2} />
        ) : items.length === 0 ? (
          <p className={s.text}>{t('run.none')}</p>
        ) : (
          <ul className={s.runs}>
            {items.map((r) => (
              <li
                key={r.id}
                className={s.run}
                data-testid="agents-schedule-run"
                data-status={ScheduleRunStatus[r.status]}
              >
                <span className={s.runWhen}>
                  {r.startedAt ? fmt.dateTime(timestampDate(r.startedAt)) : ''}
                </span>
                <StatusChip tone={RUN_TONE[r.status] ?? 'neutral'}>
                  {t(RUN_KEY[r.status])}
                </StatusChip>
                <span className={s.muted}>
                  {t('run.counts', {
                    plans: r.plans,
                    steps: r.steps,
                    tokens: fmt.number(r.tokens),
                  })}
                  {r.errorCode && ` · ${codeText(t, r.errorCode)}`}
                </span>
                <span className={s.cluster}>
                  {r.planIds.slice(0, 3).map((id, i) => (
                    <Link key={id} to={`/decide/${id}`} data-testid="agents-run-plan">
                      {t('run.plan', { n: i + 1 })}
                    </Link>
                  ))}
                  {r.conversationId && (
                    <ButtonLink
                      size="sm"
                      variant="ghost"
                      href={`/assistant?session=${r.conversationId}`}
                    >
                      {t('run.open')}
                    </ButtonLink>
                  )}
                </span>
              </li>
            ))}
          </ul>
        )}
      </div>
      {dialog}
    </Card>
  )
}

function inputOf(x: AgentSchedule) {
  return {
    name: x.name,
    prompt: x.prompt,
    rrule: x.rrule,
    tz: x.tz,
    paused: x.paused,
    allowMail: x.allowMail,
    tokenBudget: x.tokenBudget,
    maxSteps: x.maxSteps,
    maxPlans: x.maxPlans,
  }
}

interface Draft {
  name: string
  prompt: string
  when: When
  allowMail: boolean
  paused: boolean
  tokenBudget: number
  maxSteps: number
  maxPlans: number
}

const NEW_DRAFT: Draft = {
  name: '',
  prompt: '',
  when: DEFAULT_WHEN,
  allowMail: false,
  paused: false,
  tokenBudget: 40000,
  maxSteps: 25,
  maxPlans: 20,
}

function ScheduleDrawer({
  t,
  editing,
  onClose,
}: {
  t: ST
  editing: AgentSchedule | 'new' | null
  onClose: () => void
}) {
  const errorText = useDescribeError()
  const invalidate = useInvalidateAgents()
  const create = useMutation(AgentScheduleService.method.createSchedule, { onSettled: invalidate })
  const update = useMutation(AgentScheduleService.method.updateSchedule, { onSettled: invalidate })
  const [seed, setSeed] = useState<string | null>(null)
  const [d, setD] = useState<Draft>(NEW_DRAFT)
  const key = editing === null ? null : editing === 'new' ? 'new' : editing.id
  if (key !== seed) {
    setSeed(key)
    setD(
      editing && editing !== 'new'
        ? {
            name: editing.name,
            prompt: editing.prompt,
            when: parseRRule(editing.rrule),
            allowMail: editing.allowMail,
            paused: editing.paused,
            tokenBudget: editing.tokenBudget,
            maxSteps: editing.maxSteps,
            maxPlans: editing.maxPlans,
          }
        : NEW_DRAFT,
    )
  }
  const set = (patch: Partial<Draft>) => setD((cur) => ({ ...cur, ...patch }))
  const setWhen = (patch: Partial<When>) =>
    setD((cur) => ({ ...cur, when: { ...cur.when, ...patch } }))
  const pending = create.isPending || update.isPending
  const failed = create.error ?? update.error
  const toggleDay = (day: Day, on: boolean) =>
    setWhen({ days: on ? [...d.when.days, day] : d.when.days.filter((x) => x !== day) })
  return (
    <FormDrawer
      open={editing !== null}
      onClose={onClose}
      kind={t('sched.kind')}
      title={editing === 'new' ? t('sched.newTitle') : t('sched.editTitle')}
      submitLabel={t('sched.save')}
      submitting={pending}
      error={failed ? errorText(failed) : undefined}
      testId="agents-schedule-form"
      onSubmit={async () => {
        const schedule = {
          name: d.name.trim(),
          prompt: d.prompt.trim(),
          rrule: toRRule(d.when),
          tz: editing && editing !== 'new' ? editing.tz : 'Europe/Berlin',
          paused: d.paused,
          allowMail: d.allowMail,
          tokenBudget: Number.isFinite(d.tokenBudget) ? d.tokenBudget : 0,
          maxSteps: Number.isFinite(d.maxSteps) ? d.maxSteps : 0,
          maxPlans: Number.isFinite(d.maxPlans) ? d.maxPlans : 0,
        }
        if (editing && editing !== 'new') await update.mutateAsync({ id: editing.id, schedule })
        else await create.mutateAsync({ schedule })
        onClose()
      }}
    >
      <TextField
        label={t('sched.name')}
        value={d.name}
        onChange={(v) => set({ name: v })}
        maxLength={80}
        isRequired
        data-testid="agents-schedule-name"
      />
      <TextField
        label={t('sched.prompt')}
        description={t('sched.promptHint')}
        multiline
        rows={4}
        value={d.prompt}
        onChange={(v) => set({ prompt: v })}
        maxLength={2000}
        isRequired
        data-testid="agents-schedule-prompt"
      />
      <SegmentedControl<Freq>
        label={t('sched.freq')}
        options={[
          { value: 'DAILY', label: t('freq.daily') },
          { value: 'WEEKLY', label: t('freq.weekly') },
          { value: 'MONTHLY', label: t('freq.monthly') },
        ]}
        value={d.when.freq}
        onChange={(v) => setWhen({ freq: v })}
      />
      {d.when.freq === 'WEEKLY' && (
        <fieldset className={s.days}>
          <legend className={s.daysLegend}>{t('sched.days')}</legend>
          {DAYS.map((day) => (
            <Checkbox
              key={day}
              isSelected={d.when.days.includes(day)}
              onChange={(on) => toggleDay(day, on)}
            >
              {t(DAY_KEY[day])}
            </Checkbox>
          ))}
        </fieldset>
      )}
      {d.when.freq === 'MONTHLY' && (
        <Select<string>
          label={t('sched.monthDay')}
          options={[
            ...Array.from({ length: 28 }, (_, i) => ({ id: String(i + 1), label: String(i + 1) })),
            { id: '-1', label: t('sched.lastDay') },
          ]}
          value={String(d.when.monthDay)}
          onChange={(v) => v && setWhen({ monthDay: Number(v) })}
        />
      )}
      <TimeField
        label={t('sched.time')}
        description={t('sched.tz')}
        value={d.when.time}
        onChange={(m) => setWhen({ time: m ?? 0 })}
        testId="agents-schedule-time"
      />
      <Switch
        isSelected={d.allowMail}
        description={t('sched.mailHint')}
        onChange={(v) => set({ allowMail: v })}
      >
        {t('sched.mailLabel')}
      </Switch>
      <NumberField
        label={t('sched.tokens')}
        minValue={1000}
        maxValue={500000}
        step={1000}
        value={d.tokenBudget}
        onChange={(v) => set({ tokenBudget: v })}
      />
      <NumberField
        label={t('sched.steps')}
        minValue={2}
        maxValue={30}
        value={d.maxSteps}
        onChange={(v) => set({ maxSteps: v })}
      />
      <NumberField
        label={t('sched.plans')}
        minValue={1}
        maxValue={50}
        value={d.maxPlans}
        onChange={(v) => set({ maxPlans: v })}
      />
      <Switch isSelected={d.paused} onChange={(v) => set({ paused: v })}>
        {t('sched.pausedLabel')}
      </Switch>
    </FormDrawer>
  )
}
