import { useQuery } from '@connectrpc/connect-query'
import { type FormEvent, useId, useMemo, useState } from 'react'
import { CashService } from '../../gen/lifeholder/cash/v1/cash_pb.ts'
import { CategoryKind } from '../../gen/lifeholder/finance/v1/categories_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { Button, ButtonLink } from '../../ui/kit/Button.tsx'
import { normalizeAmount, today } from '../cash/api.ts'
import { newClientId } from '../cash/queue.ts'
import { useCashQueue } from '../cash/useQueue.ts'
import { useCats } from '../money/queries.ts'
import type { T } from './CaptureParts.tsx'
import s from './capture.module.css'
import type { SharedFile } from './inbox.ts'

// A cash spending with the captured photo as its receipt (mobile-capture.html «Наличные»): the
// wallet, the amount, the category and where. It goes through the cash queue, so it is recorded
// once the phone is online; the photo becomes the person's private document even on a household
// wallet (§9.59).
export function CashForm({ t, photo, onDone }: { t: T; photo: SharedFile; onDone: () => void }) {
  const ids = useId()
  const queue = useCashQueue()
  const errorText = useDescribeError()
  const cats = useCats()
  const overview = useQuery(CashService.method.getCashOverview, {})
  const wallets = overview.data?.wallets ?? []
  const [walletId, setWalletId] = useState('')
  const [amount, setAmount] = useState('')
  const [category, setCategory] = useState('')
  const [note, setNote] = useState('')
  const [touched, setTouched] = useState(false)
  const [status, setStatus] = useState<string | null>(null)
  const wallet =
    wallets.find((w) => w.id === walletId) ?? wallets.find((w) => w.isMine) ?? wallets[0]
  const choices = useMemo(
    () =>
      cats.list.filter((c) => {
        if (c.key === 'cash.withdrawal' || c.key.startsWith('transfers')) return false
        const kind = cats.kind?.(c.key)
        return kind === undefined || kind === CategoryKind.EXPENSE
      }),
    [cats],
  )
  const normalized = normalizeAmount(amount)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setTouched(true)
    if (!wallet || !normalized || !category) return
    try {
      const r = await queue.enqueue({
        client_id: newClientId(),
        body: {
          wallet_id: wallet.id,
          amount: normalized,
          category,
          note: note.trim(),
          date: today(),
        },
        photo: photo.blob,
        photo_name: photo.name,
        // A captured or shared photo always lands in the sharer's private scope (§9.59), also on a
        // household wallet: the cash entry only needs it to be the caller's own document.
        photo_visibility: 'private',
        queued_at: Date.now(),
        attempts: 0,
      })
      if (r.state === 'rejected') {
        setStatus(t('cash.rejected', { reason: r.error }))
        return
      }
      setStatus(r.state === 'sent' ? t('cash.saved') : t('cash.queued'))
      onDone()
    } catch (err) {
      setStatus(t('failed', { reason: errorText(err) }))
    }
  }

  if (overview.isPending) return <p className={s.muted}>{t('loading')}</p>
  if (!wallet) {
    return (
      <ButtonLink size="sm" variant="link" href="/money/accounts">
        {t('cash.noWallet')}
      </ButtonLink>
    )
  }
  return (
    <form className={s.cash} onSubmit={submit} noValidate data-testid="capture-cash">
      <h3 className={s.h3}>{t('cash.title')}</h3>
      {wallets.length > 1 && (
        <label className={s.field} htmlFor={`${ids}-wallet`}>
          <span className={s.label}>{t('cash.wallet')}</span>
          <select
            id={`${ids}-wallet`}
            className={s.input}
            value={wallet.id}
            onChange={(e) => setWalletId(e.target.value)}
          >
            {wallets.map((w) => (
              <option key={w.id} value={w.id}>
                {w.name}
              </option>
            ))}
          </select>
        </label>
      )}
      <label className={s.field} htmlFor={`${ids}-amount`}>
        <span className={s.label}>{t('cash.amount')}</span>
        <input
          id={`${ids}-amount`}
          className={s.input}
          inputMode="decimal"
          value={amount}
          onChange={(e) => setAmount(e.target.value)}
          aria-invalid={touched && !normalized}
          data-testid="capture-cash-amount"
        />
      </label>
      {touched && !normalized && (
        <p className={s.error} role="alert">
          {t('cash.badAmount')}
        </p>
      )}
      <label className={s.field} htmlFor={`${ids}-cat`}>
        <span className={s.label}>{t('cash.category')}</span>
        <select
          id={`${ids}-cat`}
          className={s.input}
          value={category}
          onChange={(e) => setCategory(e.target.value)}
          aria-invalid={touched && !category}
          data-testid="capture-cash-category"
        >
          <option value="">{t('cash.choose')}</option>
          {choices.map((c) => (
            <option key={c.key} value={c.key}>
              {cats.name(c.key)}
            </option>
          ))}
        </select>
      </label>
      <label className={s.field} htmlFor={`${ids}-note`}>
        <span className={s.label}>{t('cash.note')}</span>
        <input
          id={`${ids}-note`}
          className={s.input}
          maxLength={200}
          value={note}
          onChange={(e) => setNote(e.target.value)}
        />
      </label>
      <Button type="submit" variant="pri" data-testid="capture-cash-save">
        {t('cash.save')}
      </Button>
      {status && (
        <p className={s.muted} role="status">
          {status}
        </p>
      )}
    </form>
  )
}
