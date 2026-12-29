import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient, useMutation as useTaskMutation } from '@tanstack/react-query'
import { type DragEvent, useEffect, useId, useRef, useState } from 'react'
import { Link, useLocation, useSearchParams } from 'react-router'
import { listScope } from '../../api/listScope.ts'
import { useRpcClient } from '../../api/rpcClient.ts'
import { useShellDeps } from '../../app/deps.tsx'
import { useScope } from '../../app/scope.tsx'
import { AccountService } from '../../gen/lifeholder/finance/v1/accounts_pb.ts'
import { AccountSource } from '../../gen/lifeholder/finance/v1/finance_pb.ts'
import { ImportService } from '../../gen/lifeholder/finance/v1/imports_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { question, useConfirm } from '../../ui/kit/Dialog.tsx'
import { CashWallets } from '../cash/CashWallets.tsx'
import { BankConnect, LinkOutcome, useBankStatus } from './bank.tsx'
import {
  ImportPreviewFlow,
  PreviewToggle,
  usePreviewToggle,
} from './catscope/ImportPreviewFlow.tsx'
import {
  ACCOUNT_KINDS,
  type Account,
  type AccountKind,
  commitStatement,
  connectionStatus,
  type ImportOutcome,
  invalidateFinance,
  kindName,
  kindOf,
  maskIban,
  type Visibility,
  visibilityName,
  visibilityOf,
} from './financeApi.ts'
import { DebitWatchCard, HealthBadge } from './health/HealthCard.tsx'
import { messages } from './i18n.ts'
import { moneyHref } from './links.ts'
import { ReconcileQuick, ReconcileRow } from './ops/ReconcilePanel.tsx'
import { ConsentChip, type T, useErrorText } from './shared.tsx'

// Деньги → «Счета» (PLAN §3 Этап 3): the accounts with balance, consent state, feed health and
// reconciliation, the unusual debits, the bank link outcome, linking a bank, importing statement
// files, and the cash wallets (CashWallets).
export function AccountsTab() {
  const t = useT(messages)
  const { scope } = useScope()
  const errorText = useErrorText(t)
  const [params] = useSearchParams()
  const status = useBankStatus()
  const accounts = useQuery(AccountService.method.listAccounts, { scope: listScope[scope] })
  const list = accounts.data?.accounts ?? []
  // #import and #acc-<id> (from the «Добавить данные» menu and the transaction drawer) scroll to
  // their card once it is there.
  const { hash } = useLocation()
  const loaded = accounts.isSuccess
  useEffect(() => {
    if (!hash || !loaded) return
    document.getElementById(hash.slice(1))?.scrollIntoView?.({ block: 'start' })
  }, [hash, loaded])
  return (
    <div className="cols">
      <div className="a">
        <LinkOutcome
          t={t}
          attemptId={params.get('link')}
          linkError={params.get('link_error')}
          status={status.data}
        />
        <DebitWatchCard />
        <section className="card" aria-labelledby="accounts-title" data-testid="accounts-list">
          <h2 id="accounts-title">{t('accounts.title')}</h2>
          {accounts.isPending ? (
            <p className="muted small">{t('list.loading')}</p>
          ) : accounts.isError ? (
            <div className="notice error" role="alert">
              {t('list.error', { reason: errorText(accounts.error) })}
            </div>
          ) : list.length === 0 ? (
            <p className="muted small money-flush" data-testid="accounts-empty">
              {t('accounts.empty')}
            </p>
          ) : (
            <ul className="money-rows">
              {list.map((a) => (
                <AccountRow key={a.id} t={t} a={a} />
              ))}
            </ul>
          )}
          <p className="muted xsmall money-flush-bottom">{t('bank.privateHint')}</p>
        </section>
        <CashWallets />
      </div>
      <aside className="b">
        <BankConnect t={t} />
        <ImportCard t={t} accounts={list.filter((a) => a.isMine)} />
      </aside>
    </div>
  )
}

function AccountRow({ t, a }: { t: T; a: Account }) {
  const { confirm, dialog } = useConfirm()
  const client = useRpcClient(AccountService)
  const { scope } = useScope()
  const queryClient = useQueryClient()
  const { fmt } = useLocale()
  const errorText = useErrorText(t)
  const invalidate = () => invalidateFinance(queryClient)
  const act = useTaskMutation({
    mutationFn: async (fn: () => Promise<unknown>) => fn(),
    onSettled: invalidate,
  })
  const sync = useMutation(AccountService.method.syncAccount, { onSettled: invalidate })
  const visibility = visibilityName(a.visibility)
  const kind = kindName(a.kind)
  const target: Visibility = visibility === 'household' ? 'private' : 'household'
  const lastError = a.lastSyncError
  const syncError =
    lastError === 'rate_limited' || lastError === 'consent_expired' || lastError === 'bank_error'
      ? t(`syncError.${lastError}`)
      : ''
  const linkStatus = connectionStatus(a.connectionStatus)
  return (
    <li data-testid="account-row" id={`acc-${a.id}`}>
      <div className="grow">
        <div className="money-strong">
          {a.name}{' '}
          {/* The owner sees the kind as the value of its select below; the chip is for the rest. */}
          {kind !== 'checking' && !a.isMine && (
            <span className="chip teal" data-testid="account-kind">
              {t(`kind.${kind}`)}
            </span>
          )}{' '}
          {visibility === 'household' && (
            <span className="chip gray">{t('visibility.household')}</span>
          )}{' '}
          {a.linkedCount > 0 && (
            <span
              className="chip gray"
              title={t('accounts.linkedHint')}
              data-testid="account-linked"
            >
              {t('accounts.linked', { n: a.linkedCount })}
            </span>
          )}
        </div>
        <div className="muted xsmall">
          {[
            a.bankName,
            a.iban ? maskIban(a.iban) : '',
            t('accounts.txCount', { n: a.transactionCount }),
          ]
            .filter(Boolean)
            .join(' · ')}
        </div>
        <div className="muted xsmall">
          {a.source === AccountSource.FILE
            ? t('accounts.file')
            : a.lastSyncedAt
              ? t('accounts.lastSync', {
                  when: fmt.dateTime(timestampDate(a.lastSyncedAt).toISOString()),
                })
              : t('accounts.never')}
          {a.isMine ? '' : ` · ${t('accounts.notMine')}`}
        </div>
        <HealthBadge accountId={a.id} />
        {syncError && (
          <div className="xsmall money-warn" data-testid="account-sync-error">
            {syncError}
          </div>
        )}
      </div>
      {a.balance && (
        <span className="num money-strong">{fmt.money(a.balance.amount, a.balance.currency)}</span>
      )}
      {a.consentValidUntil && linkStatus && (
        <ConsentChip
          validUntil={timestampDate(a.consentValidUntil).toISOString()}
          status={linkStatus}
          t={t}
        />
      )}
      <Link
        className="btn ghost"
        to={moneyHref({ account: a.id, period: 'all' }, scope)}
        data-testid="account-transactions"
      >
        {t('accounts.txLink')}
      </Link>
      {a.isMine && (
        <div className="money-actions">
          {kind === 'cash' ? (
            // A cash wallet (§9.48) is managed on its own page; its kind never changes.
            <Link className="btn" to={{ hash: 'cash' }} data-testid="account-cash">
              {t('kind.cash')}
            </Link>
          ) : (
            <select
              className="fld"
              aria-label={t('accounts.kind')}
              title={t('accounts.kind')}
              value={kind}
              disabled={act.isPending}
              data-testid="account-kind-select"
              onChange={(e) => {
                const next = e.target.value as AccountKind
                act.mutate(() => client.updateAccount({ id: a.id, kind: kindOf(next) }))
              }}
            >
              {ACCOUNT_KINDS.map((k) => (
                <option key={k} value={k}>
                  {t(`kind.${k}`)}
                </option>
              ))}
            </select>
          )}
          {a.source === AccountSource.ENABLEBANKING && linkStatus === 'active' && (
            <button
              type="button"
              className="btn"
              disabled={sync.isPending}
              data-testid="account-sync"
              onClick={() => sync.mutate({ id: a.id })}
            >
              {t('accounts.sync')}
            </button>
          )}
          <button
            type="button"
            className="btn"
            disabled={act.isPending}
            data-testid="account-share"
            onClick={() =>
              act.mutate(() => client.updateAccount({ id: a.id, visibility: visibilityOf(target) }))
            }
          >
            {target === 'household' ? t('accounts.share') : t('accounts.unshare')}
          </button>
          <button
            type="button"
            className="btn ghost"
            disabled={act.isPending}
            data-testid="account-delete"
            onClick={() =>
              confirm({
                ...question(t('accounts.confirmDelete')),
                icon: <Icon name="trash" />,
                onConfirm: () => act.mutateAsync(() => client.deleteAccount({ id: a.id })),
              })
            }
          >
            {t('accounts.delete')}
          </button>
          {dialog}
        </div>
      )}
      {sync.isSuccess && (
        <div className="muted xsmall money-full" role="status">
          {t('accounts.synced', { n: sync.data.imported, d: sync.data.duplicates })}
          {sync.data.skippedOld > 0 && t('accounts.skippedOld', { s: sync.data.skippedOld })}
        </div>
      )}
      {(sync.isError || act.isError) && (
        <div className="notice error money-full" role="alert" data-testid="account-error">
          {t('detail.failed', { reason: errorText(sync.error ?? act.error) })}
        </div>
      )}
      {kind !== 'cash' && <ReconcileRow accountId={a.id} />}
    </li>
  )
}

interface ImportItem {
  id: number
  name: string
  state: 'uploading' | 'done' | 'again' | 'error'
  text?: string
  // A new CAMT.053 import offers the one-click reconciliation (§9.56).
  camt?: { accountId: string; importId: string }
}

const ACCEPT = '.xml,.sta,.mt940,.txt,.csv,.xlsx'

function ImportCard({ t, accounts }: { t: T; accounts: Account[] }) {
  const imports = useRpcClient(ImportService)
  const { upload: uploader } = useShellDeps()
  const queryClient = useQueryClient()
  const errorText = useErrorText(t)
  const { fmt } = useLocale()
  const id = useId()
  const fileInput = useRef<HTMLInputElement>(null)
  const nextId = useRef(0)
  const [accountId, setAccountId] = useState('')
  const [visibility, setVisibility] = useState<Visibility>('private')
  const [over, setOver] = useState(false)
  const [items, setItems] = useState<ImportItem[]>([])
  const recent = useQuery(ImportService.method.listImports, {})
  // Preview first (§9.66): files wait in line, the first one is shown before it is committed.
  const [previewFirst, setPreviewFirst] = usePreviewToggle()
  const [queue, setQueue] = useState<{ file: File; n: number }[]>([])

  const patch = (n: number, p: Partial<ImportItem>) =>
    setItems((prev) => prev.map((x) => (x.id === n ? { ...x, ...p } : x)))
  const report = (file: File, n: number, { result: im, created }: ImportOutcome) =>
    patch(n, {
      ...(created && im.format === 'camt053' && im.accountId
        ? { camt: { accountId: im.accountId, importId: im.id } }
        : {}),
      state: created ? 'done' : 'again',
      text: !created
        ? t('import.again', { file: file.name })
        : t('import.done', { file: file.name, n: im.imported, d: im.duplicates }) +
          (im.skippedOld > 0 ? t('import.skippedOld', { s: im.skippedOld }) : ''),
    })
  const failed = (file: File, n: number, err: unknown) =>
    patch(n, {
      state: 'error',
      text: t('import.failed', { file: file.name, reason: errorText(err) }),
    })
  const upload = useTaskMutation({
    mutationFn: ({ file }: { file: File; n: number }) =>
      commitStatement(imports, file, {
        accountId: accountId || undefined,
        visibility,
        uploader,
      }),
    onSuccess: (outcome, { file, n }) => report(file, n, outcome),
    onError: (err, { file, n }) => failed(file, n, err),
    onSettled: () => invalidateFinance(queryClient),
  })
  const head = queue[0]
  const next = () => {
    setQueue((q) => q.slice(1))
    void invalidateFinance(queryClient)
  }

  function start(files: FileList | File[]) {
    for (const file of Array.from(files)) {
      const n = nextId.current++
      setItems((prev) => [...prev, { id: n, name: file.name, state: 'uploading' }])
      if (previewFirst) setQueue((q) => [...q, { file, n }])
      else upload.mutate({ file, n })
    }
  }
  function onDrop(e: DragEvent) {
    e.preventDefault()
    setOver(false)
    if (e.dataTransfer.files.length > 0) start(e.dataTransfer.files)
  }

  return (
    <section className="card" id="import" aria-labelledby={`${id}-t`} data-testid="import-card">
      <h2 id={`${id}-t`}>{t('import.title')}</h2>
      <p className="muted small money-flush-top">{t('import.hint')}</p>
      {/* biome-ignore lint/a11y/noStaticElementInteractions: the drop zone also has a real file button. */}
      <div
        className={over ? 'drop over' : 'drop'}
        data-testid="import-drop"
        onDragOver={(e) => {
          e.preventDefault()
          setOver(true)
        }}
        onDragLeave={() => setOver(false)}
        onDrop={onDrop}
      >
        <Icon name="upload" />
        <span className="text">
          {t('import.drop')}{' '}
          <button type="button" className="btn" onClick={() => fileInput.current?.click()}>
            {t('import.choose')}
          </button>
        </span>
        <input
          ref={fileInput}
          type="file"
          accept={ACCEPT}
          multiple
          hidden
          data-testid="import-file"
          onChange={(e) => {
            if (e.target.files) start(e.target.files)
            e.target.value = ''
          }}
        />
      </div>
      <div className="money-actions money-gap-top">
        <label className="field">
          {t('import.account')}
          <select
            className="fld"
            value={accountId}
            data-testid="import-account"
            onChange={(e) => setAccountId(e.target.value)}
          >
            <option value="">{t('import.accountAuto')}</option>
            {accounts.map((a) => (
              <option key={a.id} value={a.id}>
                {a.name}
              </option>
            ))}
          </select>
        </label>
        <PreviewToggle on={previewFirst} onChange={setPreviewFirst} />
        {!accountId && (
          <label className="field">
            {t('import.visibility')}
            <select
              className="fld"
              value={visibility}
              onChange={(e) =>
                setVisibility(e.target.value === 'household' ? 'household' : 'private')
              }
            >
              <option value="private">{t('visibility.private')}</option>
              <option value="household">{t('visibility.household')}</option>
            </select>
          </label>
        )}
      </div>
      {head && (
        <ImportPreviewFlow
          key={head.n}
          file={head.file}
          accountId={accountId}
          visibility={visibility}
          onDone={(outcome) => {
            if (outcome) report(head.file, head.n, outcome)
            else setItems((prev) => prev.filter((x) => x.id !== head.n))
            next()
          }}
          onError={(err) => {
            failed(head.file, head.n, err)
            next()
          }}
        />
      )}
      {items.length > 0 && (
        <ul className="money-rows" data-testid="import-results">
          {items.map((x) => (
            <li key={x.id} className={x.state === 'error' ? 'xsmall' : 'muted xsmall'}>
              {x.state === 'uploading' ? t('import.uploading', { file: x.name }) : x.text}
              {x.camt && <ReconcileQuick accountId={x.camt.accountId} importId={x.camt.importId} />}
            </li>
          ))}
        </ul>
      )}
      {(recent.data?.imports ?? []).length > 0 && (
        <>
          <h2 className="money-subhead">{t('import.recent')}</h2>
          <ul className="money-rows">
            {(recent.data?.imports ?? []).slice(0, 5).map((im) => (
              <li key={im.id} className="xsmall">
                <span className="grow">
                  {im.filename} · {im.accountName}
                </span>
                <span className="muted">
                  {im.createdAt ? fmt.date(timestampDate(im.createdAt).toISOString()) : ''} · +
                  {im.imported}
                </span>
              </li>
            ))}
          </ul>
        </>
      )}
    </section>
  )
}
