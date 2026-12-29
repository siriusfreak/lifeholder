import './SideCards.css'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useRef } from 'react'
import { Link } from 'react-router'
import { listScope } from '../../api/listScope.ts'
import {
  Broker,
  type GetInvestSummaryResponse,
  type IbkrConnection,
} from '../../gen/lifeholder/invest/v1/invest_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { ACCEPT, importErrorText, useBrokerUpload } from './ImportView.tsx'
import { messages } from './i18n.ts'
import {
  amt,
  connectionName,
  InvestService,
  ibkrStatusName,
  importStatusName,
  useInvalidateInvest,
} from './queries.ts'

// A Trade Republic export older than this is shown as stale.
const STALE_DAYS = 30

// "Источники" card: the IBKR Flex connection and the Trade Republic file import.
export function SourcesCard({ onImport }: { onImport: () => void }) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const errorText = useDescribeError(messages)
  const invalidate = useInvalidateInvest()
  const inputRef = useRef<HTMLInputElement>(null)
  const ibkr = useQuery(InvestService.method.getIbkrConnections, {})
  const accounts = useQuery(InvestService.method.listBrokerAccounts, { scope: listScope.mine })
  const upload = useBrokerUpload()
  const sync = useMutation(InvestService.method.syncIbkr, { onSettled: () => invalidate() })
  const backfill = useMutation(InvestService.method.backfillIbkr, {
    onSettled: () => invalidate(),
  })

  const c = ibkr.data
  const conns = c?.connections ?? []
  const ibkrOk = c?.connected && ibkrStatusName(c.status) === 'active' && !c.errorCode
  let ibkrState = t('sources.ibkrOff')
  if (c?.connected) {
    if (ibkrStatusName(c.status) === 'needs_token') ibkrState = t('sources.ibkrToken')
    else if (c.errorCode) ibkrState = importErrorText(t, c.errorCode)
    else
      ibkrState = c.lastSyncAt
        ? t('sources.ibkrAuto', { time: fmt.time(timestampDate(c.lastSyncAt)) })
        : t('sources.ibkrSchedule', { time: c.schedule })
  }
  const tr = accounts.data?.items.find((a) => a.broker === Broker.TRADE_REPUBLIC)
  const trLast = tr?.lastImportAt ? timestampDate(tr.lastImportAt) : null
  const trStale = !trLast || Date.now() - trLast.getTime() > STALE_DAYS * 86_400_000
  const trState = trLast
    ? `${fmt.date(trLast)}${trStale ? ` · ${t('sources.trStale')}` : ''}`
    : t('sources.trNever')

  return (
    <section className="card" aria-labelledby="inv-sources" data-testid="invest-sources">
      <h2 id="inv-sources">{t('sources.title')}</h2>
      <div className="row" data-testid="source-ibkr">
        <span className={`dot ${ibkrOk ? 'ok' : 'warn'}`} aria-hidden="true" />
        <span className="grow">
          Interactive Brokers · Flex Query
          {conns.length > 1 && (
            <span className="muted xsmall" data-testid="source-ibkr-count">
              {' '}
              · {t('sources.connections', { n: conns.length })}
            </span>
          )}
        </span>
        <span className="muted small">{ibkr.isPending ? '…' : ibkrState}</span>
      </div>
      {conns.map((conn) => (
        <IBKRDiagnostics key={conn.id} c={conn} named={conns.length > 1} />
      ))}
      <div className="row" data-testid="source-tr">
        <span className={`dot ${trStale ? 'warn' : 'ok'}`} aria-hidden="true" />
        <span className="grow">Trade Republic · CSV</span>
        <span className="muted small">{trState}</span>
      </div>
      <input
        ref={inputRef}
        type="file"
        accept={ACCEPT}
        className="visually-hidden"
        tabIndex={-1}
        aria-label={t('import.input')}
        data-testid="sources-tr-input"
        onChange={(e) => {
          const file = e.target.files?.[0]
          if (file) upload.mutate({ file, accountId: tr?.id })
          e.target.value = ''
        }}
      />
      <div className="row isc-sources">
        <button
          type="button"
          className="btn pri"
          disabled={upload.isPending}
          data-testid="sources-upload"
          onClick={() => inputRef.current?.click()}
        >
          {upload.isPending ? t('import.uploading') : t('sources.uploadTR')}
        </button>
        {c?.connected && (
          <button
            type="button"
            className="btn"
            disabled={sync.isPending}
            data-testid="sources-sync"
            onClick={() => sync.mutate({})}
          >
            {sync.isPending ? t('sources.syncing') : t('sources.syncIBKR')}
          </button>
        )}
        {c?.connected && (
          <button
            type="button"
            className="btn ghost"
            title={t('sources.backfillHint')}
            disabled={backfill.isPending}
            data-testid="sources-backfill"
            onClick={() => backfill.mutate({})}
          >
            {backfill.isPending ? t('sources.syncing') : t('sources.backfill')}
          </button>
        )}
        {c && !c.connected && (
          <Link className="btn" to="/settings" data-testid="sources-connect">
            {t('sources.connectIBKR')}
          </Link>
        )}
        <button type="button" className="btn ghost" onClick={onImport}>
          {t('sources.history')}
        </button>
      </div>
      {upload.isSuccess && (
        <div className="notice" role="status" data-testid="sources-upload-done">
          {importStatusName(upload.data.status) === 'done'
            ? t('import.done', { added: upload.data.added, duplicates: upload.data.duplicates })
            : t('import.queued')}
        </div>
      )}
      {sync.isSuccess && (
        <div className="notice" role="status" data-testid="sources-sync-queued">
          {t('sources.syncQueued')}
        </div>
      )}
      {backfill.isSuccess && (
        <div className="notice" role="status" data-testid="sources-backfill-queued">
          {t('sources.backfillQueued')}
        </div>
      )}
      {(upload.isError || sync.isError || backfill.isError) && (
        <div className="notice error" role="alert" data-testid="sources-error">
          {errorText(upload.error ?? sync.error ?? backfill.error)}
        </div>
      )}
    </section>
  )
}

// What the last IBKR sync of a connection received: the covered dates, the statement and row
// counts (per IBKR account when its query covers several), and why nothing was imported.
function IBKRDiagnostics({ c, named }: { c: IbkrConnection; named: boolean }) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const run = c.lastRun
  const d = run?.details
  const lines: { key: string; text: string; cls?: string }[] = []
  if (named) lines.push({ key: 'name', text: connectionName(c), cls: 'strong' })
  lines.push({
    key: 'covered',
    text:
      c.coveredFrom && c.coveredTo
        ? t('sources.covered', { from: fmt.date(c.coveredFrom), to: fmt.date(c.coveredTo) })
        : t('sources.notCovered'),
  })
  const status = run ? importStatusName(run.status) : undefined
  if (status === 'queued') lines.push({ key: 'state', text: t('sources.queued') })
  else if (status === 'running') lines.push({ key: 'state', text: t('sources.running') })
  if (run && d && (status === 'done' || status === 'failed')) {
    lines.push({
      key: 'run',
      text: t('sources.lastRun', {
        when: fmt.dateTime(
          timestampDate((run.finishedAt ?? run.createdAt) as NonNullable<typeof run.createdAt>),
        ),
        statements: d.statements,
        from: d.from ? fmt.date(d.from) : '—',
        to: d.to ? fmt.date(d.to) : '—',
      }),
    })
    lines.push({
      key: 'counts',
      text: t('sources.lastRunCounts', {
        trades: d.trades?.read ?? 0,
        cash: d.cash?.read ?? 0,
        corporate: d.corporate?.read ?? 0,
        positions: d.positions,
        added: run.added,
        duplicates: run.duplicates,
        skipped: run.skipped,
      }),
    })
    const accounts = d.accounts
    if (accounts.length > 1) {
      for (const a of accounts) {
        lines.push({
          key: `acct-${a.accountRef}`,
          text: t('sources.accountRun', {
            ref: a.accountRef,
            statements: a.statements,
            from: a.from ? fmt.date(a.from) : '—',
            to: a.to ? fmt.date(a.to) : '—',
            trades: a.trades?.read ?? 0,
            cash: a.cash?.read ?? 0,
            corporate: a.corporate?.read ?? 0,
            positions: a.positions,
            reconciled: a.reconciled,
          }),
        })
      }
    }
    if (d.reconciled > 0)
      lines.push({ key: 'recon', text: t('sources.reconciled', { n: d.reconciled }) })
    if (d.notice === 'no_activity') lines.push({ key: 'notice', text: t('sources.noActivity') })
    if (d.notice === 'positions_unchecked')
      lines.push({ key: 'notice', text: t('sources.positionsUnchecked') })
  }
  if (d?.notice === 'new_account' && status !== 'done')
    lines.push({ key: 'notice', text: t('sources.newAccount') })
  if (run?.errorCode)
    lines.push({ key: 'error', text: importErrorText(t, run.errorCode), cls: 'error-text' })
  return (
    <div className="muted xsmall isc-source-details" data-testid="source-ibkr-details">
      {lines.map((l) => (
        <div
          key={l.key}
          className={l.cls === 'strong' ? 'isc-strong' : l.cls}
          data-testid={`source-ibkr-${l.key}`}
        >
          {l.text}
        </div>
      ))}
    </div>
  )
}

// "Налоговые заметки" card: what the module computes for the tax return and what needs action.
export function TaxNotesCard({ summary }: { summary: GetInvestSummaryResponse | undefined }) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const notes: string[] = []
  if (summary) {
    if (summary.foreignFunds > 0)
      notes.push(t('notes.vp', { year: summary.year, n: summary.foreignFunds }))
    for (const l of summary.stockLosses) {
      notes.push(t('notes.loss', { label: l.label, amount: fmt.money(amt(l.amount)) }))
    }
    const missing = summary.warnings.filter((w) => w.startsWith('missing_price:')).length
    if (missing > 0) notes.push(t('notes.prices', { n: missing }))
    const unclassified = summary.warnings.filter((w) => w.startsWith('unclassified_fund:')).length
    if (unclassified > 0) notes.push(t('notes.classify', { n: unclassified }))
  }
  return (
    <section className="card" aria-labelledby="inv-notes" data-testid="invest-tax-notes">
      <h2 id="inv-notes">{t('notes.title')}</h2>
      {notes.length === 0 ? (
        <p className="muted small isc-notes-empty">{t('notes.none')}</p>
      ) : (
        notes.map((n) => (
          <p key={n} className="muted small isc-note">
            {n}
          </p>
        ))
      )}
      <Link className="btn isc-tax-link" to="/tax">
        {t('notes.openTax')}
      </Link>
    </section>
  )
}
