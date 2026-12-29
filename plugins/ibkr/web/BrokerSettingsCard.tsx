import './BrokerSettingsCard.css'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useMutation as useTanMutation } from '@tanstack/react-query'
import { type FormEvent, useId, useState } from 'react'
import { Link } from 'react-router'
import { useRpcClient } from '../../api/rpcClient.ts'
import type { IbkrConnection } from '../../gen/lifeholder/invest/v1/invest_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import {
  connectionName,
  InvestService,
  ibkrStatusName,
  importErrorText,
  messages,
  useInvalidateInvest,
} from '../../modules/invest/pluginApi.ts'
import { ConnectionIssue, SourceHealthLink } from '../../modules/syshealth/pluginApi.ts'

// Broker connections for Settings (Settings.dc.html, "Мои подключения"): every IBKR login (Flex
// token + query id; the token is sent once, stored sealed and never shown again) with its accounts,
// state and coverage, and how Trade Republic files get in. Connections are personal: the partner
// never sees them, nor how many there are.
export function BrokerSettingsCard() {
  const t = useT(messages)
  const errorText = useDescribeError(messages)
  const ibkr = useQuery(InvestService.method.getIbkrConnections, {})
  const [adding, setAdding] = useState(false)
  const conns = ibkr.data?.connections ?? []
  const schedule = ibkr.data?.schedule ?? ''

  return (
    <section className="card" aria-labelledby="settings-brokers" data-testid="settings-brokers">
      <h2 id="settings-brokers">{t('settings.title')}</h2>
      <div className="muted small">{t('settings.private')}</div>
      <div data-testid="settings-ibkr">
        {ibkr.isPending ? (
          <div className="muted small">…</div>
        ) : ibkr.isError ? (
          <div className="notice error" role="alert">
            {errorText(ibkr.error)}
          </div>
        ) : conns.length === 0 ? (
          <div className="row bsc-broker">
            <span className="bsc-logo" aria-hidden="true">
              IB
            </span>
            <span className="grow bsc-broker-text">
              <b>{t('settings.ibkrTitle')}</b>
              <span className="muted small bsc-detail">{t('settings.ibkrOff')}</span>
            </span>
            <span className="chip gray" data-testid="settings-ibkr-state">
              {t('settings.chipOff')}
            </span>
          </div>
        ) : (
          conns.map((c) => <ConnectionRow key={c.id} c={c} schedule={schedule} />)
        )}
        {adding ? (
          <IBKRForm conn={null} onDone={() => setAdding(false)} />
        ) : (
          ibkr.isSuccess && (
            <div className="row bsc-broker-actions">
              <button
                type="button"
                className={conns.length === 0 ? 'btn pri' : 'btn'}
                data-testid="settings-ibkr-add"
                onClick={() => setAdding(true)}
              >
                {conns.length === 0 ? t('settings.connect') : t('settings.addAnother')}
              </button>
            </div>
          )
        )}
        <details className="muted small bsc-hint" data-testid="settings-ibkr-hint">
          <summary>{t('settings.multiTitle')}</summary>
          <p className="bsc-hint-text">{t('settings.multiHint')}</p>
        </details>
      </div>
      <div className="row bsc-broker" data-testid="settings-tr">
        <span className="bsc-logo" aria-hidden="true">
          TR
        </span>
        <span className="grow bsc-broker-text">
          <b>Trade Republic</b>
          <span className="muted small bsc-detail">{t('settings.trInfo')}</span>
        </span>
        <span className="chip gray">{t('settings.chipFiles')}</span>
        <Link className="btn" to="/invest?view=import">
          {t('settings.upload')}
        </Link>
      </div>
    </section>
  )
}

function ConnectionRow({ c, schedule }: { c: IbkrConnection; schedule: string }) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const errorText = useDescribeError(messages)
  const invalidate = useInvalidateInvest()
  const [editing, setEditing] = useState(false)
  const [confirming, setConfirming] = useState(false)
  const settled = { onSettled: () => invalidate() }
  const remove = useMutation(InvestService.method.deleteIbkrConnection, settled)
  const sync = useMutation(InvestService.method.syncIbkrConnection, settled)
  const backfill = useMutation(InvestService.method.backfillIbkrConnection, settled)

  const parts = [t('settings.query', { query: c.queryId })]
  parts.push(
    c.accounts.length > 0
      ? t('settings.accounts', {
          list: c.accounts.map((a) => a.label || `IBKR ${a.accountRef}`).join(', '),
        })
      : t('settings.noAccounts'),
  )
  if (c.coveredFrom && c.coveredTo)
    parts.push(t('settings.covered', { from: fmt.date(c.coveredFrom), to: fmt.date(c.coveredTo) }))
  const chip =
    ibkrStatusName(c.status) === 'needs_token'
      ? { cls: 'amber', text: t('settings.chipToken') }
      : c.errorCode
        ? { cls: 'amber', text: importErrorText(t, c.errorCode) }
        : { cls: 'teal', text: t('settings.chipDaily', { time: schedule }) }
  const error = remove.error ?? sync.error ?? backfill.error

  return (
    <div data-testid="settings-ibkr-conn" data-id={c.id}>
      <div className="row bsc-broker">
        <span className="bsc-logo" aria-hidden="true">
          IB
        </span>
        <span className="grow bsc-broker-text">
          <b data-testid="settings-ibkr-name">{connectionName(c)}</b>
          <span className="muted small bsc-detail" data-testid="settings-ibkr-detail">
            {parts.join(' · ')}
          </span>
          {/* The last error is the chip beside it; the line says only a connection never synced. */}
          <ConnectionIssue synced={!!c.lastSyncAt || !!c.errorCode} testId="settings-ibkr-issue" />
          <SourceHealthLink source="ibkr" />
        </span>
        <span className={`chip ${chip.cls}`} data-testid="settings-ibkr-state">
          {chip.text}
        </span>
      </div>
      <div className="row bsc-actions bsc-actions-flush">
        <button
          type="button"
          className="btn"
          disabled={sync.isPending}
          data-testid="settings-ibkr-sync"
          onClick={() => sync.mutate({ id: c.id })}
        >
          {t('settings.sync')}
        </button>
        <button
          type="button"
          className="btn ghost"
          title={t('sources.backfillHint')}
          disabled={backfill.isPending}
          data-testid="settings-ibkr-backfill"
          onClick={() => backfill.mutate({ id: c.id })}
        >
          {t('settings.backfill')}
        </button>
        <button
          type="button"
          className="btn ghost"
          aria-expanded={editing}
          data-testid="settings-ibkr-edit"
          onClick={() => setEditing((v) => !v)}
        >
          {t('settings.change')}
        </button>
        {confirming ? (
          <>
            <button
              type="button"
              className="btn"
              disabled={remove.isPending}
              data-testid="settings-ibkr-remove-confirm"
              onClick={() => remove.mutate({ id: c.id })}
            >
              {t('settings.confirmRemove')}
            </button>
            <button type="button" className="btn ghost" onClick={() => setConfirming(false)}>
              {t('settings.cancel')}
            </button>
          </>
        ) : (
          <button
            type="button"
            className="btn ghost"
            data-testid="settings-ibkr-remove"
            onClick={() => setConfirming(true)}
          >
            {t('settings.remove')}
          </button>
        )}
      </div>
      {editing && <IBKRForm conn={c} onDone={() => setEditing(false)} />}
      {sync.isSuccess && (
        <div className="notice" role="status" data-testid="settings-ibkr-sync-queued">
          {t('settings.syncQueued')}
        </div>
      )}
      {backfill.isSuccess && (
        <div className="notice" role="status" data-testid="settings-ibkr-backfill-queued">
          {t('settings.backfillQueued')}
        </div>
      )}
      {error && (
        <div className="notice error" role="alert">
          {errorText(error)}
        </div>
      )}
    </div>
  )
}

// Adds a connection (conn null) or changes one: a new token is optional when editing.
function IBKRForm({ conn, onDone }: { conn: IbkrConnection | null; onDone: () => void }) {
  const t = useT(messages)
  const client = useRpcClient(InvestService)
  const errorText = useDescribeError(messages)
  const invalidate = useInvalidateInvest()
  const labelId = useId()
  const tokenId = useId()
  const queryId = useId()
  const [label, setLabel] = useState(conn?.label ?? '')
  const [token, setToken] = useState('')
  const [query, setQuery] = useState(conn?.queryId ?? '')
  const save = useTanMutation({
    mutationFn: async () => {
      if (conn === null) {
        await client.addIbkrConnection({
          ...(label.trim() ? { label: label.trim() } : {}),
          token: token.trim(),
          queryId: query.trim(),
        })
        return
      }
      await client.updateIbkrConnection({
        id: conn.id,
        ...(label.trim() !== conn.label ? { label: label.trim() } : {}),
        ...(token.trim() ? { token: token.trim() } : {}),
        ...(query.trim() !== conn.queryId ? { queryId: query.trim() } : {}),
      })
    },
    onSuccess: () => {
      setToken('')
      onDone()
    },
    onSettled: () => invalidate(),
  })
  const tokenOk =
    /^[A-Za-z0-9]{10,64}$/.test(token.trim()) || (conn !== null && token.trim() === '')
  const queryOk = /^[0-9]{1,20}$/.test(query.trim())
  const labelOk = label.trim().length <= 80
  const valid = tokenOk && queryOk && labelOk
  function submit(e: FormEvent) {
    e.preventDefault()
    if (valid) save.mutate()
  }
  return (
    <form className="stack bsc-form" onSubmit={submit} data-testid="settings-ibkr-form">
      <p className="muted small bsc-howto">{t('settings.howto')}</p>
      <label className="field" htmlFor={labelId}>
        {t('settings.label')}
        <input
          id={labelId}
          className="fld"
          value={label}
          maxLength={80}
          placeholder={t('settings.labelPlaceholder')}
          data-testid="settings-ibkr-label"
          onChange={(e) => setLabel(e.target.value)}
        />
      </label>
      <label className="field" htmlFor={tokenId}>
        {t('settings.token')}
        <input
          id={tokenId}
          className="fld"
          type="password"
          autoComplete="off"
          value={token}
          data-testid="settings-ibkr-token"
          onChange={(e) => setToken(e.target.value)}
        />
        {conn !== null && token === '' && (
          <span className="muted xsmall">{t('settings.tokenKeep')}</span>
        )}
        {token.trim() !== '' && !tokenOk && (
          <span className="small error-text" data-testid="settings-ibkr-token-hint">
            {t('settings.tokenHint')}
          </span>
        )}
      </label>
      <label className="field" htmlFor={queryId}>
        {t('settings.queryId')}
        <input
          id={queryId}
          className="fld"
          inputMode="numeric"
          value={query}
          data-testid="settings-ibkr-query"
          onChange={(e) => setQuery(e.target.value)}
        />
        {query.trim() !== '' && !queryOk && (
          <span className="small error-text" data-testid="settings-ibkr-query-hint">
            {t('settings.queryHint')}
          </span>
        )}
      </label>
      <div className="form-actions bsc-actions">
        <button
          type="submit"
          className="btn pri"
          disabled={!valid || save.isPending}
          data-testid="settings-ibkr-save"
        >
          {save.isPending ? t('settings.saving') : t('settings.save')}
        </button>
        <button type="button" className="btn ghost" onClick={onDone}>
          {t('settings.cancel')}
        </button>
      </div>
      {save.isError && (
        <div className="notice error" role="alert" data-testid="settings-ibkr-error">
          {errorText(save.error)}
        </div>
      )}
    </form>
  )
}
