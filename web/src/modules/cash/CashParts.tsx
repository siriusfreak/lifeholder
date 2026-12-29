import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { Link } from 'react-router'
import {
  type CashReceipt,
  CashReceiptSource,
  CashService,
  type Entry,
  EntryKind,
} from '../../gen/lifeholder/cash/v1/cash_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { ConfirmDialog } from '../../ui/kit/Dialog.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import type { Categories } from '../money/shared.tsx'
import { messages } from './i18n.ts'
import { invalidateCash } from './keys.ts'
import s from './QuickAddSheet.module.css'
import type { CashQueue } from './useQueue.ts'

// The parts of the old cash page that live on in the sheet and on Счета: the offline queue's
// state, a wallet's entries (delete, split in the booking drawer), the receipts paid in cash with
// no entry yet.

// receiptRef is a receipt's ?receipt= value in the cash sheet: «mail:<id>» or «document:<id>».
export function receiptRef(r: Pick<CashReceipt, 'id' | 'source'>): string {
  return `${r.source === CashReceiptSource.MAIL ? 'mail' : 'document'}:${r.id}`
}

// QueueNotice says what the offline queue still holds: entries waiting for the network, with
// «Отправить сейчас», and entries the server refused, each with why and «Удалить».
export function QueueNotice({ queue }: { queue: CashQueue }) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const pending = queue.items.filter((x) => !x.error)
  const rejected = queue.items.filter((x) => x.error)
  if (pending.length === 0 && rejected.length === 0) return null
  return (
    <div className={s.queue} data-testid="cash-queue">
      {pending.length > 0 && (
        <div className="notice" role="status">
          <span className={s.grow}>
            {t('queue.title', { n: pending.length })}
            {queue.offline ? ` — ${t('queue.offline')}` : ''}
          </span>
          <Button size="sm" data-testid="cash-queue-send" onPress={() => void queue.flush()}>
            {t('queue.send')}
          </Button>
        </div>
      )}
      {rejected.map((x) => (
        <div key={x.client_id} className="notice error" data-testid="cash-rejected">
          <span className={s.grow}>
            {fmt.money(x.body.amount)} · {t('queue.rejected', { reason: x.error ?? '' })}
          </span>
          <Button size="sm" variant="ghost" onPress={() => void queue.drop(x.client_id)}>
            {t('queue.drop')}
          </Button>
        </div>
      ))}
    </div>
  )
}

// WalletEntries lists a wallet's latest entries: what each was, its receipt, the §35a warning,
// «Разделить» (the booking's drawer in Транзакции splits it) and «Удалить» for one's own.
export function WalletEntries({ walletId, cats }: { walletId: string; cats: Categories }) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const queryClient = useQueryClient()
  const list = useQuery(CashService.method.listCashEntries, { wallet: walletId, limit: 20 })
  const remove = useMutation(CashService.method.deleteCashEntry)
  const [deleting, setDeleting] = useState<Entry | null>(null)
  const label = (e: Entry) => {
    switch (e.kind) {
      case EntryKind.WITHDRAWAL:
        return e.bankAccount
          ? t('entries.kind.withdrawal', { account: e.bankAccount })
          : t('entries.kind.withdrawalHidden')
      case EntryKind.ADJUSTMENT:
        return t('entries.kind.adjustment')
      case EntryKind.OPENING:
        return t('entries.kind.opening')
    }
    const cat = cats.name(e.category) || e.category
    return e.note ? `${e.note} · ${cat}` : cat
  }
  if (list.isPending) return <Skeleton rows={2} />
  if (list.isError) return <ErrorState error={list.error} onRetry={() => void list.refetch()} />
  const entries = list.data.items
  if (entries.length === 0) return <p className={s.muted}>{t('entries.empty')}</p>
  return (
    <>
      <ul className={s.list} data-testid="cash-entries">
        {entries.map((e) => (
          <li key={e.id} className={s.row} data-testid="cash-entry">
            <span className={s.grow}>
              {label(e)}
              <span className={s.muted}>
                {' · '}
                {fmt.date(e.date)}
                {e.isMine ? '' : ` · ${t('entries.partner')}`}
                {e.receiptPending
                  ? ` · ${t('entries.receiptPending')}`
                  : e.receiptDocuments.length > 0
                    ? ` · ${t('entries.receipt')}`
                    : ''}
              </span>
              {e.cash35a && (
                <span className={s.warn} data-testid="cash-entry-35a">
                  {t('entries.cash35a')}
                </span>
              )}
            </span>
            <span className={s.amount}>
              <Amount
                value={e.amount?.amount ?? '0'}
                currency={e.amount?.currency ?? 'EUR'}
                sign="always"
                tone="none"
              />
            </span>
            <span className={s.actions}>
              {e.kind === EntryKind.SPEND && Number(e.amount?.amount ?? 0) < 0 && (
                <Link
                  className="btn sm ghost"
                  to={`/money?open=${encodeURIComponent(`transaction:${e.id}`)}`}
                  data-testid="cash-entry-split"
                >
                  {t('entries.split')}
                </Link>
              )}
              {e.isMine && e.kind !== EntryKind.WITHDRAWAL && (
                <Button
                  size="sm"
                  variant="ghost"
                  data-testid="cash-entry-delete"
                  onPress={() => setDeleting(e)}
                >
                  {t('entries.delete')}
                </Button>
              )}
            </span>
          </li>
        ))}
      </ul>
      <ConfirmDialog
        title={t('entries.confirmDelete')}
        confirmLabel={t('entries.delete')}
        isOpen={deleting !== null}
        onOpenChange={(open) => !open && setDeleting(null)}
        onConfirm={() =>
          remove
            .mutateAsync({ id: deleting?.id ?? '' })
            .finally(() => void invalidateCash(queryClient))
        }
      />
    </>
  )
}

// UnrecordedReceipts lists the caller's receipts that say «cash» with no entry of their amount:
// «Записать» fills the form from one, and the entry it saves is linked to it.
export function UnrecordedReceipts({
  receipts,
  onPick,
}: {
  receipts: readonly CashReceipt[]
  onPick: (r: CashReceipt) => void
}) {
  const t = useT(messages)
  const { fmt } = useLocale()
  if (receipts.length === 0) return null
  return (
    <section className={s.receipts} data-testid="cash-receipts">
      <p className={s.label}>{t('receipts.title')}</p>
      <ul className={s.list}>
        {receipts.map((r) => (
          <li key={r.id} className={s.row} data-testid="cash-receipt">
            <span className={s.grow}>
              {r.merchant}
              <span className={s.muted}>
                {' · '}
                {fmt.date(r.date)} ·{' '}
                {r.source === CashReceiptSource.MAIL ? t('receipts.mail') : t('receipts.document')}
              </span>
            </span>
            <span className={s.amount}>{fmt.money(r.total?.amount ?? '0', r.total?.currency)}</span>
            <span className={s.actions}>
              <Button size="sm" data-testid="cash-receipt-add" onPress={() => onPick(r)}>
                {t('receipts.add')}
              </Button>
            </span>
          </li>
        ))}
      </ul>
    </section>
  )
}
