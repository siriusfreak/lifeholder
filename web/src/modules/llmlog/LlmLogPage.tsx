import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useInfiniteQuery, useMutation } from '@connectrpc/connect-query'
import { useMemo } from 'react'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Card } from '../../ui/kit/Card.tsx'
import { Chip, StatusChip } from '../../ui/kit/Chip.tsx'
import { question, useConfirm } from '../../ui/kit/Dialog.tsx'
import { type Kpi, KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { EmptyState, ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordList, RecordTracker } from '../../ui/kit/RecordTracker.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import { PageHeader } from '../../ui/PageHeader.tsx'
import { CallDrawer } from './CallDrawer.tsx'
import { messages, TASKS } from './i18n.ts'
import { classLabel, OUTCOME_TONE, type T, taskLabel } from './labels.ts'
import s from './llmlog.module.css'
import {
  type Call,
  inputTokens,
  KeptReason,
  LlmLogService,
  outcomeName,
  PAGE,
  type Summary,
  useInvalidateLlmLog,
} from './queries.ts'
import { RedactionCard } from './RedactionCard.tsx'

const ALL = '__all__'
const schema = {
  task: param.string({ max: 80 }),
  call: param.string({ max: 64 }),
}

// «Система → Что видели модели» (§9.62): the 30-day summary, the caller's own LLM calls newest
// first (a drawer per call at ?call=<id>, filtered by ?task=, paged with the server's cursor), the
// models used and the redaction switches (their only place). The server answers with the caller's
// own log only; the page asks for nothing else and shows what comes back.
export function LlmLogPage() {
  const t = useT(messages)
  const { fmt } = useLocale()
  const { confirm, dialog } = useConfirm()
  const invalidate = useInvalidateLlmLog()
  const [p, set] = useUrlState(schema)
  const q = useInfiniteQuery(
    LlmLogService.method.listLlmCalls,
    { cursor: '', limit: PAGE, ...(p.task ? { task: p.task } : {}) },
    { pageParamKey: 'cursor', getNextPageParam: (last) => last.nextCursor || undefined },
  )
  const clear = useMutation(LlmLogService.method.clearLlmCalls, {
    onSuccess: () => {
      set({ call: '' })
      void invalidate()
    },
  })
  const items = useMemo(() => q.data?.pages.flatMap((x) => x.items) ?? [], [q.data])
  const summary = q.data?.pages[0]?.summary
  const ids = items.map((c) => c.id)
  const at = p.call ? ids.indexOf(p.call) : -1
  const taskOptions = useMemo(
    () => [
      { id: ALL, label: t('calls.all') },
      ...TASKS.map((x) => ({ id: x as string, label: taskLabel(t, x) })),
      ...(p.task && !(TASKS as readonly string[]).includes(p.task)
        ? [{ id: p.task, label: p.task }]
        : []),
    ],
    [t, p.task],
  )

  const status = q.isPending ? (
    <Skeleton rows={5} label={t('loading')} />
  ) : q.isError ? (
    <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  ) : items.length === 0 ? (
    <div data-testid="llmlog-empty">
      <EmptyState title={t('calls.empty')} inline />
    </div>
  ) : undefined

  return (
    <div className={s.page} data-testid="llmlog-page">
      <PageHeader title={t('page.title')}>
        <Button
          variant="danger-soft"
          isDisabled={clear.isPending || items.length === 0}
          onPress={() =>
            confirm({
              ...question(t('calls.clearConfirm')),
              icon: <Icon name="trash" />,
              onConfirm: () => clear.mutateAsync({}),
            })
          }
          data-testid="llmlog-clear"
        >
          <Icon name="trash" size={16} />
          {t('calls.clear')}
        </Button>
      </PageHeader>
      {dialog}
      <p className={s.lead}>{t('page.lead')}</p>
      {clear.isError && <ErrorState inline error={clear.error} />}
      <RecordTracker
        testId="llmlog-tracker"
        kpis={summary && <Kpis t={t} s={summary} />}
        list={
          <RecordList<Call>
            label={t('calls.title')}
            testId="llmlog-calls"
            rowTestId="llmlog-call"
            toolbar={
              <div className={s.toolbar}>
                <h2 className={s.h}>{t('calls.title')}</h2>
                <div className={s.filter} data-testid="llmlog-task-filter">
                  <Select<string>
                    label={t('calls.filter')}
                    options={taskOptions}
                    value={p.task || ALL}
                    onChange={(v) => set({ task: !v || v === ALL ? '' : v, call: '' })}
                  />
                </div>
              </div>
            }
            rows={items}
            rowKey={(c) => c.id}
            rowName={(c) => taskLabel(t, c.task)}
            titleLabel={t('col.task')}
            title={(c) => taskLabel(t, c.task)}
            sub={(c) => (
              <span className={s.sub}>
                {c.provider} · {c.model}
              </span>
            )}
            lead={() => <Icon name="spark" size={16} />}
            columns={[
              {
                id: 'outcome',
                label: t('col.outcome'),
                width: 'sm',
                render: (c) => (
                  <StatusChip tone={OUTCOME_TONE[outcomeName(c.outcome)]}>
                    {t(`outcome.${outcomeName(c.outcome)}`)}
                  </StatusChip>
                ),
              },
              {
                id: 'hidden',
                label: t('col.hidden'),
                width: 'lg',
                render: (c) => <Hidden t={t} c={c} />,
              },
              {
                id: 'tokens',
                label: t('col.tokens'),
                width: 'md',
                align: 'end',
                priority: 'low',
                render: (c) => (
                  <span className={s.num}>
                    {t('calls.tokens', {
                      input: fmt.number(Number(inputTokens(c))),
                      output: fmt.number(Number(c.outputTokens)),
                    })}
                  </span>
                ),
              },
              {
                id: 'when',
                label: t('col.when'),
                width: 'md',
                priority: 'low',
                render: (c) => <When c={c} />,
              },
            ]}
            tone={(c) => (outcomeName(c.outcome) === 'ok' ? undefined : 'attn')}
            rowData={(c) => ({ outcome: outcomeName(c.outcome) })}
            openId={p.call || null}
            onOpen={(id) => set({ call: id })}
            status={status}
            foot={
              q.hasNextPage ? (
                <Button
                  size="sm"
                  isDisabled={q.isFetchingNextPage}
                  onPress={() => void q.fetchNextPage()}
                  data-testid="llmlog-more"
                >
                  {t('calls.more')}
                </Button>
              ) : undefined
            }
          />
        }
        aside={
          <div className={s.aside}>
            {summary && summary.calls > 0 && <Models t={t} s={summary} />}
            <RedactionCard />
          </div>
        }
      />
      {p.call && (
        <CallDrawer
          t={t}
          call={at >= 0 ? items[at] : undefined}
          loading={q.isPending}
          nav={{
            onPrev: at > 0 ? () => set({ call: ids[at - 1] ?? '' }) : undefined,
            onNext:
              at >= 0 && at < ids.length - 1 ? () => set({ call: ids[at + 1] ?? '' }) : undefined,
            ...(at >= 0 ? { index: at, total: ids.length, more: q.hasNextPage } : {}),
          }}
          onClose={() => set({ call: '' })}
        />
      )}
    </div>
  )
}

function When({ c }: { c: Call }) {
  const { fmt } = useLocale()
  return (
    <span className={s.num}>{c.startedAt ? fmt.dateTime(timestampDate(c.startedAt)) : '—'}</span>
  )
}

// What was hidden and what went as it is, in one line of the row.
function Hidden({ t, c }: { t: T; c: Call }) {
  const masked = c.masked.map((m) => `${classLabel(t, m.class)} × ${m.n}`).join(', ')
  const kept = c.kept
    .map(
      (k) =>
        `${classLabel(t, k.class)} × ${k.n} (${k.reason === KeptReason.SETTING ? t('calls.keptSetting') : t('calls.keptTask')})`,
    )
    .join(', ')
  return (
    <span className={s.hidden}>
      {masked && <span>{t('calls.masked', { list: masked })}</span>}
      {masked && kept && ' · '}
      {kept && <span className={s.kept}>{t('calls.kept', { list: kept })}</span>}
      {!masked && !kept && <span className={s.mutedInline}>{t('calls.nothing')}</span>}
      {c.attachments > 0 && (
        <span className={s.mutedInline}> · {t('calls.files', { n: c.attachments })}</span>
      )}
    </span>
  )
}

function Kpis({ t, s: sum }: { t: T; s: Summary }) {
  const { fmt } = useLocale()
  const input = sum.models.reduce((a, m) => a + Number(m.inputTokens), 0)
  const output = sum.models.reduce((a, m) => a + Number(m.outputTokens), 0)
  const masked = sum.masked.reduce((a, m) => a + m.n, 0)
  const kept = sum.kept.reduce((a, m) => a + m.n, 0)
  const items: Kpi[] = [
    {
      id: 'calls',
      testId: 'llmlog-kpi-calls',
      label: t('kpi.calls'),
      value: fmt.number(sum.calls),
      sub: t('kpi.callsSub', { days: sum.days }),
    },
    {
      id: 'tokens',
      testId: 'llmlog-kpi-tokens',
      label: t('kpi.tokens'),
      value: fmt.number(input + output),
      sub: t('kpi.tokensSub', { input: fmt.number(input), output: fmt.number(output) }),
    },
    {
      id: 'masked',
      testId: 'llmlog-kpi-masked',
      label: t('kpi.masked'),
      value: fmt.number(masked),
      sub: t('kpi.maskedSub'),
    },
    {
      id: 'kept',
      testId: 'llmlog-kpi-kept',
      label: t('kpi.kept'),
      value: fmt.number(kept),
      sub: t('kpi.keptSub', { n: sum.attachments }),
      ...(kept + sum.attachments > 0 ? { tone: 'warn' as const } : {}),
    },
  ]
  return <KpiStrip items={items} label={t('kpi.label')} />
}

// The models of the last 30 days and the classes hidden or sent as they are, by count.
function Models({ t, s: sum }: { t: T; s: Summary }) {
  const { fmt } = useLocale()
  return (
    <div data-testid="llmlog-summary">
      <Card title={t('models.title', { days: sum.days })}>
        <div className={s.stack}>
          <ul className={s.models}>
            {sum.models.map((m) => (
              <li key={`${m.provider}/${m.model}`}>
                <strong>{m.provider}</strong> · {m.model}
                <span className={s.mutedInline}>
                  {' — '}
                  {t('summary.tokens', {
                    calls: fmt.number(m.calls),
                    input: fmt.number(Number(m.inputTokens)),
                    output: fmt.number(Number(m.outputTokens)),
                  })}
                </span>
              </li>
            ))}
          </ul>
          {sum.masked.length > 0 && (
            <div>
              <p className={s.muted}>{t('summary.masked')}</p>
              <div className={s.chips} data-testid="llmlog-summary-masked">
                {sum.masked.map((m) => (
                  <Chip key={m.class} tone="ok">
                    {classLabel(t, m.class)} · {m.n}
                  </Chip>
                ))}
              </div>
            </div>
          )}
          {sum.kept.length > 0 && (
            <div>
              <p className={s.muted}>{t('summary.kept')}</p>
              <div className={s.chips} data-testid="llmlog-summary-kept">
                {sum.kept.map((m) => (
                  <Chip key={`${m.class}/${m.reason}`} tone="warn">
                    {classLabel(t, m.class)} · {m.n}
                  </Chip>
                ))}
              </div>
            </div>
          )}
          {sum.attachments > 0 && (
            <p className={s.muted}>{t('summary.attachments', { n: sum.attachments })}</p>
          )}
        </div>
      </Card>
    </div>
  )
}
