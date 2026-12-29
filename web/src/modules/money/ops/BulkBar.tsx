import './ops.css'
import { useMutation } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import {
  BulkOpKind,
  TransactionService,
} from '../../../gen/lifeholder/finance/v1/transactions_pb.ts'
import { useT } from '../../../i18n/I18nProvider.tsx'
import { invalidateFinance, TAX_TAGS, type TaxTag, tagOf } from '../financeApi.ts'
import { messages as moneyMessages } from '../i18n.ts'
import { type Categories, CategorySelect, useErrorText } from '../shared.tsx'
import { opsMessages } from './i18n.ts'
import type { BulkResult } from './opsApi.ts'

type Kind = 'set_tax_tag' | 'remove_tax_tag' | 'set_category'
const KIND: Record<Kind, BulkOpKind> = {
  set_tax_tag: BulkOpKind.SET_TAX_TAG,
  remove_tax_tag: BulkOpKind.REMOVE_TAX_TAG,
  set_category: BulkOpKind.SET_CATEGORY,
}

// The bulk bar under a list with selected bookings (§9.57): one operation over all of them in one
// run, the counts of what was skipped and why, and «Отменить» that restores every booking.
export function BulkBar({
  selected,
  cats,
  onClear,
}: {
  selected: readonly string[]
  cats: Categories
  onClear: () => void
}) {
  const t = useT(opsMessages)
  const tm = useT(moneyMessages)
  const errorText = useErrorText(tm)
  const queryClient = useQueryClient()
  const [kind, setKind] = useState<Kind>('set_tax_tag')
  const [category, setCategory] = useState('')
  const [tag, setTag] = useState<TaxTag>('werbungskosten')
  const [last, setLast] = useState<{ run: BulkResult; undone?: BulkResult } | null>(null)
  const invalidate = () => invalidateFinance(queryClient)
  const bulk = useMutation(TransactionService.method.bulkEditTransactions, {
    onSuccess: (res) => {
      if (res.result) setLast({ run: res.result })
      onClear()
    },
    onSettled: invalidate,
  })
  const run = {
    isPending: bulk.isPending,
    isError: bulk.isError,
    error: bulk.error,
    data: bulk.data,
    mutate: () =>
      bulk.mutate({
        ids: [...selected],
        op: {
          kind: KIND[kind],
          ...(kind === 'set_category' ? { category } : {}),
          ...(kind === 'set_tax_tag' ? { taxTag: tagOf(tag) } : {}),
        },
      }),
  }
  const undo = useMutation(TransactionService.method.undoBulkRun, {
    onSuccess: (res) => setLast((l) => (l && res.result ? { ...l, undone: res.result } : l)),
    onSettled: invalidate,
  })
  const ready = selected.length > 0 && (kind !== 'set_category' || category !== '')
  return (
    <section className="ops-bulk" data-testid="bulk-bar" aria-label={t('bulk.title')}>
      {selected.length > 0 ? (
        <>
          <strong className="small" data-testid="bulk-count">
            {t('bulk.selected', { n: selected.length })}
          </strong>
          <select
            className="fld"
            aria-label={t('bulk.op')}
            value={kind}
            data-testid="bulk-op"
            onChange={(e) => setKind(e.target.value as Kind)}
          >
            <option value="set_tax_tag">{t('bulk.op.set_tax_tag')}</option>
            <option value="remove_tax_tag">{t('bulk.op.remove_tax_tag')}</option>
            <option value="set_category">{t('bulk.op.set_category')}</option>
          </select>
          {kind === 'set_tax_tag' && (
            <select
              className="fld"
              aria-label={t('bulk.tag')}
              value={tag}
              data-testid="bulk-tag"
              onChange={(e) => setTag(e.target.value as TaxTag)}
            >
              {TAX_TAGS.map((x) => (
                <option key={x} value={x}>
                  {tm(`tag.${x}`)}
                </option>
              ))}
            </select>
          )}
          {kind === 'set_category' && (
            <CategorySelect
              cats={cats}
              value={category}
              onChange={setCategory}
              placeholder={t('bulk.category')}
              testId="bulk-category"
            />
          )}
          <button
            type="button"
            className="btn pri"
            disabled={!ready || run.isPending}
            data-testid="bulk-apply"
            onClick={() => run.mutate()}
          >
            {t('bulk.apply', { n: selected.length })}
          </button>
          <button type="button" className="btn ghost" onClick={onClear} data-testid="bulk-clear">
            {t('bulk.clear')}
          </button>
        </>
      ) : (
        <span className="muted small">{t('bulk.none')}</span>
      )}
      {last && (
        <span className="small grow" role="status" data-testid="bulk-result">
          {last.undone
            ? t('bulk.undone', {
                n: last.undone.changed,
                skipped: last.undone.forbidden + last.undone.locked,
              })
            : [
                t('bulk.done', { n: last.run.changed }),
                last.run.unchanged > 0 ? t('bulk.skip.unchanged', { n: last.run.unchanged }) : '',
                last.run.locked > 0 ? t('bulk.skip.locked', { n: last.run.locked }) : '',
                last.run.split > 0 ? t('bulk.skip.split', { n: last.run.split }) : '',
                last.run.forbidden > 0 ? t('bulk.skip.forbidden', { n: last.run.forbidden }) : '',
              ]
                .filter(Boolean)
                .join(' · ')}{' '}
          {!last.undone && last.run.changed > 0 && (
            <button
              type="button"
              className="btn ghost"
              disabled={undo.isPending}
              data-testid="bulk-undo"
              onClick={() => undo.mutate({ id: last.run.runId })}
            >
              {t('bulk.undo')}
            </button>
          )}
        </span>
      )}
      {(run.isError || undo.isError) && (
        <div className="notice error ops-full" role="alert">
          {errorText(run.error ?? undo.error)}
        </div>
      )}
    </section>
  )
}
