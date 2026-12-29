import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import type { Conflict, RevertResult } from '../../gen/lifeholder/history/v1/history_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { historyMessages } from './i18n.ts'
import { useColumnName, useRunLabel } from './names.ts'
import { at, HistoryService, reasonMessage, tableMessage } from './queries.ts'
import { RunCounts } from './RunCounts.tsx'
import { useActorName } from './useActorName.ts'

// RunReview shows what one run changed and what reverting it would do now (the server's dry run),
// then reverts on an explicit confirmation. Records changed since are listed, never overwritten.
export function RunReview({ runId, onClose }: { runId: string; onClose?: () => void }) {
  const t = useT(historyMessages)
  const { fmt } = useLocale()
  const qc = useQueryClient()
  const errorText = useDescribeError(historyMessages)
  const actorName = useActorName()
  const runLabel = useRunLabel()
  const [confirming, setConfirming] = useState(false)
  const [done, setDone] = useState<RevertResult | null>(null)
  const run = useQuery(HistoryService.method.getHistoryRun, { runId })
  const revert = useMutation(HistoryService.method.revertHistoryRun, {
    onSuccess: (r) => {
      setDone(r.revertResult ?? null)
      setConfirming(false)
      // The revert changed other modules' records (bookings, documents, tax items): refresh all.
      void qc.invalidateQueries()
    },
  })

  if (run.isPending) return <p className="muted small">{t('loading')}</p>
  if (run.isError)
    return (
      <div className="notice error" role="alert">
        {t('error', { reason: errorText(run.error) })}
      </div>
    )
  const { truncated, items, tooLarge } = run.data
  const r = run.data.run
  const preview = run.data.preview ?? { reverted: 0, conflicts: [], skipped: 0 }
  const who = r ? actorName(r.actorKind, r.actorId) : ''
  return (
    <div className="hist-run" data-testid="history-run">
      <h3 className="small hist-run-title">
        {t('run.title', { who, when: fmt.dateTime(at(r?.startedAt)) })}
      </h3>
      {r?.label && (
        <div className="muted small hist-label" title={r.label} data-testid="history-run-label">
          {runLabel(r.label)}
        </div>
      )}
      <div className="small">
        <RunCounts
          run={r ?? { rows: 0, updates: 0, inserts: 0, deletes: 0 }}
          testId="history-run-counts"
        />
      </div>
      {truncated && <div className="muted small">{t('run.truncated', { n: items.length })}</div>}
      {tooLarge ? (
        <p className="small" role="status" data-testid="history-run-too-large">
          {t('run.tooLarge')}
        </p>
      ) : done ? (
        <div className="notice" role="status" data-testid="history-run-done">
          {t('run.done', { n: done.reverted, c: done.conflicts.length })}
          <ConflictList conflicts={done.conflicts} />
        </div>
      ) : (
        <>
          <p className="small" data-testid="history-run-preview">
            {preview.reverted > 0
              ? t('run.preview', { n: preview.reverted })
              : t('run.previewNone')}
          </p>
          {preview.conflicts.length > 0 && (
            <div className="small">
              {t('run.conflicts', { n: preview.conflicts.length })}
              <ConflictList conflicts={preview.conflicts} />
            </div>
          )}
          {preview.skipped > 0 && (
            <p className="muted small">{t('run.skipped', { n: preview.skipped })}</p>
          )}
          {revert.isError && (
            <div className="notice error" role="alert">
              {errorText(revert.error)}
            </div>
          )}
          {confirming ? (
            <div data-testid="history-run-confirm">
              <p className="small">{t('run.confirm', { n: preview.reverted })}</p>
              <div className="hist-actions">
                <button
                  type="button"
                  className="btn pri"
                  disabled={revert.isPending}
                  data-testid="history-run-revert-confirm"
                  onClick={() => revert.mutate({ runId })}
                >
                  {revert.isPending ? t('run.reverting') : t('run.revert')}
                </button>
                <button type="button" className="btn" onClick={() => setConfirming(false)}>
                  {t('run.close')}
                </button>
              </div>
            </div>
          ) : (
            <div className="hist-actions">
              <button
                type="button"
                className="btn"
                disabled={preview.reverted === 0}
                data-testid="history-run-revert"
                onClick={() => setConfirming(true)}
              >
                {t('run.revert')}
              </button>
              {onClose && (
                <button type="button" className="btn ghost" onClick={onClose}>
                  {t('run.close')}
                </button>
              )}
            </div>
          )}
        </>
      )}
    </div>
  )
}

function ConflictList({ conflicts }: { conflicts: readonly Conflict[] }) {
  const t = useT(historyMessages)
  const column = useColumnName()
  if (conflicts.length === 0) return null
  return (
    <ul className="hist-conflicts" data-testid="history-run-conflicts">
      {conflicts.slice(0, 50).map((c) => (
        <li key={`${c.table}:${c.rowId}`}>
          {t(tableMessage(c.table))} · {t(reasonMessage(c.reason))}
          {c.columns.length > 0 && (
            <span className="muted"> ({c.columns.map(column).join(', ')})</span>
          )}
        </li>
      ))}
    </ul>
  )
}
