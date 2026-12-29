import { useQuery as useRpcQuery } from '@connectrpc/connect-query'
import { useCallback, useEffect, useMemo, useState } from 'react'
import { useNavigate } from 'react-router'
import { useAgentChanges } from '../../app/agentRuns.tsx'
import { useDensity } from '../../app/density.tsx'
import { DECISION_PARAM, links } from '../../app/links.ts'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { DecisionCard } from '../../components/decisions/DecisionCard.tsx'
import { ActionsService, isBatchable } from '../../components/decisions/queries.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { ContextChip } from '../../ui/kit/ContextChip.tsx'
import { KbdHints } from '../../ui/kit/Kbd.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import s from './HomePage.module.css'
import { messages } from './i18n.ts'
import { AgentFeed } from './parts/AgentFeed.tsx'
import { QueueBulkBar } from './parts/QueueBulkBar.tsx'
import { StatePanel } from './parts/StatePanel.tsx'
import { useQueueKeys } from './parts/useQueueKeys.ts'
import { FILTERS, type Filter, type Item, matches } from './queries.ts'
import { useHomeQueue } from './useHomeQueue.ts'
import { DenseQueue } from './views/DenseQueue.tsx'
import { Queue } from './views/Queue.tsx'

const schema = {
  filter: param.oneOf(FILTERS, 'all'),
  session: param.string({ max: 36 }),
  [DECISION_PARAM]: param.string({ max: 36 }),
}

// Главная «Нужно решить» (AGENT-FIRST §5а, shell/shell-home.html, shell/queue-dense.html): the
// decisions the agents, rules and people prepared and what people have to do, by urgency; the
// cards (comfortable) or a table by task (compact); batch approval of C1/C2 only; J/K/X/⌘↵/E;
// «Состояние» and «Что сделали агенты» beside it.
export function HomePage() {
  const t = useT(messages)
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const navigate = useNavigate()
  const { density, setDensity } = useDensity()
  const [url, setUrl] = useUrlState(schema)
  const changes = useAgentChanges()
  const session = url.session
  // The queue the list shows; the heading counts the whole queue (without the «Сессия» filter),
  // the same set the hub tab and the sidebar badge count.
  const { items: all, queue } = useHomeQueue(session)
  const { total } = useHomeQueue()
  const items = all.filter((x) => matches(x, url.filter))
  const counts = Object.fromEntries(
    FILTERS.map((f) => [f, all.filter((x) => matches(x, f)).length]),
  ) as Record<Filter, number>

  // The batch selection: only what a batch approval takes, and only while it is visible.
  const [selected, setSelected] = useState<ReadonlySet<string>>(new Set())
  const visible = useMemo(
    () =>
      new Set(
        items.flatMap((x) =>
          x.kind === 'decision' && isBatchable(x.decision) ? [x.decision.id] : [],
        ),
      ),
    [items],
  )
  useEffect(() => {
    setSelected((sel) => {
      const next = new Set([...sel].filter((id) => visible.has(id)))
      return next.size === sel.size ? sel : next
    })
  }, [visible])
  const toggle = useCallback(
    (id: string) =>
      setSelected((sel) => {
        const next = new Set(sel)
        if (next.has(id)) next.delete(id)
        else if (visible.has(id)) next.add(id)
        return next
      }),
    [visible],
  )
  const selectMany = useCallback((ids: readonly string[], on: boolean) => {
    setSelected((sel) => {
      const next = new Set(sel)
      for (const id of ids) {
        if (on) next.add(id)
        else next.delete(id)
      }
      return next
    })
  }, [])

  const compact = density === 'compact'
  const order: readonly Item[] = compact ? items.filter((x) => x.kind === 'decision') : items
  const [accept, setAccept] = useState<readonly string[] | null>(null)
  const keys = useQueueKeys({
    order,
    selected,
    onToggle: toggle,
    onAccept: (ids) => setAccept(ids),
    onOpen: (id) => navigate(links.decision(id)),
    compact,
  })

  return (
    <div className={s.wrap}>
      <div className={s.page}>
        <div className={s.main}>
          <p className={s.date}>{fmt.date(new Date())}</p>
          <div className={s.titleRow}>
            <h1 className={s.title} data-testid="page-title">
              {t('page.title')}
              {total !== undefined && <span className={s.count}>{total}</span>}
            </h1>
            <SegmentedControl
              label={t('density.label')}
              size="sm"
              options={[
                { value: 'comfortable', label: t('density.comfortable') },
                { value: 'compact', label: t('density.compact') },
              ]}
              value={density}
              onChange={setDensity}
            />
          </div>
          <p className={s.sub}>{t('page.subtitle')}</p>
          {/* biome-ignore lint/a11y/useSemanticElements: a group of toggle buttons, not a form fieldset */}
          <div className={s.filters} role="group" aria-label={t('filter.label')}>
            {FILTERS.filter((f) => f !== 'questions' || counts.questions > 0).map((f) => (
              <button
                key={f}
                type="button"
                className={s.filter}
                aria-pressed={url.filter === f}
                onClick={() => setUrl({ filter: f }, { replace: true })}
              >
                {t(`filter.${f}`)}
                <span className={s.filterCount}>{counts[f]}</span>
              </button>
            ))}
            {session && (
              <ContextChip
                label={t('session.filter')}
                icon={<Icon name="filter" size={12} />}
                onRemove={() => setUrl({ session: '' })}
              />
            )}
          </div>
          {url.decision && (
            <Opened
              id={url.decision}
              highlighted={changes.decisions.has(url.decision)}
              onClose={() => setUrl({ decision: '' })}
            />
          )}
          {queue.isPending ? (
            <Skeleton rows={4} label={t('page.title')} />
          ) : queue.isError ? (
            <ErrorState
              error={queue.error}
              title={t('page.error', { reason: errorText(queue.error) })}
              onRetry={() => void queue.refetch()}
            />
          ) : items.length === 0 ? (
            <p className={s.empty}>{t('page.allClear')}</p>
          ) : compact ? (
            <DenseQueue
              items={items}
              selected={selected}
              onToggle={toggle}
              onSelectMany={selectMany}
              focusedKey={keys.focused}
              highlighted={changes.decisions}
            />
          ) : (
            <Queue
              items={items}
              selected={selected}
              onToggle={toggle}
              onSelectMany={selectMany}
              onAcceptMany={(ids) => setAccept(ids)}
              focusedKey={keys.focused}
              highlighted={changes.decisions}
              edit={keys.edit}
            />
          )}
          <QueueBulkBar
            decisions={(queue.data?.items ?? []).filter((d) => selected.has(d.id))}
            accept={accept}
            onAccepted={() => setAccept(null)}
            onAccept={() => setAccept([...selected])}
            onClear={() => setSelected(new Set())}
          />
          <p className={s.keys}>
            <KbdHints
              items={[
                { keys: ['J', 'K'], text: t('keys.move') },
                { keys: 'X', text: t('keys.select') },
                { keys: '⌘↵', text: t('keys.accept') },
                { keys: 'E', text: t('keys.edit') },
                { keys: '⌘J', text: t('keys.ask') },
              ]}
            />
          </p>
        </div>
        <aside className={s.side}>
          <StatePanel />
          <AgentFeed onSession={(id) => setUrl({ session: id, filter: 'all' })} />
        </aside>
      </div>
    </div>
  )
}

// A decision opened by a link (?decision=, the toast's «Посмотреть», a dense row's «Открыть»):
// first, open or decided, as its full card.
function Opened({
  id,
  highlighted,
  onClose,
}: {
  id: string
  highlighted: boolean
  onClose: () => void
}) {
  const t = useT(messages)
  const q = useRpcQuery(ActionsService.method.getDecision, { id }, { retry: false })
  return (
    <section className={s.opened} aria-label={t('opened')}>
      <header className={s.openedHead}>
        <span>{t('opened')}</span>
        <Button variant="ghost" size="sm" icon={<Icon name="x" size={14} />} onPress={onClose}>
          {t('session.clear')}
        </Button>
      </header>
      {q.isPending ? (
        <Skeleton rows={2} />
      ) : q.data?.decision ? (
        <DecisionCard decision={q.data.decision} highlighted={highlighted} />
      ) : (
        <p className={s.empty}>{t('opened.gone')}</p>
      )}
    </section>
  )
}
