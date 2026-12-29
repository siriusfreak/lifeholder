import './history.css'
import { useQuery } from '@connectrpc/connect-query'
import { useId, useState } from 'react'
import { ActorKind, type Change, Op } from '../../gen/lifeholder/history/v1/history_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Drawer } from '../../ui/Drawer.tsx'
import { type FormatContext, type Formatted, formatValue, type ValueLabel } from './format.ts'
import { type HistoryKey, historyMessages } from './i18n.ts'
import { useColumnName } from './names.ts'
import {
  actorName as actorSlug,
  at,
  HistoryService,
  type HistoryTable,
  jsonValue,
  opName,
  tableOf,
} from './queries.ts'
import { RunReview } from './RunReview.tsx'
import { useActorName } from './useActorName.ts'

export interface HistoryDrawerProps {
  table: HistoryTable
  // The record; null keeps the drawer closed.
  id: string | null
  onClose: () => void
  // What the record is called on the page («REWE, 12.11.»); defaults to its type.
  what?: string
  returnFocusTo?: (() => HTMLElement | null) | undefined
  // The host module's names for its enum values (a document's status or type), so the drawer
  // shows «разобран» rather than «extracted». Shared enums (visibility) are named here already.
  valueLabel?: ValueLabel | undefined
}

// HistoryDrawer is the shared «История» of one record (§9.55). A module's detail view hooks it in
// with one line: <HistoryDrawer table="transactions" id={open ? tx.id : null} onClose={…} />.
export function HistoryDrawer({
  table,
  id,
  onClose,
  what,
  returnFocusTo,
  valueLabel,
}: HistoryDrawerProps) {
  const t = useT(historyMessages)
  const titleId = useId()
  return (
    <Drawer
      open={id !== null}
      onClose={onClose}
      labelledBy={titleId}
      testId="history-drawer"
      closeTestId="history-drawer-close"
      {...(returnFocusTo ? { returnFocusTo } : {})}
      header={
        <h2 id={titleId} className="drawer-title">
          {t('drawer.title', { what: what ?? t(`table.${table}` as HistoryKey) })}
        </h2>
      }
    >
      {id !== null && <HistoryList table={table} id={id} valueLabel={valueLabel} />}
    </Drawer>
  )
}

// HistoryList is the record's changes, newest first, with a run's review over them: the body of
// HistoryDrawer, and the «История» tab of a RecordDrawer (owner decision fe-history_ui).
export function HistoryList({
  table,
  id,
  valueLabel,
}: {
  table: HistoryTable
  id: string
  valueLabel?: ValueLabel | undefined
}) {
  const t = useT(historyMessages)
  const errorText = useDescribeError(historyMessages)
  const [run, setRun] = useState<string | null>(null)
  const q = useQuery(HistoryService.method.getRecordHistory, { table: tableOf(table), id })
  const changes = q.data?.items ?? []
  return (
    <>
      <p className="muted small">{t('drawer.lead')}</p>
      {run && <RunReview runId={run} onClose={() => setRun(null)} />}
      {q.isPending ? (
        <p className="muted small">{t('loading')}</p>
      ) : q.isError ? (
        <div className="notice error" role="alert">
          {t('error', { reason: errorText(q.error) })}
        </div>
      ) : changes.length === 0 ? (
        <p className="muted small" data-testid="history-empty">
          {t('empty')}
        </p>
      ) : (
        <ol className="hist-list">
          {changes.map((c) => (
            <ChangeItem key={String(c.id)} change={c} onRun={setRun} valueLabel={valueLabel} />
          ))}
        </ol>
      )}
    </>
  )
}

const SHARED_ENUMS: Readonly<Record<string, readonly string[]>> = {
  visibility: ['private', 'household'],
}

function ChangeItem({
  change: c,
  onRun,
  valueLabel,
}: {
  change: Change
  onRun: (run: string) => void
  valueLabel: ValueLabel | undefined
}) {
  const t = useT(historyMessages)
  const { fmt } = useLocale()
  const actorName = useActorName()
  const column = useColumnName()
  const label: ValueLabel = (col, v) => {
    const own = valueLabel?.(col, v)
    if (own !== undefined) return own
    return SHARED_ENUMS[col]?.includes(v) ? t(`${col}.${v}` as HistoryKey) : undefined
  }
  // Money columns are printed in the record's currency when this change carries it.
  const currency = c.fields.find((f) => f.column === 'currency')
  const ctx = (side: 'old' | 'new'): FormatContext => {
    const cur = jsonValue(currency?.[side])
    return {
      fmt,
      yes: t('yes'),
      no: t('no'),
      currency: typeof cur === 'string' && /^[A-Z]{3}$/.test(cur) ? cur : undefined,
      valueLabel: label,
    }
  }
  return (
    <li className="hist-item" data-testid="history-change" data-actor={actorSlug(c.actorKind)}>
      <div className="hist-head">
        <span className={`chip ${c.actorKind === ActorKind.USER ? 'teal' : 'gray'}`}>
          {actorName(c.actorKind, c.actorId)}
        </span>
        <span className="muted small">{fmt.dateTime(at(c.at))}</span>
        {c.op !== Op.UPDATE && (
          <span className="small">{t(`op.${opName(c.op)}` as HistoryKey)}</span>
        )}
      </div>
      {c.fields.length > 0 && (
        <dl className="hist-fields">
          {c.fields.map((f) => (
            <div key={f.column} className="hist-field" data-column={f.column}>
              <dt>{column(f.column)}</dt>
              <dd>
                <Value
                  className="hist-old"
                  f={formatValue(f.column, jsonValue(f.old), ctx('old'))}
                />
                <span aria-hidden="true"> → </span>
                <Value
                  className="hist-new"
                  f={formatValue(f.column, jsonValue(f.new), ctx('new'))}
                />
              </dd>
            </div>
          ))}
        </dl>
      )}
      {c.runId && c.op === Op.UPDATE && (
        <button
          type="button"
          className="btn ghost sm"
          data-testid="history-open-run"
          onClick={() => c.runId && onRun(c.runId)}
        >
          {t('run.show')}
        </button>
      )}
    </li>
  )
}

function Value({ className, f }: { className: string; f: Formatted }) {
  return (
    <span className={className} {...(f.title ? { title: f.title } : {})}>
      {f.text}
    </span>
  )
}
