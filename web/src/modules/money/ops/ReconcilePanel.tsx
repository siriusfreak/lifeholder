import './ops.css'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { enumName } from '../../../api/restShape.ts'
import {
  BalanceSourceSchema,
  TransactionService,
} from '../../../gen/lifeholder/finance/v1/transactions_pb.ts'
import { localizeDecimal } from '../../../i18n/format.ts'
import { type TFunction, useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../../i18n/messages.ts'
import { DateInput } from '../../../ui/DateInputs.tsx'
import { parseMoneyInput } from '../../../ui/kit/money.ts'
import { invalidateFinance } from '../financeApi.ts'
import { messages as moneyMessages } from '../i18n.ts'
import { useErrorText } from '../shared.tsx'
import { opsMessages } from './i18n.ts'
import { type Reconciliation, recBasis, recStatus } from './opsApi.ts'

const money = (m: { amount: string; currency: string } | undefined) =>
  m ?? { amount: '0', currency: 'EUR' }
// The statement balance as typed («1.000,00») as Money.
const eurOf = (typed: string) => ({ amount: parseMoneyInput(typed) ?? typed, currency: 'EUR' })

type OpsT = TFunction<MessageKey<typeof opsMessages>>

// What a checkpoint says, in one line.
function ResultNotice({ r, t }: { r: Reconciliation; t: OpsT }) {
  const { fmt } = useLocale()
  const date = fmt.date(r.asOf)
  const difference = money(r.difference)
  const statement = money(r.statement)
  const computed = money(r.computed)
  if (recStatus(r.status) === 'matched') {
    return (
      <div className="notice ops-ok" role="status" data-testid="reconcile-matched">
        {t('rec.matched', { date, n: r.bookings })}
      </div>
    )
  }
  return (
    <div className="notice warn" role="status" data-testid="reconcile-mismatch">
      {t('rec.mismatch', {
        diff: fmt.money(difference.amount, difference.currency),
        statement: fmt.money(statement.amount, statement.currency),
        computed: fmt.money(computed.amount, computed.currency),
      })}
    </div>
  )
}

// One-click reconciliation right after a CAMT.053 import: the file's closing balance and day.
export function ReconcileQuick({ accountId, importId }: { accountId: string; importId: string }) {
  const t = useT(opsMessages)
  const tm = useT(moneyMessages)
  const errorText = useErrorText(tm)
  const { fmt } = useLocale()
  const queryClient = useQueryClient()
  const sg = useQuery(TransactionService.method.reconcileSuggestion, { id: accountId })
  const run = useMutation(TransactionService.method.reconcileAccount, {
    onSettled: () => invalidateFinance(queryClient),
  })
  const s = sg.data
  if (run.data?.reconciliation) return <ResultNotice r={run.data.reconciliation} t={t} />
  if (
    !s?.statement ||
    enumName(BalanceSourceSchema, s.source) !== 'camt' ||
    s.importId !== importId
  )
    return null
  const statement = s.statement
  return (
    <div className="ops-row" data-testid="reconcile-quick">
      <button
        type="button"
        className="btn"
        disabled={run.isPending}
        data-testid="reconcile-quick-run"
        onClick={() =>
          run.mutate({
            accountId,
            asOf: s.asOf,
            statementBalance: { amount: statement.amount, currency: 'EUR' },
            importId,
          })
        }
      >
        {t('rec.quick', {
          amount: fmt.money(statement.amount, statement.currency),
          date: fmt.date(s.asOf),
        })}
      </button>
      {run.isError && <span className="xsmall">{errorText(run.error)}</span>}
    </div>
  )
}

// «Сверка» of one account (Accounts tab): the form pre-filled from the last statement or the bank,
// the result, and the checkpoints with their drift; a matched one can be taken back with a reason.
export function ReconcileRow({ accountId }: { accountId: string }) {
  const t = useT(opsMessages)
  const [open, setOpen] = useState(false)
  return (
    <details
      className="ops-reconcile ops-full"
      data-testid="reconcile-row"
      onToggle={(e) => setOpen((e.target as HTMLDetailsElement).open)}
    >
      <summary data-testid="reconcile-open">{t('rec.title')}</summary>
      {open && <ReconcileBody accountId={accountId} />}
    </details>
  )
}

function ReconcileBody({ accountId }: { accountId: string }) {
  const t = useT(opsMessages)
  const tm = useT(moneyMessages)
  const errorText = useErrorText(tm)
  const { fmt, locale } = useLocale()
  const queryClient = useQueryClient()
  const sg = useQuery(TransactionService.method.reconcileSuggestion, { id: accountId })
  const history = useQuery(TransactionService.method.listReconciliations, {
    accountId,
    limit: 50,
  })
  const [asOf, setAsOf] = useState<string | null>(null)
  const asOfId = useId()
  const [statement, setStatement] = useState<string | null>(null)
  const s = sg.data
  const dayValue = asOf ?? s?.asOf ?? ''
  const balValue = statement ?? (s?.statement ? localizeDecimal(s.statement.amount, locale) : '')
  const invalidate = () => invalidateFinance(queryClient)
  const reconcile = useMutation(TransactionService.method.reconcileAccount, {
    onSettled: invalidate,
  })
  const run = {
    isPending: reconcile.isPending,
    isError: reconcile.isError,
    error: reconcile.error,
    data: reconcile.data?.reconciliation,
    mutate: () =>
      reconcile.mutate({
        accountId,
        asOf: dayValue,
        statementBalance: eurOf(balValue),
        // The file's id only when its own figures are reconciled as suggested.
        importId: asOf === null && statement === null ? s?.importId || undefined : undefined,
      }),
  }
  const [unlocking, setUnlocking] = useState<string | null>(null)
  const [reason, setReason] = useState('')
  const unlock = useMutation(TransactionService.method.unlockReconciliation, {
    onSuccess: () => {
      setUnlocking(null)
      setReason('')
    },
    onSettled: invalidate,
  })
  if (sg.isPending) return <p className="muted xsmall">{tm('list.loading')}</p>
  if (sg.isError) return <div className="notice error">{errorText(sg.error)}</div>
  const basisText = s ? t(`rec.basis.${recBasis(s.basis)}` as Parameters<OpsT>[0]) : ''
  const source = s ? enumName(BalanceSourceSchema, s.source) : ''
  return (
    <div className="ops-reconcile-body">
      <p className="muted xsmall ops-flush-top">
        {t('rec.hint')}
        {s?.lockedThrough && ` ${t('rec.lockedThrough', { date: fmt.date(s.lockedThrough) })}`}
      </p>
      <form
        className="ops-row"
        onSubmit={(e) => {
          e.preventDefault()
          if (dayValue && balValue.trim()) run.mutate()
        }}
      >
        <label className="field" htmlFor={asOfId}>
          {t('rec.asOf')}
          <DateInput
            id={asOfId}
            className="fld"
            value={dayValue}
            required
            data-testid="reconcile-asof"
            onChange={(e) => setAsOf(e.target.value)}
          />
        </label>
        <label className="field">
          {t('rec.statement')}
          <input
            className="fld num"
            inputMode="decimal"
            value={balValue}
            required
            data-testid="reconcile-statement"
            onChange={(e) => setStatement(e.target.value)}
          />
        </label>
        <button
          type="submit"
          className="btn pri"
          disabled={run.isPending || !dayValue || !balValue.trim()}
          data-testid="reconcile-run"
        >
          {t('rec.run')}
        </button>
      </form>
      {s && asOf === null && (
        <p className="muted xsmall" data-testid="reconcile-computed">
          {t('rec.computed', {
            amount: fmt.money(money(s.computed).amount, money(s.computed).currency),
            n: s.bookings,
            basis: basisText,
          })}
          {source && ` ${t(`rec.source.${source}` as Parameters<OpsT>[0])}`}
        </p>
      )}
      {run.data && <ResultNotice r={run.data} t={t} />}
      {run.isError && (
        <div className="notice error" role="alert">
          {errorText(run.error)}
        </div>
      )}
      {(history.data?.reconciliations ?? []).length > 0 && (
        <ul className="money-rows ops-history" data-testid="reconcile-history">
          {(history.data?.reconciliations ?? []).map((r) => {
            const status = recStatus(r.status)
            const drift = money(r.drift)
            return (
              <li key={r.id} className="xsmall" data-testid="reconcile-item">
                <span className="grow">
                  {fmt.date(r.asOf)} ·{' '}
                  {fmt.money(money(r.statement).amount, money(r.statement).currency)}{' '}
                  <span
                    className={`chip ${status === 'matched' ? 'teal' : status === 'mismatch' ? 'amber' : 'gray'}`}
                  >
                    {t(`rec.status.${status}` as Parameters<OpsT>[0])}
                  </span>
                  {status === 'mismatch' &&
                    ` ${t('rec.diff', { diff: fmt.money(money(r.difference).amount, money(r.difference).currency) })}`}
                  {status === 'matched' && (r.driftCount !== 0 || Number(drift.amount) !== 0) && (
                    <span className="ops-drift" data-testid="reconcile-drift">
                      {' '}
                      {t('rec.drift', {
                        amount: fmt.money(drift.amount, drift.currency),
                        n: r.driftCount,
                      })}
                    </span>
                  )}
                  {status === 'unlocked' && r.unlockReason && ` · ${r.unlockReason}`}
                </span>
                {status === 'matched' && unlocking !== r.id && (
                  <button
                    type="button"
                    className="btn ghost"
                    data-testid="reconcile-unlock"
                    onClick={() => setUnlocking(r.id)}
                  >
                    {t('rec.unlock')}
                  </button>
                )}
                {unlocking === r.id && (
                  <form
                    className="ops-row ops-full"
                    onSubmit={(e) => {
                      e.preventDefault()
                      if (reason.trim()) unlock.mutate({ id: r.id, reason: reason.trim() })
                    }}
                  >
                    <input
                      className="fld grow"
                      value={reason}
                      maxLength={300}
                      aria-label={t('lock.reason')}
                      placeholder={t('lock.reasonPlaceholder')}
                      data-testid="reconcile-unlock-reason"
                      onChange={(e) => setReason(e.target.value)}
                    />
                    <button
                      type="submit"
                      className="btn"
                      disabled={!reason.trim() || unlock.isPending}
                    >
                      {t('lock.unlockConfirm')}
                    </button>
                    <button type="button" className="btn ghost" onClick={() => setUnlocking(null)}>
                      {t('common.cancel')}
                    </button>
                  </form>
                )}
              </li>
            )
          })}
        </ul>
      )}
      {unlock.isError && (
        <div className="notice error" role="alert">
          {errorText(unlock.error)}
        </div>
      )}
    </div>
  )
}
