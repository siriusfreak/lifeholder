import { useMutation } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { type Ref, useMemo, useRef, useState } from 'react'
import type { Transaction } from '../../../gen/lifeholder/finance/v1/finance_pb.ts'
import {
  type BulkEditTransactionsResponse,
  BulkOpKind,
} from '../../../gen/lifeholder/finance/v1/transactions_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { INTL_LOCALE } from '../../../i18n/format.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { Amount } from '../../../ui/kit/Amount.tsx'
import { BulkBar } from '../../../ui/kit/BulkBar.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { Dialog } from '../../../ui/kit/Dialog.tsx'
import { toast, useUndo } from '../../../ui/kit/Toast.tsx'
import { Checkbox } from '../../../ui/kit/Toggle.tsx'
import { invalidateFinance } from '../financeApi.ts'
import { useDayLabel, withYearFor } from '../parts/dayLabel.ts'
import { groupByDay, sumOf } from '../parts/days.ts'
import { amountOf, TransactionService, txTitle } from '../queries.ts'
import { type Categories, CategorySelect } from '../shared.tsx'
import { txMessages } from '../txMessages.ts'
import { queueMessages } from './messages.ts'
import s from './ReviewQueue.module.css'

export interface UncategorizedProps {
  items: readonly Transaction[]
  total: number
  cats: Categories
  cursorId: string | null
  selected: ReadonlySet<string>
  onToggle: (id: string) => void
  onOpen: (id: string) => void
  onCursor: (id: string) => void
  onSkip: (ids: readonly string[]) => void
  onClear: () => void
  more: { has: boolean; loading: boolean; load: () => void }
  // The queue's one decider, shared with its ⌘↵.
  decide: Decide
  listRef?: Ref<HTMLDivElement>
}

// «Без категории» of money/money-review.html: the bookings waiting for a category, by day with the
// day's sum (direction B), each with its suggestion one press away («Принять») or a category to
// pick; narrow containers turn the rows into cards with big decision buttons (direction C, 44 px).
// The selection (X) is settled in one go from the bulk bar: the suggestions, another category, or
// skipped for now.
export function Uncategorized(props: UncategorizedProps) {
  const { items, total, cats, cursorId, selected, onToggle, onOpen, onCursor, more, decide } = props
  const t = useT(queueMessages)
  const tt = useT(txMessages)
  const { locale } = useLocale()
  const days = useMemo(() => groupByDay(items, more.has), [items, more.has])
  // The queue reaches back over years: «15 декабря» of last year needs its year.
  const withYear = useMemo(() => withYearFor(items.map((x) => x.bookingDate)), [items])
  const dayLabel = useDayLabel(withYear)
  const fmtShort = useMemo(
    () =>
      new Intl.DateTimeFormat(INTL_LOCALE[locale], {
        day: '2-digit',
        month: '2-digit',
        ...(withYear ? { year: '2-digit' as const } : {}),
      }),
    [locale, withYear],
  )
  // The row under the cursor is the tab stop; once it is decided and gone, the first row is.
  const tabStop = items.some((x) => x.id === cursorId) ? cursorId : (items[0]?.id ?? null)
  const [choosing, setChoosing] = useState<readonly Transaction[] | null>(null)
  const chosen = items.filter((x) => selected.has(x.id))
  return (
    <section className={s.section} aria-labelledby="uncat-title" data-testid="queue-uncategorized">
      <header className={s.sectionHead}>
        <h2 id="uncat-title" className={s.sectionTitle}>
          {t('uncat.title')}
          <span className={s.count}>{total}</span>
        </h2>
        <span className={s.sectionHint}>{t('uncat.hint')}</span>
      </header>
      <div className={s.grid}>
        <div className={s.cols} aria-hidden="true">
          <span />
          <span>{t('uncat.col.date')}</span>
          <span>{t('uncat.col.name')}</span>
          <span>{t('uncat.col.suggestion')}</span>
          <span className={s.right}>{t('uncat.col.amount')}</span>
          <span className={s.right}>{t('uncat.col.decision')}</span>
        </div>
        <div ref={props.listRef} className={s.list}>
          {days.map((d) => {
            const date = new Date(`${d.date}T00:00:00`)
            return (
              <section key={d.date} className={s.day} aria-label={dayLabel(d.date)}>
                <div className={s.dayHead}>
                  <span>{dayLabel(d.date)}</span>
                  <span className={s.dayCount}>
                    {d.items.length}
                    {d.partial ? '+' : ''}
                  </span>
                  <span className={s.daySum} title={d.partial ? tt('day.partialHint') : undefined}>
                    <Amount value={d.sum} currency={d.currency} sign="always" tone="muted" />
                    {d.partial && ` ${tt('day.partial')}`}
                  </span>
                </div>
                <ul className={s.rows}>
                  {d.items.map((tx) => {
                    const name = txTitle(tx)
                    const a = amountOf(tx)
                    const suggestion = tx.suggestedCategory ?? ''
                    return (
                      <li
                        key={tx.id}
                        className={s.row}
                        data-cursor={cursorId === tx.id ? '' : undefined}
                        data-selected={selected.has(tx.id) ? '' : undefined}
                        data-testid="queue-row"
                      >
                        <span className={s.check}>
                          <Checkbox
                            aria-label={t('uncat.select', { name })}
                            isSelected={selected.has(tx.id)}
                            onChange={() => onToggle(tx.id)}
                          />
                        </span>
                        <span className={s.date}>{fmtShort.format(date)}</span>
                        <span className={s.name}>
                          <button
                            type="button"
                            className={s.open}
                            data-id={tx.id}
                            data-tx-row={tx.id}
                            data-testid="queue-open"
                            tabIndex={tabStop === tx.id ? 0 : -1}
                            onFocus={() => onCursor(tx.id)}
                            onClick={() => onOpen(tx.id)}
                          >
                            {name}
                          </button>
                          <span className={s.sub}>{tx.purpose || tx.accountName}</span>
                        </span>
                        <span className={s.suggestion}>
                          {suggestion ? (
                            <span className={s.cat} title={cats.german(suggestion)}>
                              {cats.name(suggestion)}
                            </span>
                          ) : (
                            <span className={s.none}>{t('uncat.none')}</span>
                          )}
                        </span>
                        <span className={s.amount}>
                          <Amount value={a.amount} currency={a.currency} sign="always" />
                        </span>
                        <span className={s.decision}>
                          {suggestion ? (
                            <>
                              <Button
                                size="sm"
                                variant="pri"
                                aria-label={t('uncat.acceptName', {
                                  category: cats.name(suggestion),
                                  name,
                                })}
                                isDisabled={decide.busy}
                                data-testid="queue-accept"
                                onPress={() => void decide.accept([tx])}
                              >
                                {t('uncat.accept')}
                              </Button>
                              <Button
                                size="sm"
                                variant="ghost"
                                data-testid="queue-other"
                                onPress={() => setChoosing([tx])}
                              >
                                {t('uncat.other')}
                              </Button>
                            </>
                          ) : (
                            <Button
                              size="sm"
                              data-testid="queue-choose"
                              onPress={() => setChoosing([tx])}
                            >
                              {t('uncat.choose')}
                            </Button>
                          )}
                        </span>
                      </li>
                    )
                  })}
                </ul>
              </section>
            )
          })}
        </div>
      </div>
      <div className={s.foot}>
        {more.has && (
          <Button size="sm" isDisabled={more.loading} data-testid="queue-more" onPress={more.load}>
            {t('uncat.more')}
          </Button>
        )}
        <span className={s.shown}>{t('uncat.shown', { n: items.length, total })}</span>
      </div>
      {chosen.length > 0 && (
        <div className={s.dock} data-testid="queue-bulk">
          <BulkBar
            count={chosen.length}
            meta={<SelectionSum items={chosen} />}
            actions={[
              {
                label: t('bulk.accept'),
                primary: true,
                shortcut: '⌘↵',
                isDisabled: decide.busy,
                onPress: () => void decide.accept(chosen).then(props.onClear),
              },
              { label: t('bulk.other'), onPress: () => setChoosing(chosen) },
              {
                label: t('bulk.skip'),
                onPress: () => {
                  props.onSkip(chosen.map((x) => x.id))
                  props.onClear()
                },
              },
            ]}
            onClear={props.onClear}
          />
        </div>
      )}
      <ChooseDialog
        items={choosing}
        cats={cats}
        onClose={() => setChoosing(null)}
        onPick={(category) => {
          const list = choosing ?? []
          setChoosing(null)
          void decide.set(list, category).then(props.onClear)
        }}
      />
    </section>
  )
}

function SelectionSum({ items }: { items: readonly Transaction[] }) {
  const total = sumOf(items)
  return <Amount value={total.sum} currency={total.currency} />
}

function ChooseDialog({
  items,
  cats,
  onClose,
  onPick,
}: {
  items: readonly Transaction[] | null
  cats: Categories
  onClose: () => void
  onPick: (category: string) => void
}) {
  const t = useT(queueMessages)
  const [category, setCategory] = useState('')
  const one = items?.length === 1 ? items[0] : undefined
  return (
    <Dialog
      title={
        one
          ? t('uncat.chooseTitle', { name: txTitle(one) })
          : t('bulk.otherTitle', { n: items?.length ?? 0 })
      }
      isOpen={items !== null}
      onOpenChange={(open) => {
        if (!open) {
          setCategory('')
          onClose()
        }
      }}
      footer={(close) => (
        <>
          <Button variant="ghost" onPress={close}>
            {t('bulk.cancel')}
          </Button>
          <Button
            variant="pri"
            isDisabled={!category}
            data-testid="queue-choose-apply"
            onPress={() => {
              onPick(category)
              setCategory('')
            }}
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
        placeholder={t('uncat.choose')}
        testId="queue-category"
      />
    </Dialog>
  )
}

// useDecide settles bookings: their suggestions (one BulkEditTransactions run per suggested
// category) or one category for all; then the queue and every money view refresh. One decision
// runs at a time (⌘↵ and the buttons share it), and a run can be taken back with «Отменить»
// (UndoBulkRun), also when another category's run of the same decision failed.
export type Decide = ReturnType<typeof useDecide>

export function useDecide(cats: Categories) {
  const t = useT(queueMessages)
  const errorText = useDescribeError()
  const queryClient = useQueryClient()
  const showUndo = useUndo()
  const run = useMutation(TransactionService.method.bulkEditTransactions)
  const one = useMutation(TransactionService.method.categorizeTransaction)
  const undoRun = useMutation(TransactionService.method.undoBulkRun)
  const inflight = useRef(false)
  const [busy, setBusy] = useState(false)

  const once = async (work: () => Promise<void>) => {
    if (inflight.current) return
    inflight.current = true
    setBusy(true)
    try {
      await work()
    } finally {
      inflight.current = false
      setBusy(false)
      await invalidateFinance(queryClient)
    }
  }
  const undoAll = (runIds: readonly string[]) =>
    Promise.allSettled(runIds.map((id) => undoRun.mutateAsync({ id })))
      .then((rs) => {
        const failed = rs.find((r) => r.status === 'rejected')
        if (failed) {
          toast({ message: t('bulk.failed', { reason: errorText(failed.reason) }), tone: 'danger' })
          return
        }
        const n = rs.reduce(
          (sum, r) => sum + (r.status === 'fulfilled' ? (r.value.result?.changed ?? 0) : 0),
          0,
        )
        toast({ message: t('bulk.undone', { n }), tone: 'ok' })
      })
      .finally(() => void invalidateFinance(queryClient))
  // settle reports the runs of one decision: what changed, what had no suggestion, what failed,
  // and an undo for every run that changed something.
  const settle = (
    results: readonly PromiseSettledResult<BulkEditTransactionsResponse>[],
    left: number,
  ) => {
    const done = results.flatMap((r) =>
      r.status === 'fulfilled' && r.value.result ? [r.value.result] : [],
    )
    const changed = done.reduce((n, r) => n + r.changed, 0)
    const runIds = done.filter((r) => r.changed > 0).map((r) => r.runId)
    const failed = results.find((r) => r.status === 'rejected')
    const detail = left > 0 ? t('bulk.noSuggestion', { n: left }) : undefined
    if (failed) {
      toast({
        message:
          changed > 0
            ? t('bulk.partial', { n: changed, reason: errorText(failed.reason) })
            : t('bulk.failed', { reason: errorText(failed.reason) }),
        ...(detail ? { detail } : {}),
        tone: 'danger',
        ...(runIds.length > 0
          ? { actions: [{ label: t('bulk.undo'), onAction: () => void undoAll(runIds) }] }
          : {}),
      })
    } else if (runIds.length > 0) {
      showUndo({
        message: t('bulk.done', { n: changed }),
        ...(detail ? { detail } : {}),
        undo: () => void undoAll(runIds),
      })
    } else {
      toast({ message: t('bulk.done', { n: 0 }), ...(detail ? { detail } : {}), tone: 'info' })
    }
  }

  const setOne = async (tx: Transaction, category: string) => {
    try {
      await one.mutateAsync({ id: tx.id, category })
      toast({ message: t('uncat.accepted', { name: cats.name(category) }), tone: 'ok' })
    } catch (err) {
      toast({ message: t('bulk.failed', { reason: errorText(err) }), tone: 'danger' })
    }
  }
  const set = (items: readonly Transaction[], category: string) =>
    once(async () => {
      const [first] = items
      if (items.length === 1 && first) return setOne(first, category)
      const r = await Promise.allSettled([
        run.mutateAsync({
          ids: items.map((x) => x.id),
          op: { kind: BulkOpKind.SET_CATEGORY, category },
        }),
      ])
      settle(r, 0)
    })
  const accept = (items: readonly Transaction[]) => {
    const by = new Map<string, string[]>()
    let left = 0
    for (const tx of items) {
      const c = tx.suggestedCategory
      if (!c) {
        left++
        continue
      }
      by.set(c, [...(by.get(c) ?? []), tx.id])
    }
    // Nothing to accept: say so rather than do nothing.
    if (by.size === 0) {
      toast({ message: t('bulk.nothing'), tone: 'info' })
      return Promise.resolve()
    }
    return once(async () => {
      const [first] = items
      const [only] = by
      if (items.length === 1 && first && only) return setOne(first, only[0])
      const r = await Promise.allSettled(
        [...by].map(([category, ids]) =>
          run.mutateAsync({ ids, op: { kind: BulkOpKind.SET_CATEGORY, category } }),
        ),
      )
      settle(r, left)
    })
  }
  return { accept, set, busy }
}
