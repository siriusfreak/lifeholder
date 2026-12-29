import './categories.css'
import { create } from '@bufbuild/protobuf'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient, useMutation as useTaskMutation } from '@tanstack/react-query'
import { useState } from 'react'
import { Link } from 'react-router'
import { listScope } from '../../api/listScope.ts'
import { enumName } from '../../api/restShape.ts'
import { useRpcClient } from '../../api/rpcClient.ts'
import { useScope } from '../../app/scope.tsx'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  CategoryService,
  ReviewItemReason,
  ReviewItemReasonSchema,
  ReviewItemSchema,
} from '../../gen/lifeholder/finance/v1/categories_pb.ts'
import { RuleOp, RuleStatus } from '../../gen/lifeholder/finance/v1/finance_pb.ts'
import { TransactionService } from '../../gen/lifeholder/finance/v1/transactions_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { ReviewGroup, ReviewItem } from './categoriesApi.ts'
import { type CT, catMessages } from './categoriesI18n.ts'
import { invalidateFinance, type Transaction } from './financeApi.ts'
import { messages } from './i18n.ts'
import { bookingPeriod, moneyHref } from './links.ts'
import { Amount, type Categories, CategorySelect, useCategories, useErrorText } from './shared.tsx'

// Groups shown at first and per «show more»: all of them at once made a page tens of thousands of
// pixels tall.
export const GROUP_PAGE = 20
// Hidden transactions of one group loaded per «show more» (one request each).
export const ITEM_PAGE = 20

// reviewItemFromTx turns a transaction loaded on demand into a row of its group.
export function reviewItemFromTx(tx: Transaction): ReviewItem {
  return create(ReviewItemSchema, {
    id: tx.id,
    bookingDate: tx.bookingDate,
    amount: tx.amount,
    name: tx.displayName || tx.counterparty,
    purpose: tx.purpose,
    accountName: tx.accountName,
    reason: tx.needsReview
      ? ReviewItemReason.REVIEW
      : tx.category
        ? ReviewItemReason.LOW_CONFIDENCE
        : ReviewItemReason.UNCATEGORISED,
    shared: tx.visibility === Visibility.HOUSEHOLD,
    isMine: tx.isMine,
    category: tx.category,
    categoryConfidence: tx.categoryConfidence,
  })
}

const reasonName = (r: ReviewItemReason) => enumName(ReviewItemReasonSchema, r)

// hiddenIds are the group's transactions not shown yet, in the group's order.
export function hiddenIds(g: Pick<ReviewGroup, 'ids'>, shown: readonly { id: string }[]): string[] {
  const seen = new Set(shown.map((x) => x.id))
  return g.ids.filter((id) => !seen.has(id))
}

// «Проверка категорий», a kind of the «На проверке» queue (?kind=groups): what nobody is sure of,
// grouped by merchant, one decision per group.
export function CategoryReviewTab() {
  const t = useT(catMessages)
  const tm = useT(messages)
  const errorText = useErrorText(tm)
  const { scope } = useScope()
  const cats = useCategories()
  const [low, setLow] = useState(true)
  // The group leaves the queue once decided: its outcome is shown here.
  const [done, setDone] = useState<string | null>(null)
  const [shownGroups, setShownGroups] = useState(GROUP_PAGE)
  const q = useQuery(CategoryService.method.categoryReview, { scope: listScope[scope], low })
  return (
    <section className="card" aria-labelledby="catq-title" data-testid="cat-queue">
      <h2 id="catq-title">{t('cat.queue.title')}</h2>
      <p className="muted small">{t('cat.queue.intro')}</p>
      <label className="field">
        <input
          type="checkbox"
          checked={low}
          data-testid="cat-queue-low"
          onChange={(e) => setLow(e.target.checked)}
        />
        {t('cat.queue.low')}
      </label>
      {done && (
        <p className="notice" role="status" data-testid="cat-group-done">
          {done}
        </p>
      )}
      {q.isPending ? (
        <p className="muted small">{t('cat.queue.loading')}</p>
      ) : q.isError ? (
        <div className="notice error" role="alert">
          {t('cat.queue.error', { reason: errorText(q.error) })}
        </div>
      ) : q.data.groups.length === 0 ? (
        <p className="muted small cat-flush" data-testid="cat-queue-empty">
          {t('cat.queue.empty')}
        </p>
      ) : (
        <>
          <p className="muted small" data-testid="cat-queue-counts">
            {t('cat.queue.counts', {
              n: q.data.total,
              review: q.data.review,
              pending: q.data.uncategorised,
              low: q.data.lowConfidence,
            })}
          </p>
          <ul className="cat-groups">
            {q.data.groups.slice(0, shownGroups).map((g) => (
              <GroupCard key={g.key} g={g} t={t} cats={cats} onDone={setDone} />
            ))}
          </ul>
          {q.data.groups.length > shownGroups && (
            <button
              type="button"
              className="btn"
              data-testid="cat-groups-more"
              onClick={() => setShownGroups((n) => n + GROUP_PAGE)}
            >
              {t('cat.queue.moreGroups', {
                n: Math.min(GROUP_PAGE, q.data.groups.length - shownGroups),
                left: q.data.groups.length - shownGroups,
              })}
            </button>
          )}
          {q.data.truncated && <p className="muted xsmall">{t('cat.queue.truncated')}</p>}
        </>
      )}
    </section>
  )
}

function GroupCard({
  g,
  t,
  cats,
  onDone,
}: {
  g: ReviewGroup
  t: CT
  cats: Categories
  onDone: (message: string) => void
}) {
  const txs = useRpcClient(TransactionService)
  const tm = useT(messages)
  const errorText = useErrorText(tm)
  const { fmt } = useLocale()
  const queryClient = useQueryClient()
  // The queue sends the first few transactions of a group; the rest load here before you apply
  // a category to all of them.
  const [extra, setExtra] = useState<ReviewItem[]>([])
  const shown = [...g.items, ...extra]
  const hidden = hiddenIds(g, shown)
  const more = useTaskMutation({
    mutationFn: async () => {
      const got = await Promise.all(
        hidden.slice(0, ITEM_PAGE).map((id) => txs.getTransaction({ id })),
      )
      return got.flatMap((r) => (r.transaction ? [reviewItemFromTx(r.transaction)] : []))
    },
    onSuccess: (items) => setExtra((prev) => [...prev, ...items]),
  })
  const [category, setCategory] = useState(g.suggestedCategory ?? '')
  const canRule = Boolean(g.ruleField && g.ruleValue)
  const [asRule, setAsRule] = useState(canRule && g.count > 1)
  const [shared, setShared] = useState(false)
  const [retro, setRetro] = useState(false)
  const recategorize = useMutation(CategoryService.method.recategorize, {
    onSuccess: (res) => {
      let msg = `${g.label}: ${t('cat.group.done', { changed: res.changed, skipped: res.skipped })}`
      if (res.rule?.status === RuleStatus.ACTIVE)
        msg += ` ${t('cat.group.ruleDone', { n: res.ruleApplied })}`
      if (res.rule?.status === RuleStatus.SUGGESTED) msg += ` ${t('cat.group.suggested')}`
      onDone(msg)
    },
    onSettled: () => invalidateFinance(queryClient),
  })
  const apply = {
    isPending: recategorize.isPending,
    isError: recategorize.isError,
    error: recategorize.error,
    data: recategorize.data,
    mutate: () =>
      recategorize.mutate({
        ids: g.ids,
        category,
        ...(asRule && g.ruleField && g.ruleValue
          ? {
              rule: {
                field: g.ruleField,
                op: RuleOp.EQUALS,
                value: g.ruleValue,
                visibility: shared ? Visibility.HOUSEHOLD : Visibility.PRIVATE,
              },
              applyToExisting: retro,
            }
          : {}),
      }),
  }
  return (
    <li className="cat-group" data-testid="cat-group">
      <div className="cat-group-head">
        <div className="grow">
          <strong data-testid="cat-group-label">{g.label}</strong>
          <div className="muted xsmall">
            {t('cat.group.count', { n: g.count })}
            {g.reviewCount > 0 && ` · ${t('cat.group.review', { n: g.reviewCount })}`}
            {g.lowCount > 0 && ` · ${t('cat.group.low', { n: g.lowCount })}`}
            {' · '}
            {g.firstDate === g.lastDate
              ? fmt.date(g.firstDate)
              : `${fmt.date(g.firstDate)} – ${fmt.date(g.lastDate)}`}
            {g.accounts.length > 0 && ` · ${g.accounts.join(', ')}`}
          </div>
        </div>
        <Amount amount={g.total?.amount ?? '0'} currency={g.total?.currency ?? 'EUR'} />
      </div>
      <ul className="money-rows cat-items">
        {shown.map((it) => (
          <ItemRow key={it.id} it={it} t={t} cats={cats} />
        ))}
      </ul>
      {hidden.length > 0 && (
        <button
          type="button"
          className="btn ghost sm"
          disabled={more.isPending}
          data-testid="cat-group-more"
          onClick={() => more.mutate()}
        >
          {t('cat.group.more', { n: Math.min(ITEM_PAGE, hidden.length), left: hidden.length })}
        </button>
      )}
      {more.isError && (
        <div className="notice error" role="alert">
          {t('cat.queue.error', { reason: errorText(more.error) })}
        </div>
      )}
      <div className="money-actions cat-group-actions">
        <CategorySelect
          cats={cats}
          value={category}
          placeholder={t('cat.choose')}
          testId="cat-group-category"
          onChange={setCategory}
        />
        {canRule && (
          <label className="field">
            <input
              type="checkbox"
              checked={asRule}
              data-testid="cat-group-rule"
              onChange={(e) => setAsRule(e.target.checked)}
            />
            {t('cat.group.makeRule')}
          </label>
        )}
        {asRule && canRule && (
          <>
            <label className="field">
              <input
                type="checkbox"
                checked={shared}
                onChange={(e) => setShared(e.target.checked)}
              />
              {t('cat.group.shared')}
            </label>
            <label className="field">
              <input
                type="checkbox"
                checked={retro}
                data-testid="cat-group-retro"
                onChange={(e) => setRetro(e.target.checked)}
              />
              {t('cat.group.retro')}
            </label>
          </>
        )}
        <button
          type="button"
          className="btn pri"
          disabled={!category || apply.isPending}
          data-testid="cat-group-apply"
          onClick={() => apply.mutate()}
        >
          {t('cat.group.apply', { n: g.ids.length })}
        </button>
      </div>
      {apply.isError && (
        <div className="notice error" role="alert">
          {t('cat.group.failed', { reason: errorText(apply.error) })}
        </div>
      )}
    </li>
  )
}

function ItemRow({ it, t, cats }: { it: ReviewItem; t: CT; cats: Categories }) {
  const { fmt } = useLocale()
  const { scope } = useScope()
  const reason = reasonName(it.reason)
  return (
    <li data-testid="cat-item">
      <div className="grow">
        <Link
          className="tx-pick"
          to={moneyHref({ tx: it.id, period: bookingPeriod(it.bookingDate) }, scope)}
        >
          {it.name || it.purpose}
        </Link>
        <div className="muted xsmall">
          {fmt.date(it.bookingDate)} · {it.accountName}
          {it.purpose ? ` · ${it.purpose}` : ''}
          {it.shared ? ` · ${t('cat.shared')}` : ''}
          {it.isMine ? '' : ` · ${t('cat.spouse')}`}
        </div>
      </div>
      <span
        className={`chip ${reason === 'low_confidence' ? 'teal' : 'amber'}`}
        data-testid="cat-item-reason"
      >
        {t(`cat.reason.${reason}` as Parameters<CT>[0])}
        {it.category ? ` · ${cats.name(it.category)}` : ''}
        {it.categoryConfidence != null ? ` · ${Math.round(it.categoryConfidence * 100)}%` : ''}
      </span>
      <Amount amount={it.amount?.amount ?? '0'} currency={it.amount?.currency ?? 'EUR'} />
    </li>
  )
}
