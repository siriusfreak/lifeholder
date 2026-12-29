import type { MessageInitShape } from '@bufbuild/protobuf'
import { useMutation } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import type { Transaction } from '../../../gen/lifeholder/finance/v1/finance_pb.ts'
import {
  BulkOpKind,
  type BulkOpSchema,
} from '../../../gen/lifeholder/finance/v1/transactions_pb.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { BulkBar } from '../../../ui/kit/BulkBar.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { Dialog } from '../../../ui/kit/Dialog.tsx'
import { toast, useUndo } from '../../../ui/kit/Toast.tsx'
import { invalidateFinance, TAX_TAGS, type TaxTag } from '../financeApi.ts'
import { messages } from '../i18n.ts'
import { TransactionService, tagOf } from '../queries.ts'
import { type Categories, CategorySelect, useErrorText } from '../shared.tsx'
import { txMessages } from '../txMessages.ts'
import { sumOf } from './days.ts'
import s from './TxBulk.module.css'

type Op = MessageInitShape<typeof BulkOpSchema>

// The category that makes a booking a transfer between own accounts (the server sets is_transfer
// for any «transfers.*» category).
export function transferCategory(cats: Categories): string | undefined {
  return (
    cats.list.find((c) => c.key === 'transfers.internal')?.key ??
    cats.list.find((c) => c.key.startsWith('transfers.'))?.key
  )
}

// The bulk bar of the selection (money/money-transactions.html .bulk): count and sum, then
// «Категория…», «Налоговый тег…» and «Перевод между своими», each one BulkEditTransactions run;
// the toast after it says what changed and offers «Отменить» (UndoBulkRun), the run restored as a
// whole. Locked, split and other people's bookings are skipped by the server and counted.
export function TxBulk({
  selected,
  cats,
  onClear,
}: {
  selected: readonly Transaction[]
  cats: Categories
  onClear: () => void
}) {
  const t = useT(txMessages)
  const tm = useT(messages)
  const { fmt } = useLocale()
  const errorText = useErrorText(tm)
  const queryClient = useQueryClient()
  const showUndo = useUndo()
  const run = useMutation(TransactionService.method.bulkEditTransactions)
  const undo = useMutation(TransactionService.method.undoBulkRun)
  const [dialog, setDialog] = useState<'category' | 'tag' | null>(null)
  const [category, setCategory] = useState('')
  const [tag, setTag] = useState<TaxTag | 'none'>('werbungskosten')
  const transfer = transferCategory(cats)
  const total = sumOf(selected)

  const apply = async (op: Op) => {
    const ids = selected.map((x) => x.id)
    setDialog(null)
    try {
      const res = await run.mutateAsync({ ids, op })
      onClear()
      const r = res.result
      const changed = r?.changed ?? 0
      const skipped = (r?.matched ?? ids.length) - changed
      const message = t('bulk.done', { n: changed })
      const detail = skipped > 0 ? t('bulk.skipped', { n: skipped }) : undefined
      if (r && changed > 0) {
        showUndo({
          message,
          ...(detail ? { detail } : {}),
          undo: () => {
            undo
              .mutateAsync({ id: r.runId })
              .then((u) => toast({ message: t('bulk.undone', { n: u.result?.changed ?? 0 }) }))
              .catch((err: unknown) =>
                toast({ message: t('bulk.failed', { reason: errorText(err) }), tone: 'danger' }),
              )
              .finally(() => void invalidateFinance(queryClient))
          },
        })
      } else {
        toast({ message, ...(detail ? { detail } : {}), tone: 'info' })
      }
    } catch (err) {
      toast({ message: t('bulk.failed', { reason: errorText(err) }), tone: 'danger' })
    } finally {
      void invalidateFinance(queryClient)
    }
  }

  return (
    <div className={s.dock} data-testid="bulk-bar">
      <BulkBar
        count={selected.length}
        meta={t('bulk.sum', { sum: fmt.money(total.sum, total.currency) })}
        actions={[
          {
            label: t('bulk.category'),
            primary: true,
            isDisabled: run.isPending,
            onPress: () => setDialog('category'),
          },
          { label: t('bulk.tag'), isDisabled: run.isPending, onPress: () => setDialog('tag') },
          ...(transfer
            ? [
                {
                  label: t('bulk.transfer'),
                  isDisabled: run.isPending,
                  onPress: () => void apply({ kind: BulkOpKind.SET_CATEGORY, category: transfer }),
                },
              ]
            : []),
        ]}
        onClear={onClear}
      />
      <Dialog
        title={t('bulk.categoryTitle', { n: selected.length })}
        isOpen={dialog === 'category'}
        onOpenChange={(open) => setDialog(open ? 'category' : null)}
        footer={(close) => (
          <>
            <Button variant="ghost" onPress={close}>
              {t('rule.cancel')}
            </Button>
            <Button
              variant="pri"
              isDisabled={!category}
              data-testid="bulk-apply"
              onPress={() => void apply({ kind: BulkOpKind.SET_CATEGORY, category })}
            >
              {t('bulk.apply')}
            </Button>
          </>
        )}
      >
        <CategorySelect
          cats={cats}
          value={category}
          onChange={setCategory}
          placeholder={tm('review.choose')}
          testId="bulk-category"
        />
      </Dialog>
      <Dialog
        title={t('bulk.tagTitle', { n: selected.length })}
        isOpen={dialog === 'tag'}
        onOpenChange={(open) => setDialog(open ? 'tag' : null)}
        footer={(close) => (
          <>
            <Button variant="ghost" onPress={close}>
              {t('rule.cancel')}
            </Button>
            <Button
              variant="pri"
              data-testid="bulk-apply"
              onPress={() =>
                void apply(
                  tag === 'none'
                    ? { kind: BulkOpKind.REMOVE_TAX_TAG }
                    : { kind: BulkOpKind.SET_TAX_TAG, taxTag: tagOf(tag) },
                )
              }
            >
              {t('bulk.apply')}
            </Button>
          </>
        )}
      >
        <select
          className="fld"
          aria-label={t('bulk.tag')}
          value={tag}
          data-testid="bulk-tag"
          onChange={(e) => setTag(e.target.value as TaxTag | 'none')}
        >
          {TAX_TAGS.map((x) => (
            <option key={x} value={x}>
              {tm(`tag.${x}`)}
            </option>
          ))}
          <option value="none">{t('bulk.tagRemove')}</option>
        </select>
      </Dialog>
    </div>
  )
}
