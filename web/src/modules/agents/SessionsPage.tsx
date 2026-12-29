import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useQuery as useRpcQuery } from '@connectrpc/connect-query'
import { useState } from 'react'
import { ASSIST_PATH } from '../../app/assistant.tsx'
import { links } from '../../app/links.ts'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { DecisionCard } from '../../components/decisions/DecisionCard.tsx'
import { RevertDialog } from '../../components/decisions/dialogs.tsx'
import { decisionMessages } from '../../components/decisions/i18n.ts'
import { surfaceLabel } from '../../components/decisions/labels.ts'
import {
  ActionsService,
  HomeService,
  useDecisionActions,
} from '../../components/decisions/queries.ts'
import type { SessionActivity } from '../../gen/lifeholder/home/v1/home_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Icon } from '../../ui/icons.tsx'
import { Button, ButtonLink, IconButton } from '../../ui/kit/Button.tsx'
import { ActorChip, Chip, StatusChip, type StatusTone } from '../../ui/kit/Chip.tsx'
import { KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { AssistantHeader } from '../chat/parts/AssistantHeader.tsx'
import { messages } from './i18n.ts'
import s from './SessionsPage.module.css'

type Key = MessageKey<typeof messages>
type T = TFunction<Key>

const STATES = ['all', 'active', 'waiting', 'done', 'error'] as const
type StateFilter = (typeof STATES)[number]

const TONE: Readonly<Record<string, StatusTone>> = {
  active: 'accent',
  waiting_for_human: 'accent',
  done: 'ok',
  error: 'danger',
  cancelled: 'neutral',
}

const schema = {
  state: param.oneOf(STATES, 'all'),
  session: param.string({ max: 36 }),
}

function matches(x: SessionActivity, f: StateFilter): boolean {
  switch (f) {
    case 'all':
      return true
    case 'active':
      return x.state === 'active'
    case 'waiting':
      return x.waiting > 0 || x.state === 'waiting_for_human'
    case 'done':
      return x.state === 'done'
    case 'error':
      return x.state === 'error' || x.failed > 0
  }
}

// «Помощник → Поручения» (agents/agent-hub.html): the caller's agent sessions of the week — who ran
// them, their state, what their plans did — with «Решить» for what waits on Home, and the chosen
// task beside the list: its plans and changes, each with its revert, and «Откатить всё поручение».
export function SessionsPage() {
  const t = useT(messages)
  const td = useT(decisionMessages)
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const [url, setUrl] = useUrlState(schema)
  const q = useRpcQuery(HomeService.method.listSessions, { days: 7, pageSize: 200 })
  const items = q.data?.items ?? []
  const shown = items.filter((x) => matches(x, url.state))
  const selected = items.find((x) => x.sessionId === url.session)
  const sum = (f: (x: SessionActivity) => number) => items.reduce((n, x) => n + f(x), 0)
  return (
    <>
      <AssistantHeader />
      <div className={s.layout}>
        <div className={s.main}>
          <KpiStrip
            items={[
              {
                id: 'running',
                label: t('kpi.running'),
                value: items.filter((x) => x.state === 'active').length,
              },
              {
                id: 'waiting',
                label: t('kpi.waiting'),
                value: items.filter((x) => x.waiting > 0).length,
                sub: t('kpi.waitingSub', { n: sum((x) => x.waiting) }),
              },
              {
                id: 'errors',
                label: t('kpi.errors'),
                value: items.filter((x) => x.state === 'error' || x.failed > 0).length,
              },
              {
                id: 'changes',
                label: t('kpi.changes'),
                value: sum((x) => x.applied),
                sub: t('kpi.reverted', { n: sum((x) => x.reverted) }),
              },
            ]}
          />
          <SegmentedControl
            label={t('filter.label')}
            size="sm"
            options={STATES.map((v) => ({ value: v, label: t(`filter.${v}`) }))}
            value={url.state}
            onChange={(state) => setUrl({ state }, { replace: true })}
          />
          {q.isPending ? (
            <Skeleton rows={4} />
          ) : q.isError ? (
            <ErrorState
              error={q.error}
              title={t('error', { reason: errorText(q.error) })}
              onRetry={() => void q.refetch()}
            />
          ) : shown.length === 0 ? (
            <p className={s.empty}>{t('empty')}</p>
          ) : (
            <div className={s.tableWrap}>
              <table className={s.table}>
                <thead>
                  <tr>
                    <th scope="col">{t('col.session')}</th>
                    <th scope="col">{t('col.state')}</th>
                    <th scope="col" className={s.num}>
                      {t('col.plans')}
                    </th>
                    <th scope="col" className={s.num}>
                      {t('col.changes')}
                    </th>
                    <th scope="col">{t('col.started')}</th>
                    <th scope="col">
                      <span className={s.sr}>{t('open')}</span>
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {shown.map((x) => (
                    <tr
                      key={x.sessionId}
                      aria-current={x.sessionId === url.session ? 'true' : undefined}
                    >
                      <td>
                        <ActorChip kind="agent" name={surfaceLabel(td, x.surface, x.clientLabel)} />
                        {x.mailTaint && (
                          <Chip tone="private" icon={<Icon name="lock" size={12} />}>
                            {t('detail.mail')}
                          </Chip>
                        )}
                      </td>
                      <td>
                        <StateChip t={t} state={x.state} />
                      </td>
                      <td className={s.num}>
                        {t('plans.open', { open: x.waiting, all: x.plans })}
                      </td>
                      <td className={s.num}>{x.applied || '—'}</td>
                      <td className={s.when}>
                        {x.startedAt ? fmt.dateTime(timestampDate(x.startedAt)) : ''}
                      </td>
                      <td className={s.action}>
                        {x.waiting > 0 ? (
                          <ButtonLink
                            size="sm"
                            variant="pri"
                            href={`/?session=${encodeURIComponent(x.sessionId)}`}
                          >
                            {t('decide')}
                          </ButtonLink>
                        ) : (
                          <Button size="sm" onPress={() => setUrl({ session: x.sessionId })}>
                            {t('open')}
                          </Button>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          <p className={s.info}>
            <Icon name="info" size={16} />
            {t('schedules')}
          </p>
        </div>
        {selected && <SessionDetail t={t} x={selected} onClose={() => setUrl({ session: '' })} />}
      </div>
    </>
  )
}

function StateChip({ t, state }: { t: T; state: string }) {
  const key = `state.${state}` as Key
  return (
    <StatusChip tone={TONE[state] ?? 'neutral'}>{key in messages.ru ? t(key) : state}</StatusChip>
  )
}

// The chosen task: who ran it, its marks, its plans (open first) and «Откатить всё».
function SessionDetail({ t, x, onClose }: { t: T; x: SessionActivity; onClose: () => void }) {
  const td = useT(decisionMessages)
  const { fmt } = useLocale()
  const acts = useDecisionActions()
  const [reverting, setReverting] = useState(false)
  const open = useRpcQuery(ActionsService.method.listDecisions, { sessionId: x.sessionId })
  const decided = useRpcQuery(ActionsService.method.listDecisions, {
    sessionId: x.sessionId,
    decided: true,
  })
  const plans = [...(open.data?.items ?? []), ...(decided.data?.items ?? [])]
  return (
    <aside className={s.detail} aria-label={surfaceLabel(td, x.surface, x.clientLabel)}>
      <header className={s.detailHead}>
        <h2 className={s.detailTitle}>{surfaceLabel(td, x.surface, x.clientLabel)}</h2>
        <StateChip t={t} state={x.state} />
        <IconButton
          label={t('detail.close')}
          icon={<Icon name="x" size={16} />}
          onPress={onClose}
        />
      </header>
      <dl className={s.facts}>
        <dt>{t('detail.when')}</dt>
        <dd>
          {x.startedAt ? fmt.dateTime(timestampDate(x.startedAt)) : ''}
          {x.lastActivityAt ? ` – ${fmt.time(timestampDate(x.lastActivityAt))}` : ''}
        </dd>
        <dt>{t('detail.calls')}</dt>
        <dd>{x.calls}</dd>
        {(x.mailTaint || x.readUntrusted) && (
          <>
            <dt>{t('detail.mark')}</dt>
            <dd className={s.marks}>
              {x.mailTaint && (
                <Chip tone="private" icon={<Icon name="lock" size={12} />}>
                  {t('detail.mail')}
                </Chip>
              )}
              {x.readUntrusted && <Chip tone="warn">{t('detail.untrusted')}</Chip>}
            </dd>
          </>
        )}
      </dl>
      <h3 className={s.detailSub}>{t('detail.changes')}</h3>
      {open.isPending || decided.isPending ? (
        <Skeleton rows={2} />
      ) : plans.length === 0 ? (
        <p className={s.empty}>{t('detail.none')}</p>
      ) : (
        <div className={s.plans}>
          {plans.map((d) => (
            <DecisionCard key={d.id} decision={d} />
          ))}
        </div>
      )}
      <footer className={s.detailFoot}>
        {x.applied > 0 && (
          <Button icon={<Icon name="undo" size={14} />} onPress={() => setReverting(true)}>
            {t('detail.revertAll')}
          </Button>
        )}
        {x.conversationId && (
          <ButtonLink
            variant="ghost"
            href={`${ASSIST_PATH}?session=${encodeURIComponent(x.conversationId)}`}
          >
            {t('detail.chat')}
          </ButtonLink>
        )}
        {x.waiting > 0 && (
          <ButtonLink
            variant="ghost"
            href={`${links.hub('home')}?session=${encodeURIComponent(x.sessionId)}`}
          >
            {t('decide')}
          </ButtonLink>
        )}
      </footer>
      {reverting && (
        <RevertDialog
          title={td('revertSession.title')}
          message={td('revertSession.message')}
          confirmLabel={td('revertSession.confirm')}
          onClose={() => setReverting(false)}
          onRevert={async () =>
            (await acts.revertSession.mutateAsync({ sessionId: x.sessionId })).report
          }
        />
      )}
    </aside>
  )
}
