import './history.css'
import { useQuery } from '@connectrpc/connect-query'
import { useId, useState } from 'react'
import { ActorKind, type RunSummary } from '../../gen/lifeholder/history/v1/history_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { historyMessages } from './i18n.ts'
import {
  ACTOR_KINDS,
  actorMessage,
  actorName as actorSlug,
  at,
  HistoryService,
  tableMessage,
} from './queries.ts'
import { RunCounts } from './RunCounts.tsx'
import { RunReview } from './RunReview.tsx'
import { useActorName } from './useActorName.ts'

// HistoryCard lists the recent runs the caller sees (Settings), each revertable (§9.55).
export function HistoryCard() {
  const t = useT(historyMessages)
  const titleId = useId()
  const errorText = useDescribeError(historyMessages)
  const [actor, setActor] = useState<ActorKind | undefined>(undefined)
  const q = useQuery(HistoryService.method.listHistoryRuns, {
    days: 30,
    ...(actor !== undefined ? { actor } : {}),
  })
  const runs = q.data?.items ?? []
  return (
    <section className="card" aria-labelledby={titleId} data-testid="history-card">
      <h2 id={titleId}>{t('title')}</h2>
      <p className="muted small">{t('card.lead')}</p>
      <fieldset className="hist-filter">
        <legend className="visually-hidden">{t('title')}</legend>
        <button
          type="button"
          className={`chip ${actor === undefined ? 'blue' : 'gray'}`}
          aria-pressed={actor === undefined}
          onClick={() => setActor(undefined)}
        >
          {t('card.all')}
        </button>
        {ACTOR_KINDS.filter((k) => k !== ActorKind.SYSTEM).map((k) => (
          <button
            key={k}
            type="button"
            className={`chip ${actor === k ? 'blue' : 'gray'}`}
            aria-pressed={actor === k}
            data-testid={`history-filter-${actorSlug(k)}`}
            onClick={() => setActor(k)}
          >
            {t(actorMessage(k))}
          </button>
        ))}
      </fieldset>
      {q.isPending ? (
        <p className="muted small">{t('loading')}</p>
      ) : q.isError ? (
        <div className="notice error" role="alert">
          {t('error', { reason: errorText(q.error) })}
        </div>
      ) : runs.length === 0 ? (
        <p className="muted small" data-testid="history-runs-empty">
          {t('card.empty')}
        </p>
      ) : (
        <ul className="hist-runs">
          {runs.map((r) => (
            <RunRow key={r.runId} run={r} />
          ))}
        </ul>
      )}
    </section>
  )
}

function RunRow({ run: r }: { run: RunSummary }) {
  const t = useT(historyMessages)
  const { fmt } = useLocale()
  const actorName = useActorName()
  const [open, setOpen] = useState(false)
  const tables = r.tables.map((x) => t(tableMessage(x))).join(', ')
  return (
    <li className="hist-run-row" data-testid="history-run-row">
      <div className="hist-head hist-run-head">
        <span>
          <span className={`chip ${r.actorKind === ActorKind.USER ? 'teal' : 'gray'}`}>
            {actorName(r.actorKind, r.actorId)}
          </span>
        </span>
        <span className="muted small">{fmt.dateTime(at(r.endedAt))}</span>
        <RunCounts run={r} className="small" />
        <button
          type="button"
          className="btn ghost sm"
          aria-expanded={open}
          data-testid="history-run-toggle"
          onClick={() => setOpen((o) => !o)}
        >
          {open ? t('card.hide') : t('card.details')}
        </button>
      </div>
      <div className="muted small">{t('card.tables', { tables })}</div>
      {open && <RunReview runId={r.runId} />}
    </li>
  )
}
