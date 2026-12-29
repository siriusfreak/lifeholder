import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useQuery } from '@connectrpc/connect-query'
import { useState } from 'react'
import { Link } from 'react-router'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { useDecisionLabels } from '../../components/decisions/labels.ts'
import { ActionsService, riskCode as decisionRisk } from '../../components/decisions/queries.ts'
import { type AgentCall, CallStatus } from '../../gen/lifeholder/agent/v1/system_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Button, ButtonLink } from '../../ui/kit/Button.tsx'
import { Chip, RiskChip, StatusChip } from '../../ui/kit/Chip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordDrawer, type RecordTab } from '../../ui/kit/RecordDrawer.tsx'
import { RecordList } from '../../ui/kit/RecordTracker.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import s from './SystemAgentsPage.module.css'
import { AgentCallService, riskCode, type ST, Surface, TokenService } from './systemApi.ts'
import { codeText, systemMessages } from './systemI18n.ts'

const SURFACES = ['all', 'mcp', 'chat', 'schedule'] as const
const STATUSES = ['all', 'ok', 'approval', 'error'] as const
const SURFACE_KEY = {
  all: 'calls.all',
  mcp: 'calls.mcp',
  chat: 'calls.chat',
  schedule: 'calls.schedule',
} as const
const STATUS_KEY = {
  all: 'calls.all',
  ok: 'calls.ok',
  approval: 'calls.approval',
  error: 'calls.errors',
} as const
const PAGE = 50
const ALL_TOKENS = 'all'

const schema = {
  call: param.string({ max: 36 }),
  surface: param.oneOf(SURFACES, 'all'),
  status: param.oneOf(STATUSES, 'all'),
  token: param.string({ max: 36 }),
}

// «Журнал вызовов» (AGENT-FIRST §3.5): every tool call of the caller's MCP clients and of the
// assistant, newest first, filtered by where it came from, its outcome and the connection; a call
// opens with its argument summary and the plans it made or acted on. Only the caller's own.
export function CallsTab() {
  const t = useT(systemMessages)
  const { fmt } = useLocale()
  const [url, setUrl] = useUrlState(schema)
  const [size, setSize] = useState(PAGE)
  const tokens = useQuery(TokenService.method.listMcpTokens, {})
  const q = useQuery(AgentCallService.method.listAgentCalls, {
    pageSize: size,
    ...(url.surface === 'mcp' ? { surface: Surface.MCP } : {}),
    ...(url.surface === 'chat' ? { surface: Surface.CHAT } : {}),
    ...(url.surface === 'schedule' ? { surface: Surface.SCHEDULE } : {}),
    ...(url.status === 'ok' ? { status: CallStatus.OK } : {}),
    ...(url.status === 'error' ? { status: CallStatus.ERROR } : {}),
    ...(url.status === 'approval' ? { status: CallStatus.NEEDS_APPROVAL } : {}),
    ...(url.token ? { tokenId: url.token } : {}),
  })
  const rows = q.data?.items ?? []
  const total = q.data?.page?.totalSize ?? 0
  const opened = url.call ? rows.find((c) => c.id === url.call) : undefined
  const ids = rows.map((c) => c.id)
  const at = opened ? ids.indexOf(opened.id) : -1
  const status = q.isPending ? (
    <Skeleton rows={4} />
  ) : q.isError ? (
    <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  ) : rows.length === 0 ? (
    <p className={s.text} data-testid="agents-calls-empty">
      {t('calls.empty')}
    </p>
  ) : undefined
  const tokenOptions = [
    { id: ALL_TOKENS, label: t('calls.allTokens') },
    ...(tokens.data?.items ?? []).map((x) => ({ id: x.id, label: x.name })),
  ]
  return (
    <div className={s.tab}>
      <RecordList<AgentCall>
        label={t('calls.label')}
        testId="agents-calls"
        rowTestId="agents-call"
        rows={rows}
        rowKey={(c) => c.id}
        rowName={(c) => c.tool}
        titleLabel={t('calls.col.tool')}
        title={(c) => <span className={s.mono}>{c.tool}</span>}
        sub={(c) => (
          <>
            {c.clientLabel || t('calls.assistant')}
            {c.planIds.length > 0 && ` · ${t('calls.plans', { n: c.planIds.length })}`}
          </>
        )}
        lead={(c) => <Icon name={c.surface === Surface.CHAT ? 'spark' : 'link'} size={16} />}
        columns={[
          {
            id: 'class',
            label: t('calls.col.class'),
            width: 'sm',
            render: (c) => {
              const r = riskCode(c.risk)
              return r ? <RiskChip risk={r} compact /> : null
            },
          },
          {
            id: 'result',
            label: t('calls.col.result'),
            width: 'md',
            render: (c) => <Outcome t={t} c={c} />,
          },
          {
            id: 'when',
            label: t('calls.col.when'),
            width: 'md',
            priority: 'low',
            render: (c) => (
              <span className={s.muted}>{c.at ? fmt.dateTime(timestampDate(c.at)) : ''}</span>
            ),
          },
        ]}
        tone={(c) => (c.status === CallStatus.ERROR ? 'attn' : undefined)}
        rowData={(c) => ({ id: c.id, tool: c.tool })}
        openId={opened?.id ?? null}
        onOpen={(id) => setUrl({ call: id })}
        toolbar={
          <div className={s.toolbar}>
            <SegmentedControl
              label={t('calls.surface')}
              size="sm"
              options={SURFACES.map((v) => ({
                value: v,
                label: t(SURFACE_KEY[v]),
              }))}
              value={url.surface}
              onChange={(surface) => setUrl({ surface, call: '' }, { replace: true })}
            />
            <SegmentedControl
              label={t('calls.status')}
              size="sm"
              options={STATUSES.map((v) => ({
                value: v,
                label: t(STATUS_KEY[v]),
              }))}
              value={url.status}
              onChange={(st) => setUrl({ status: st, call: '' }, { replace: true })}
            />
            {tokenOptions.length > 1 && (
              <div className={s.tokenSelect}>
                <Select
                  aria-label={t('calls.token')}
                  options={tokenOptions}
                  value={url.token || ALL_TOKENS}
                  onChange={(v) =>
                    setUrl({ token: v && v !== ALL_TOKENS ? v : '', call: '' }, { replace: true })
                  }
                />
              </div>
            )}
          </div>
        }
        {...(status ? { status } : {})}
        foot={
          rows.length > 0 && (
            <span className={s.foot}>
              {t('calls.foot', { n: rows.length, total })}
              {rows.length < total && size < 200 && (
                <Button size="sm" variant="ghost" onPress={() => setSize((n) => n + PAGE)}>
                  {t('calls.more')}
                </Button>
              )}
            </span>
          )
        }
      />
      {url.call !== '' && q.isSuccess && (
        <CallDrawer
          t={t}
          id={url.call}
          call={opened}
          nav={{
            onPrev: at > 0 ? () => setUrl({ call: ids[at - 1] ?? '' }) : undefined,
            onNext:
              at >= 0 && at < ids.length - 1
                ? () => setUrl({ call: ids[at + 1] ?? '' })
                : undefined,
            ...(at >= 0 ? { index: at, total: ids.length, more: rows.length < total } : {}),
          }}
          onClose={() => setUrl({ call: '' })}
        />
      )}
    </div>
  )
}

function Outcome({ t, c }: { t: ST; c: AgentCall }) {
  return (
    <span className={s.cluster}>
      {c.status === CallStatus.ERROR ? (
        <StatusChip tone="danger">{codeText(t, c.errorCode || 'failed')}</StatusChip>
      ) : c.status === CallStatus.NEEDS_APPROVAL ? (
        <StatusChip tone="warn">{t('calls.approvalChip')}</StatusChip>
      ) : (
        <StatusChip tone="ok">{t('calls.okChip')}</StatusChip>
      )}
      {c.mailTaint && (
        <Chip tone="private" icon={<Icon name="lock" size={12} />}>
          {t('cond.mail')}
        </Chip>
      )}
    </span>
  )
}

type CallTab = 'call' | 'plans'

// One call: who and when, how it ended, the argument summary, the plans it made or acted on.
function CallDrawer({
  t,
  id,
  call,
  nav,
  onClose,
}: {
  t: ST
  id: string
  call: AgentCall | undefined
  nav: { onPrev?: (() => void) | undefined; onNext?: (() => void) | undefined }
  onClose: () => void
}) {
  const { fmt } = useLocale()
  const [tab, setTab] = useState<CallTab>('call')
  // A call that is not on the loaded page (a link from «Подключения») is read on its own.
  const one = useQuery(
    AgentCallService.method.getAgentCall,
    { id },
    { enabled: call === undefined, retry: false },
  )
  const c = call ?? one.data?.call
  const common = {
    open: true,
    onClose,
    kind: t('call.kind'),
    icon: 'spark' as const,
    nav,
    testId: 'agents-call-drawer',
    closeTestId: 'agents-call-close',
  }
  if (!c) {
    const status = one.isPending ? (
      <Skeleton rows={3} />
    ) : (
      <p className={s.text}>{t('call.gone')}</p>
    )
    return <RecordDrawer<CallTab> {...common} status={status} />
  }
  const risk = riskCode(c.risk)
  const tabs: RecordTab<CallTab>[] = [
    { id: 'call', label: t('call.kind'), render: () => <CallMain t={t} c={c} /> },
    {
      id: 'plans',
      label: t('call.plans'),
      ...(c.planIds.length > 0 ? { count: c.planIds.length } : {}),
      render: () => <CallPlans t={t} ids={c.planIds} />,
    },
  ]
  return (
    <RecordDrawer<CallTab>
      {...common}
      title={<span className={s.mono}>{c.tool}</span>}
      meta={
        <span className={s.cluster}>
          {risk && <RiskChip risk={risk} />}
          <Outcome t={t} c={c} />
        </span>
      }
      byline={
        <>
          {c.clientLabel || t('calls.assistant')}
          {c.at && ` · ${fmt.dateTime(timestampDate(c.at))}`}
        </>
      }
      tabs={tabs}
      tab={tab}
      onTabChange={setTab}
    />
  )
}

function CallMain({ t, c }: { t: ST; c: AgentCall }) {
  return (
    <div className={s.stack}>
      <dl className={s.facts}>
        <dt>{t('call.who')}</dt>
        <dd>{c.clientLabel || t('calls.assistant')}</dd>
        {c.status === CallStatus.ERROR && (
          <>
            <dt>{t('call.error')}</dt>
            <dd title={c.errorCode}>{codeText(t, c.errorCode || 'failed')}</dd>
          </>
        )}
        <dt>{t('call.duration')}</dt>
        <dd>{t('call.ms', { n: c.durationMs })}</dd>
        <dt>{t('call.size')}</dt>
        <dd>{t('call.bytes', { n: c.resultBytes })}</dd>
        {Object.keys(c.masked).length > 0 && (
          <>
            <dt>{t('call.masked')}</dt>
            <dd data-testid="agents-call-masked">
              {Object.entries(c.masked)
                .map(([k, n]) => `${k} ×${n}`)
                .join(', ')}
            </dd>
          </>
        )}
        {c.sessionId && (
          <>
            <dt>{t('call.session')}</dt>
            <dd>
              <Link to={`/assistant/sessions?session=${c.sessionId}`}>{t('call.toSession')}</Link>
            </dd>
          </>
        )}
      </dl>
      <div>
        <h3 className={s.subhead}>{t('call.args')}</h3>
        <pre className={s.args} data-testid="agents-call-args">
          {JSON.stringify(c.args ?? {}, null, 2)}
        </pre>
      </div>
    </div>
  )
}

function CallPlans({ t, ids }: { t: ST; ids: readonly string[] }) {
  if (ids.length === 0) return <p className={s.text}>{t('call.noPlans')}</p>
  return (
    <ul className={s.plans} data-testid="agents-call-plans">
      {ids.map((id) => (
        <PlanRow key={id} t={t} id={id} />
      ))}
    </ul>
  )
}

function PlanRow({ t, id }: { t: ST; id: string }) {
  const labels = useDecisionLabels()
  const q = useQuery(ActionsService.method.getDecision, { id }, { retry: false })
  const d = q.data?.decision
  const risk = d ? decisionRisk(d.riskClass) : undefined
  return (
    <li className={s.planRow} data-testid="agents-call-plan">
      {q.isPending ? (
        <Skeleton rows={1} />
      ) : d ? (
        <>
          <span className={s.planTitle}>{labels.title(d)}</span>
          {risk && <RiskChip risk={risk} compact />}
          <ButtonLink size="sm" variant="ghost" href={`/decide/${id}`}>
            {t('call.plan')}
          </ButtonLink>
        </>
      ) : (
        <span className={s.muted}>{t('call.planGone')}</span>
      )}
    </li>
  )
}
