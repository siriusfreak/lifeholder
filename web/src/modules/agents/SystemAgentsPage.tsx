import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useQuery } from '@connectrpc/connect-query'
import { Link, Outlet } from 'react-router'
import { CallStatus } from '../../gen/lifeholder/agent/v1/system_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { ButtonLink } from '../../ui/kit/Button.tsx'
import { Card } from '../../ui/kit/Card.tsx'
import { RiskChip, StatusChip } from '../../ui/kit/Chip.tsx'
import { Skeleton } from '../../ui/kit/QueryState.tsx'
import { SectionTabs } from '../../ui/kit/SectionTabs.tsx'
import { PageHeader } from '../../ui/PageHeader.tsx'
import { McpCard } from '../settings/McpCard.tsx'
import { messages } from './i18n.ts'
import s from './SystemAgentsPage.module.css'
import { AgentCallService, riskCode } from './systemApi.ts'
import { systemMessages } from './systemI18n.ts'

export const BASE = '/system/agents'

// «Система → Агенты» (agents/system-agents.html, AGENT-FIRST §5д): the sub-pages Автономия,
// Подключения (the index: old links to the MCP card land here), Инструкции, Расписания, Журнал
// вызовов, and «Что видели модели» (its own tab of the hub).
export function SystemAgentsLayout() {
  const t = useT(messages)
  const ts = useT(systemMessages)
  return (
    <div className={s.page} data-testid="system-agents">
      <div className={s.head}>
        <PageHeader title={t('system.title')} />
        <p className={s.lead}>{t('system.lead')}</p>
      </div>
      <SectionTabs
        label={ts('tabs.label')}
        size="sm"
        items={[
          {
            id: 'autonomy',
            label: ts('tab.autonomy'),
            to: `${BASE}/autonomy`,
            testId: 'agents-tab-autonomy',
          },
          {
            id: 'connections',
            label: ts('tab.connections'),
            to: BASE,
            end: true,
            testId: 'agents-tab-connections',
          },
          {
            id: 'instructions',
            label: ts('tab.instructions'),
            to: `${BASE}/instructions`,
            testId: 'agents-tab-instructions',
          },
          {
            id: 'schedules',
            label: ts('tab.schedules'),
            to: `${BASE}/schedules`,
            testId: 'agents-tab-schedules',
          },
          { id: 'calls', label: ts('tab.calls'), to: `${BASE}/calls`, testId: 'agents-tab-calls' },
          { id: 'llm', label: ts('tab.llm'), to: '/system/llm-log', testId: 'agents-tab-llm' },
        ]}
      />
      <Outlet />
    </div>
  )
}

// «Подключения»: the caller's tokens and OAuth clients with their scopes and mode, the latest
// calls, and the way to what agents decided.
export function ConnectionsTab() {
  const t = useT(messages)
  return (
    <div className={s.tab} data-testid="agents-connections">
      <McpCard calls />
      <RecentCalls />
      <Card title={t('system.journal')}>
        <div className={s.journal} data-testid="system-agents-journal">
          <p className={s.text}>{t('system.journalText')}</p>
          <div className={s.actions}>
            <ButtonLink
              href="/assistant/journal?actor=agent"
              data-testid="system-agents-to-journal"
            >
              <Icon name="spark" size={16} />
              {t('system.toJournal')}
            </ButtonLink>
            <ButtonLink href="/assistant/sessions" variant="ghost">
              {t('system.toSessions')}
            </ButtonLink>
          </div>
        </div>
      </Card>
    </div>
  )
}

// The last five calls of any connection, each opening its entry of the journal.
function RecentCalls() {
  const ts = useT(systemMessages)
  const { fmt } = useLocale()
  const q = useQuery(AgentCallService.method.listAgentCalls, { pageSize: 5 })
  const items = q.data?.items ?? []
  return (
    <Card
      title={ts('conn.recent')}
      actions={
        <ButtonLink size="sm" variant="ghost" href={`${BASE}/calls`}>
          {ts('conn.toCalls')}
        </ButtonLink>
      }
    >
      {q.isPending ? (
        <Skeleton rows={2} />
      ) : items.length === 0 ? (
        <p className={s.text}>{ts('conn.noCalls')}</p>
      ) : (
        <ul className={s.recent} data-testid="agents-recent-calls">
          {items.map((c) => {
            const risk = riskCode(c.risk)
            return (
              <li key={c.id} className={s.recentRow}>
                <Link className={s.recentTool} to={`${BASE}/calls?call=${c.id}`}>
                  {c.tool}
                </Link>
                <span className={s.recentWho}>
                  {c.clientLabel || ts('calls.assistant')}
                  {c.planIds.length > 0 && ` · ${ts('calls.plans', { n: c.planIds.length })}`}
                </span>
                {risk && <RiskChip risk={risk} compact />}
                {c.status === CallStatus.ERROR && (
                  <StatusChip tone="danger">{c.errorCode || 'error'}</StatusChip>
                )}
                {c.status === CallStatus.NEEDS_APPROVAL && (
                  <StatusChip tone="warn">{ts('calls.approvalChip')}</StatusChip>
                )}
                <span className={s.recentWhen}>
                  {c.at ? fmt.dateTime(timestampDate(c.at)) : ''}
                </span>
              </li>
            )
          })}
        </ul>
      )}
    </Card>
  )
}
