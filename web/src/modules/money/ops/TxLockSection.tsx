import './ops.css'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { invalidateFinance } from '../financeApi.ts'
import { messages as moneyMessages } from '../i18n.ts'
import { instant, TransactionService } from '../queries.ts'
import { useErrorText } from '../shared.tsx'
import { opsMessages } from './i18n.ts'

// The booking's reconciliation lock (§9.56), shown above the drawer's tabs: a booking a
// reconciliation locked says so and can be unlocked with a reason; an unlocked one shows who opened
// it and why and can be locked again. Nothing for a booking no reconciliation covers.
export function TxLockSection({ txId }: { txId: string }) {
  const t = useT(opsMessages)
  const tm = useT(moneyMessages)
  const errorText = useErrorText(tm)
  const { fmt } = useLocale()
  const queryClient = useQueryClient()
  const q = useQuery(TransactionService.method.getTransactionLock, { id: txId })
  const [asking, setAsking] = useState(false)
  const [reason, setReason] = useState('')
  const done = () => {
    setAsking(false)
    setReason('')
    void invalidateFinance(queryClient)
  }
  const unlock = useMutation(TransactionService.method.unlockTransaction, { onSuccess: done })
  const relock = useMutation(TransactionService.method.relockTransaction, { onSuccess: done })
  const lock = q.data?.lock
  if (!lock || (!lock.locked && !lock.unlocked)) return null
  const asOf = lock.asOf ? fmt.date(lock.asOf) : ''
  const unlockedAt = instant(lock.unlocked?.at)
  return (
    <section className="ops-lock" data-testid="tx-lock" aria-label={t('lock.title')}>
      {lock.locked ? (
        <p className="small ops-lock-text">
          <span className="chip teal">{t('lock.locked')}</span>{' '}
          {t('lock.lockedHint', { date: asOf })}
        </p>
      ) : (
        <p className="small ops-lock-text" data-testid="tx-lock-unlocked">
          <span className="chip amber">{t('lock.unlocked')}</span>{' '}
          {t(lock.unlocked?.byMe ? 'lock.unlockedMine' : 'lock.unlockedOther', {
            reason: lock.unlocked?.reason ?? '',
            date: unlockedAt ? fmt.date(unlockedAt.toISOString()) : '',
          })}
        </p>
      )}
      {lock.canEdit && lock.locked && !asking && (
        <button
          type="button"
          className="btn ghost"
          data-testid="tx-unlock"
          onClick={() => setAsking(true)}
        >
          {t('lock.unlock')}
        </button>
      )}
      {asking && (
        <form
          className="ops-row"
          onSubmit={(e) => {
            e.preventDefault()
            if (reason.trim()) unlock.mutate({ id: txId, reason: reason.trim() })
          }}
        >
          <label className="field grow">
            {t('lock.reason')}
            <input
              className="fld"
              value={reason}
              maxLength={300}
              required
              data-testid="tx-unlock-reason"
              placeholder={t('lock.reasonPlaceholder')}
              onChange={(e) => setReason(e.target.value)}
            />
          </label>
          <button
            type="submit"
            className="btn pri"
            disabled={!reason.trim() || unlock.isPending}
            data-testid="tx-unlock-confirm"
          >
            {t('lock.unlockConfirm')}
          </button>
          <button type="button" className="btn ghost" onClick={() => setAsking(false)}>
            {t('common.cancel')}
          </button>
        </form>
      )}
      {lock.canEdit && lock.unlocked && (
        <button
          type="button"
          className="btn ghost"
          disabled={relock.isPending}
          data-testid="tx-relock"
          onClick={() => relock.mutate({ id: txId })}
        >
          {t('lock.relock')}
        </button>
      )}
      {(unlock.isError || relock.isError) && (
        <div className="notice error" role="alert">
          {errorText(unlock.error ?? relock.error)}
        </div>
      )}
    </section>
  )
}
