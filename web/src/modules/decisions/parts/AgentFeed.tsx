import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useQuery as useRpcQuery } from '@connectrpc/connect-query'
import { useState } from 'react'
import { listScope } from '../../../api/listScope.ts'
import { links } from '../../../app/links.ts'
import { useScope } from '../../../app/scope.tsx'
import { RevertDialog } from '../../../components/decisions/dialogs.tsx'
import { decisionMessages } from '../../../components/decisions/i18n.ts'
import { surfaceLabel, useDecisionLabels } from '../../../components/decisions/labels.ts'
import { HomeService, useDecisionActions } from '../../../components/decisions/queries.ts'
import {
  BriefPart,
  ChangeEvent,
  type SessionActivity,
  Surface,
} from '../../../gen/lifeholder/home/v1/home_pb.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../../i18n/messages.ts'
import { Icon, type IconName } from '../../../ui/icons.tsx'
import { Button, ButtonLink } from '../../../ui/kit/Button.tsx'
import { Chip, StatusChip, type StatusTone } from '../../../ui/kit/Chip.tsx'
import { messages } from '../i18n.ts'
import s from './AgentFeed.module.css'

type Key = MessageKey<typeof messages>

const STATE_TONE: Readonly<Record<string, StatusTone>> = {
  active: 'accent',
  waiting_for_human: 'accent',
  done: 'ok',
  error: 'danger',
  cancelled: 'neutral',
}

const SURFACE_ICON: Readonly<Record<number, IconName>> = {
  [Surface.SCHEDULE]: 'clock',
  [Surface.RULE]: 'rule',
}

// «Что сделали агенты» (AGENT-FIRST §5б, shell/shell-home.html): the caller's agent sessions of the
// last day — state, surface, what their plans did — with «Решить» for what waits, «Откатить всё»
// with the revert report, the reverts of the day, and one template line for the spouse's agents
// (never their sessions).
export function AgentFeed({ onSession }: { onSession: (id: string) => void }) {
  const t = useT(messages)
  const td = useT(decisionMessages)
  const { fmt } = useLocale()
  const { scope } = useScope()
  const labels = useDecisionLabels()
  // Only the activity: the figures' parts are StatePanel's (and slower).
  const brief = useRpcQuery(HomeService.method.getBrief, {
    scope: listScope[scope],
    parts: [BriefPart.ACTIVITY],
  })
  // The three latest reverts of the day, asked for as such: the feed's first page is its oldest.
  const feed = useRpcQuery(HomeService.method.listChangesSince, {
    pageSize: 3,
    newestFirst: true,
    events: [ChangeEvent.REVERTED],
  })
  const acts = useDecisionActions()
  const [reverting, setReverting] = useState<string | null>(null)
  const sessions = brief.data?.agentActivity ?? []
  const reverts = (feed.data?.items ?? []).filter((c) => c.event === ChangeEvent.REVERTED)
  const spouse = brief.data?.spouseSharedChanges ?? 0
  const updated = brief.dataUpdatedAt ? fmt.time(new Date(brief.dataUpdatedAt)) : ''
  return (
    <section className={s.feed} aria-labelledby="home-feed-title">
      <header className={s.head}>
        <h2 id="home-feed-title" className={s.title}>
          {t('feed.title')}
        </h2>
        <span className={s.muted}>{t('feed.window')}</span>
      </header>
      {sessions.length === 0 && reverts.length === 0 && spouse === 0 && (
        <p className={s.empty}>{t('feed.empty')}</p>
      )}
      <ul className={s.list}>
        {sessions.map((x) => (
          <SessionRow
            key={x.sessionId}
            x={x}
            label={surfaceLabel(td, x.surface, x.clientLabel)}
            onDecide={() => onSession(x.sessionId)}
            onRevert={() => setReverting(x.sessionId)}
          />
        ))}
        {reverts.map((c) => (
          <li key={`${c.decisionId}:${c.event}`} className={s.item}>
            <span className={s.icon} aria-hidden="true">
              <Icon name="undo" size={14} />
            </span>
            <span className={s.body}>
              <b>{labels.title({ kind: c.kind, diffRecords: c.records, diff: [] })}</b>
              <span className={s.muted}>
                {[
                  c.revertedByMe
                    ? td('reverted.byMe')
                    : td('reverted.byOther', { name: labels.spouse }),
                  c.at ? fmt.time(timestampDate(c.at)) : '',
                ]
                  .filter(Boolean)
                  .join(' · ')}
              </span>
              <span className={s.counts}>
                <Chip tone="ok" icon={<Icon name="check" size={12} />}>
                  {c.reverted}
                </Chip>
                {c.skipped > 0 && (
                  <Chip tone="warn" icon={<Icon name="alert" size={12} />}>
                    {c.skipped}
                  </Chip>
                )}
              </span>
            </span>
            <ButtonLink size="sm" variant="ghost" href={links.decision(c.decisionId)}>
              {t('feed.open')}
            </ButtonLink>
          </li>
        ))}
        {spouse > 0 && (
          <li className={s.item}>
            <span className={s.icon} aria-hidden="true">
              <Icon name="users" size={14} />
            </span>
            <span className={s.body}>
              {labels.spouse
                ? t('feed.spouse', { name: labels.spouse, n: spouse })
                : t('feed.spouseAlone', { n: spouse })}
            </span>
          </li>
        )}
      </ul>
      <footer className={s.foot}>
        <ButtonLink size="sm" variant="link" href={links.hub('assistant', { tab: 'journal' })}>
          {t('feed.journal')}
        </ButtonLink>
        {updated && <span className={s.muted}>{t('feed.updated', { time: updated })}</span>}
      </footer>
      {reverting && (
        <RevertDialog
          title={td('revertSession.title')}
          message={td('revertSession.message')}
          confirmLabel={td('revertSession.confirm')}
          onClose={() => setReverting(null)}
          onRevert={async () =>
            (await acts.revertSession.mutateAsync({ sessionId: reverting })).report
          }
        />
      )}
    </section>
  )
}

function SessionRow({
  x,
  label,
  onDecide,
  onRevert,
}: {
  x: SessionActivity
  label: string
  onDecide: () => void
  onRevert: () => void
}) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const started = x.startedAt ? fmt.time(timestampDate(x.startedAt)) : ''
  const stateKey = `feed.state.${x.state}` as Key
  return (
    <li className={s.item}>
      <span className={s.icon} data-agent="" aria-hidden="true">
        <Icon name={SURFACE_ICON[x.surface] ?? 'spark'} size={14} />
      </span>
      <span className={s.body}>
        <span className={s.line}>
          <b>{label}</b>
          {stateKey in messages.ru && (
            <StatusChip tone={STATE_TONE[x.state] ?? 'neutral'}>{t(stateKey)}</StatusChip>
          )}
          {x.mailTaint && (
            <Chip tone="private" icon={<Icon name="lock" size={12} />}>
              {t('feed.readMail')}
            </Chip>
          )}
        </span>
        <span className={s.muted}>
          {[
            started,
            t('feed.counts', { plans: x.plans, waiting: x.waiting, applied: x.applied }),
            x.reverted > 0 ? t('feed.reverted', { n: x.reverted }) : '',
            x.failed > 0 ? t('feed.failed', { n: x.failed }) : '',
          ]
            .filter(Boolean)
            .join(' · ')}
        </span>
      </span>
      <span className={s.actions}>
        {x.waiting > 0 && (
          <Button size="sm" variant="pri" onPress={onDecide}>
            {t('feed.decide')}
          </Button>
        )}
        {x.applied > 0 && (
          <Button
            size="sm"
            variant="ghost"
            icon={<Icon name="undo" size={14} />}
            onPress={onRevert}
          >
            {t('feed.revert')}
          </Button>
        )}
      </span>
    </li>
  )
}
