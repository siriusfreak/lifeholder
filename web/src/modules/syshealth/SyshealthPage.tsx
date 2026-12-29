import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useState } from 'react'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { StatusChip } from '../../ui/kit/Chip.tsx'
import { type Kpi, KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { EmptyState, ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordList, RecordTracker } from '../../ui/kit/RecordTracker.tsx'
import { Untrusted } from '../../ui/kit/Untrusted.tsx'
import { PageHeader } from '../../ui/PageHeader.tsx'
import { messages } from './i18n.ts'
import { LlmCard, usd } from './LlmCard.tsx'
import { errorText, jobLabel } from './labels.ts'
import { STATUS_TONE, sourceIcon, type T, todo } from './parts.ts'
import {
  ago,
  type FailedJob,
  type GetSourceHealthResponse,
  jobStateName,
  type Source,
  SourceHealthService,
  type SourceName,
  type StatusName,
  sourceName,
  statusName,
  tsDate,
  useInvalidateSyshealth,
} from './queries.ts'
import { SourceDrawer } from './SourceDrawer.tsx'
import s from './syshealth.module.css'
import { UnitsCard } from './UnitsCard.tsx'

const schema = { source: param.string({ max: 32 }) }

// «Система → Источники» (§9.58, PLAN §3 stage 8: the one place of «здоровье источников»): the
// figures, every source of the caller with its state, last success and what to do (a drawer per
// source at ?source=<id>, links.ts), the failed jobs with «Повторить» and the LLM spend. The
// server scopes it: only the caller's own sources and the shared system jobs come back.
export function SyshealthPage() {
  const t = useT(messages)
  const { fmt } = useLocale()
  const [p, set] = useUrlState(schema)
  const q = useQuery(SourceHealthService.method.getSourceHealth, {})
  const check = useMutation(SourceHealthService.method.checkSourceHealth)
  const o = q.data
  const now = tsDate(o?.checkedAt) ?? new Date()
  const sources = o?.sources ?? []
  const ids = sources.map((x) => sourceName(x.key))
  const at = p.source ? ids.indexOf(p.source as SourceName) : -1
  const open = at >= 0 ? sources[at] : undefined

  const status = q.isPending ? (
    <Skeleton rows={5} label={t('loading')} />
  ) : q.isError ? (
    <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  ) : sources.length === 0 ? (
    <EmptyState title={t('sources.empty')} inline />
  ) : undefined

  return (
    <div className={s.page} data-testid="syshealth-page">
      <PageHeader title={t('page.title')}>
        <Button
          variant="pri"
          isDisabled={check.isPending}
          onPress={() => check.mutate({})}
          data-testid="syshealth-check"
        >
          <Icon name="refresh" size={16} />
          {check.isSuccess ? t('check.queued') : t('check.now')}
        </Button>
      </PageHeader>
      <p className={s.lead}>
        {t('page.lead')}
        {o?.checkedAt && (
          <span className={s.stamp}> · {t('checked.at', { time: fmt.dateTime(now) })}</span>
        )}
      </p>
      {check.isError && <ErrorState inline error={check.error} />}
      <RecordTracker
        testId="syshealth-tracker"
        kpis={o && <Kpis t={t} o={o} />}
        list={
          <>
            <RecordList<Source>
              label={t('sources.title')}
              testId="syshealth-sources"
              rowTestId="syshealth-source"
              toolbar={<h2 className={s.h}>{t('sources.title')}</h2>}
              rows={sources}
              rowKey={(x) => sourceName(x.key)}
              rowName={(x) => t(`source.${sourceName(x.key)}`)}
              titleLabel={t('col.source')}
              title={(x) => t(`source.${sourceName(x.key)}`)}
              sub={(x) => <SourceSub t={t} src={x} now={now} />}
              lead={(x) => <Icon name={sourceIcon(sourceName(x.key))} size={16} />}
              columns={[
                {
                  id: 'status',
                  label: t('col.status'),
                  width: 'md',
                  render: (x) => (
                    <StatusChip tone={STATUS_TONE[statusName(x.status)]}>
                      {t(`status.${statusName(x.status)}`)}
                    </StatusChip>
                  ),
                },
                {
                  id: 'todo',
                  label: t('col.todo'),
                  width: 'lg',
                  priority: 'low',
                  render: (x) => <span className={s.todo}>{t(todo(x).key)}</span>,
                },
              ]}
              tone={(x) => (statusName(x.status) === 'failing' ? 'attn' : undefined)}
              rowData={(x) => ({ source: sourceName(x.key), status: statusName(x.status) })}
              openId={p.source || null}
              onOpen={(id) => set({ source: id })}
              status={status}
            />
            {o && <Jobs t={t} jobs={o.failedJobs} onSource={(id) => set({ source: id })} />}
          </>
        }
        aside={o?.llm && <LlmCard t={t} l={o.llm} />}
      />
      <UnitsCard />
      {p.source && (
        <SourceDrawer
          t={t}
          src={open}
          now={now}
          jobs={o?.failedJobs ?? []}
          loading={q.isPending}
          nav={{
            onPrev: at > 0 ? () => set({ source: ids[at - 1] ?? '' }) : undefined,
            onNext:
              at >= 0 && at < ids.length - 1 ? () => set({ source: ids[at + 1] ?? '' }) : undefined,
            ...(at >= 0 ? { index: at, total: ids.length } : {}),
          }}
          onClose={() => set({ source: '' })}
        />
      )}
    </div>
  )
}

function Kpis({ t, o }: { t: T; o: GetSourceHealthResponse }) {
  const count = (n: StatusName) => o.sources.filter((x) => statusName(x.status) === n).length
  const ok = count('ok')
  const failing = count('failing')
  const stale = count('stale')
  const l = o.llm
  const items: Kpi[] = [
    {
      id: 'sources',
      testId: 'syshealth-kpi-sources',
      label: t('kpi.sources'),
      value: `${ok}/${o.sources.length}`,
      sub:
        failing + stale === 0
          ? t('kpi.sourcesSub.ok')
          : t('kpi.sourcesSub.bad', { failing, stale }),
      ...(failing > 0 ? { tone: 'danger' as const } : stale > 0 ? { tone: 'warn' as const } : {}),
    },
    {
      id: 'jobs',
      testId: 'syshealth-kpi-jobs',
      label: t('kpi.jobs'),
      value: String(o.failedJobs.length),
      ...(o.failedJobs.length > 0 ? { sub: t('kpi.jobsSub'), tone: 'warn' as const } : {}),
    },
    {
      id: 'llm',
      testId: 'syshealth-kpi-llm',
      label: t('kpi.llm'),
      value: l?.configured ? <UsdValue v={l.spentTodayUsd} /> : '—',
      sub: !l?.configured ? (
        t('kpi.llmOff')
      ) : l.limitUsd > 0 ? (
        <LimitLine t={t} limit={l.limitUsd} />
      ) : (
        t('llm.noLimit')
      ),
      ...(l?.configured && l.limitUsd > 0 && l.spentTodayUsd >= l.limitUsd
        ? { tone: 'danger' as const }
        : {}),
    },
  ]
  return <KpiStrip items={items} label={t('kpi.label')} columns={3} />
}

function UsdValue({ v }: { v: number }) {
  const { fmt } = useLocale()
  return <>{usd(fmt, v)}</>
}

function LimitLine({ t, limit }: { t: T; limit: number }) {
  const { fmt } = useLocale()
  return <>{t('llm.limit', { limit: usd(fmt, limit) })}</>
}

function SourceSub({ t, src, now }: { t: T; src: Source; now: Date }) {
  const { locale, fmt } = useLocale()
  const last = tsDate(src.lastSuccessAt)
  return (
    <span className={s.sub}>
      {last ? (
        <span title={fmt.dateTime(last)}>
          {t('source.lastSuccess', { when: ago(last, now, locale) })}
        </span>
      ) : (
        t('source.never')
      )}
      {sourceName(src.key) === 'bank' && src.accounts > 0 && (
        <> · {t('source.accounts', { n: src.accounts, stale: src.staleAccounts })}</>
      )}
      {statusName(src.status) === 'failing' && (
        <span className={s.fail} data-testid="syshealth-failure">
          {' · '}
          {t('source.failures', { n: src.failures })}
          {src.lastError && (
            <> · {t('source.error', { error: errorText(locale, src.lastError) })}</>
          )}
        </span>
      )}
      {src.alerted && <> · {t('source.alerted')}</>}
    </span>
  )
}

// The failed jobs with «Повторить» (no confirmation: a retry only queues the job again). A row
// opens its source; the raw error text unfolds under it as plain text.
function Jobs({
  t,
  jobs,
  onSource,
}: {
  t: T
  jobs: readonly FailedJob[]
  onSource: (id: string) => void
}) {
  const { fmt, locale } = useLocale()
  const errorDescribe = useDescribeError()
  const invalidate = useInvalidateSyshealth()
  const [done, setDone] = useState<ReadonlySet<string>>(new Set())
  const retry = useMutation(SourceHealthService.method.retrySourceJob, {
    onSuccess: (_, req) => {
      setDone((d) => new Set(d).add(String(req.id)))
      void invalidate()
    },
  })
  const byId = new Map(jobs.map((j) => [String(j.id), j]))
  return (
    <>
      {retry.isError && (
        <p className={s.error} role="alert">
          {t('failed', { reason: errorDescribe(retry.error) })}
        </p>
      )}
      <RecordList<FailedJob>
        label={t('jobs.title')}
        testId="syshealth-jobs"
        rowTestId="syshealth-job"
        keyboard={false}
        toolbar={<h2 className={s.h}>{t('jobs.title')}</h2>}
        rows={jobs}
        rowKey={(j) => String(j.id)}
        rowName={(j) => jobLabel(locale, j.kind)}
        titleLabel={t('col.job')}
        title={(j) => <span title={j.kind}>{jobLabel(locale, j.kind)}</span>}
        sub={(j) => (
          <span className={s.sub}>
            {t(`source.${sourceName(j.source)}`)} · {t(`jobs.state.${jobStateName(j.state)}`)} ·{' '}
            {t('jobs.attempts', { attempt: j.attempt, max: j.maxAttempts })}
            {j.system && <> · {t('kind.system')}</>}
          </span>
        )}
        columns={[
          {
            id: 'error',
            label: t('col.error'),
            width: 'lg',
            render: (j) => <span className={s.fail}>{j.error && errorText(locale, j.error)}</span>,
          },
          {
            id: 'when',
            label: t('col.when'),
            width: 'md',
            priority: 'low',
            render: (j) => {
              const d = tsDate(j.at)
              return <span className={s.num}>{d ? fmt.dateTime(d) : '—'}</span>
            },
          },
        ]}
        expand={(j) => (j.error ? <Untrusted text={j.error} testId="syshealth-job-raw" /> : null)}
        decisions={(j) => {
          const id = String(j.id)
          const queued = done.has(id)
          return [
            {
              label: queued ? t('jobs.retried') : t('jobs.retry'),
              onPress: () => retry.mutate({ id: j.id }),
              isDisabled: queued || (retry.isPending && retry.variables?.id === j.id),
              testId: 'syshealth-retry',
            },
          ]
        }}
        onOpen={(id) => {
          const j = byId.get(id)
          if (j) onSource(sourceName(j.source))
        }}
        status={jobs.length === 0 ? <EmptyState title={t('jobs.empty')} inline /> : undefined}
      />
    </>
  )
}
