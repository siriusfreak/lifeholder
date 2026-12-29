import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useInfiniteQuery } from '@connectrpc/connect-query'
import { useState } from 'react'
import { links } from '../../app/links.ts'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { RevertDialog } from '../../components/decisions/dialogs.tsx'
import { type DecisionKey, decisionMessages } from '../../components/decisions/i18n.ts'
import { decidedText, records, useDecisionLabels } from '../../components/decisions/labels.ts'
import {
  ACTOR_ORIGINS,
  ActionsService,
  type Actor,
  actorOf,
  type Decision,
  DecisionStatus,
  riskCode,
  useDecisionActions,
} from '../../components/decisions/queries.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon, type IconName } from '../../ui/icons.tsx'
import { Button, ButtonLink } from '../../ui/kit/Button.tsx'
import { ActorChip, Chip, RiskChip, StatusChip, type StatusTone } from '../../ui/kit/Chip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { AssistantHeader } from '../chat/parts/AssistantHeader.tsx'
import { messages } from './i18n.ts'
import s from './JournalPage.module.css'

const ACTORS = ['all', 'agent', 'rule', 'human'] as const
const PAGE = 20

const schema = {
  actor: param.oneOf(ACTORS, 'all'),
  untrusted: param.flag(),
  reverted: param.flag(),
}

const ICON: Readonly<Record<Actor, IconName>> = { agent: 'spark', rule: 'rule', human: 'user' }

const STATUS: Partial<Record<DecisionStatus, { key: DecisionKey; tone: StatusTone }>> = {
  [DecisionStatus.EXECUTED]: { key: 'status.executed', tone: 'ok' },
  [DecisionStatus.REVERTED]: { key: 'status.reverted', tone: 'neutral' },
  [DecisionStatus.REJECTED]: { key: 'status.rejected', tone: 'neutral' },
  [DecisionStatus.FAILED]: { key: 'status.failed', tone: 'danger' },
  [DecisionStatus.APPROVED]: { key: 'status.approved', tone: 'accent' },
  [DecisionStatus.SUPERSEDED]: { key: 'status.superseded', tone: 'neutral' },
}

function dayOf(d: Decision): string {
  const at = d.revertedAt ?? d.executedAt ?? d.decidedAt ?? d.createdAt
  if (!at) return ''
  const x = timestampDate(at)
  return `${x.getFullYear()}-${x.getMonth()}-${x.getDate()}`
}

// «Помощник → Журнал» (agents/agent-hub.html, owner decision fe-history_ui): everything agents,
// rules and people decided in the queue, newest first, by actor; each with who agreed and how,
// its basis, and «Откатить» with the report of what the revert set back and left alone.
export function JournalPage() {
  const t = useT(messages)
  const errorText = useDescribeError()
  const { fmt } = useLocale()
  const [url, setUrl] = useUrlState(schema)
  const q = useInfiniteQuery(
    ActionsService.method.listDecisions,
    {
      decided: true,
      pageSize: PAGE,
      pageToken: '',
      ...(url.actor === 'all' ? {} : { origins: [...ACTOR_ORIGINS[url.actor]] }),
      ...(url.reverted ? { statuses: [DecisionStatus.REVERTED] } : {}),
    },
    {
      pageParamKey: 'pageToken',
      getNextPageParam: (last) => last.page?.nextPageToken || undefined,
    },
  )
  const all = (q.data?.pages ?? []).flatMap((p) => p.items)
  const items = url.untrusted ? all.filter((d) => d.provenance?.readUntrusted) : all
  const today = new Date()
  const yesterday = new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1)
  const key = (x: Date) => `${x.getFullYear()}-${x.getMonth()}-${x.getDate()}`
  const days: { day: string; items: Decision[] }[] = []
  for (const d of items) {
    const day = dayOf(d)
    const last = days.at(-1)
    if (last && last.day === day) last.items.push(d)
    else days.push({ day, items: [d] })
  }
  const dayLabel = (day: string, d: Decision) => {
    if (day === key(today)) return t('journal.today')
    if (day === key(yesterday)) return t('journal.yesterday')
    const at = d.revertedAt ?? d.executedAt ?? d.decidedAt ?? d.createdAt
    return at ? fmt.date(timestampDate(at)) : ''
  }
  return (
    <>
      <AssistantHeader />
      <div className={s.filters}>
        <SegmentedControl
          label={t('journal.actor')}
          size="sm"
          options={ACTORS.map((v) => ({ value: v, label: t(`journal.${v}`) }))}
          value={url.actor}
          onChange={(actor) => setUrl({ actor }, { replace: true })}
        />
        <button
          type="button"
          className={s.toggle}
          aria-pressed={url.untrusted}
          onClick={() => setUrl({ untrusted: !url.untrusted }, { replace: true })}
        >
          {t('journal.untrusted')}
        </button>
        <button
          type="button"
          className={s.toggle}
          aria-pressed={url.reverted}
          onClick={() => setUrl({ reverted: !url.reverted }, { replace: true })}
        >
          {t('journal.reverted')}
        </button>
      </div>
      {q.isPending ? (
        <Skeleton rows={5} />
      ) : q.isError ? (
        <ErrorState
          error={q.error}
          title={t('error', { reason: errorText(q.error) })}
          onRetry={() => void q.refetch()}
        />
      ) : items.length === 0 ? (
        <p className={s.empty}>{t('journal.empty')}</p>
      ) : (
        days.map((g) => (
          <section
            key={g.day}
            className={s.day}
            aria-label={g.items[0] ? dayLabel(g.day, g.items[0]) : ''}
          >
            <h2 className={s.dayTitle}>{g.items[0] ? dayLabel(g.day, g.items[0]) : ''}</h2>
            <ul className={s.list}>
              {g.items.map((d) => (
                <Row key={d.id} d={d} />
              ))}
            </ul>
          </section>
        ))
      )}
      {q.hasNextPage && (
        <Button isDisabled={q.isFetchingNextPage} onPress={() => void q.fetchNextPage()}>
          {t('journal.more')}
        </Button>
      )}
    </>
  )
}

function Row({ d }: { d: Decision }) {
  const t = useT(messages)
  const td = useT(decisionMessages)
  const { fmt } = useLocale()
  const labels = useDecisionLabels()
  const acts = useDecisionActions()
  const [reverting, setReverting] = useState(false)
  const actor = actorOf(d)
  const status = STATUS[d.status]
  const risk = riskCode(d.riskClass)
  const at = d.revertedAt ?? d.executedAt ?? d.decidedAt
  const consent = labels.consent(d.consent)
  const who = decidedText(td, d, labels.spouse, consent)
  return (
    <li className={s.row} data-decision={d.id}>
      <span className={s.icon} data-actor={actor} aria-hidden="true">
        <Icon name={ICON[actor]} size={14} />
      </span>
      <span className={s.body}>
        <span className={s.line}>
          <b>{labels.title(d)}</b>
          {status && <StatusChip tone={status.tone}>{td(status.key)}</StatusChip>}
        </span>
        <span className={s.line}>
          <ActorChip
            kind={actor}
            name={labels.author(d)}
            {...(d.author?.isMe ? {} : { member: 'b' as const })}
          />
          <span className={s.muted}>
            {[who, at ? fmt.time(timestampDate(at)) : '', t('journal.records', { n: records(d) })]
              .filter(Boolean)
              .join(' · ')}
          </span>
        </span>
        <span className={s.line}>
          {d.provenance?.sources
            .filter((x) => `source.${x}` in decisionMessages.ru)
            .map((x) => (
              <Chip key={x} tone="warn">
                {td(`source.${x}` as DecisionKey)}
              </Chip>
            ))}
          {d.provenance?.privateSource && (
            <Chip tone="private" icon={<Icon name="lock" size={12} />}>
              {td('source.private')}
            </Chip>
          )}
          {risk && <RiskChip risk={risk} />}
        </span>
      </span>
      <span className={s.actions}>
        <ButtonLink size="sm" variant="ghost" href={links.decision(d.id)}>
          {t('open')}
        </ButtonLink>
        {d.can?.revert && (
          <Button
            size="sm"
            icon={<Icon name="undo" size={14} />}
            onPress={() => setReverting(true)}
          >
            {td('act.revert')}
          </Button>
        )}
      </span>
      {reverting && (
        <RevertDialog
          title={td('revert.title')}
          message={td('revert.message')}
          confirmLabel={td('revert.confirm')}
          decision={d}
          onClose={() => setReverting(false)}
          onRevert={async () => (await acts.revert.mutateAsync({ id: d.id })).report}
        />
      )}
    </li>
  )
}
