import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { lazy, Suspense, useLayoutEffect, useMemo, useState } from 'react'
import { useForm } from 'react-hook-form'
import { Link } from 'react-router'
import { applyViolations } from '../../../api/violations.ts'
import { useScope } from '../../../app/scope.tsx'
import { CommentsSection } from '../../../components/comments/index.ts'
import { HistoryList } from '../../../components/history/index.ts'
import {
  type Account,
  CategorySource,
  type Rule,
  RuleStatus,
  type Transaction,
} from '../../../gen/lifeholder/finance/v1/finance_pb.ts'
import { CategorizeTransactionRequestSchema } from '../../../gen/lifeholder/finance/v1/transactions_pb.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { Amount } from '../../../ui/kit/Amount.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { Chip } from '../../../ui/kit/Chip.tsx'
import { Kbd } from '../../../ui/kit/Kbd.tsx'
import { protoResolver } from '../../../ui/kit/protoForm.ts'
import { RecordDrawer, type RecordTab } from '../../../ui/kit/RecordDrawer.tsx'
import { monthName, type PeriodValue, periodContains, periodParam } from '../../../ui/period.ts'
import { CategoryWhy } from '../CategoryWhy.tsx'
import { type ScopeResult, useCatScopeApi } from '../catscope/api.ts'
import { CategoryScope, type ScopeChoice, ScopeDone } from '../catscope/CategoryScope.tsx'
import { invalidateFinance, TAX_TAGS, type TaxTag } from '../financeApi.ts'
import { useHiddenLabel } from '../hideMessages.ts'
import { messages } from '../i18n.ts'
import { moneyHref } from '../links.ts'
import { TxLockSection } from '../ops/TxLockSection.tsx'
import {
  amountOf,
  CategoryService,
  isDebit,
  isShared,
  sourceName,
  TransactionService,
  tagName,
  txSourceName,
  txTitle,
} from '../queries.ts'
import { restTx } from '../restBridge.ts'
import { accountShort, type Categories, CategorySelect, useErrorText } from '../shared.tsx'
import { TxSplitSection } from '../split/TxSplitSection.tsx'
import { TxStorySection } from '../stories/TxStorySection.tsx'
import { txMessages } from '../txMessages.ts'
import s from './TxDrawer.module.css'
import { TxHide } from './TxHide.tsx'
import { TxPair } from './TxPair.tsx'
import { TxReceipts } from './TxReceipts.tsx'
import { ReceiptSuggestion, RuleSuggestion, ruleText } from './TxSuggestions.tsx'

export type TxTab = 'main' | 'receipts' | 'split' | 'history' | 'comments'

// «Konto …2051», without doubling the suffix when the name already carries it.
export function accountLabel(a: { name: string; iban?: string | null | undefined }): string {
  const short = accountShort(a)
  return a.name === short || a.name.includes(short) ? a.name : `${a.name} ${short}`
}

interface CatValues {
  category: string
  taxTag: TaxTag | ''
}

// What a correction left to say: the server's suggested rule, a scoped save's result, or «saved».
interface After {
  suggested: Rule | null
  scoped: ScopeResult | null
  saved: boolean
}

const NOTHING: After = { suggested: null, scoped: null, saved: false }

export interface TxDrawerProps {
  txId: string | null
  // The list the booking was opened from, in order: J/K and the arrows move through it.
  ids: readonly string[]
  // Bookings already loaded (the list's rows); any other one is fetched.
  items?: readonly Transaction[]
  // More pages exist beyond items: the position reads «3 из 200+», not a false total.
  hasMore?: boolean
  // While the list loads, the booking is probably in it: no separate fetch yet.
  listPending?: boolean
  cats: Categories
  accounts: ReadonlyMap<string, Account>
  period?: PeriodValue | undefined
  onPeriod?: (v: PeriodValue) => void
  onMove: (id: string) => void
  onClose: () => void
  returnFocusTo: () => HTMLElement | null
}

// «Зарплата»: the payslip a salary credit pays out, from «Доходы» (its code loads when a credit
// opens, not with the money hub).
const TxSalary = lazy(() =>
  import('../../payroll/TxSalary.tsx').then((m) => ({ default: m.TxSalary })),
)

// The category sources the history may name (internal/finance: categorized_by).
const CATEGORY_SOURCES = [
  'rule',
  'merchant',
  'user_rule',
  'knn',
  'llm',
  'user',
  'pair',
  'story',
  'split',
] as const

// The booking's RecordDrawer (?open=transaction:<id>): the head, then Основное (category, tax tag,
// the suggestions «Похоже на счёт» and «Сделать правилом», links, the statement), Чеки, Разделение,
// История and Комментарии in place of the old drawer's twelve sections; the lock and «outside the
// period» above the tabs. The booking comes from the loaded list when it is there, else from
// GetTransaction, so a citation opens any date.
export function TxDrawer({
  txId,
  ids,
  items = [],
  hasMore = false,
  listPending = false,
  cats,
  accounts,
  period,
  onPeriod,
  onMove,
  onClose,
  returnFocusTo,
}: TxDrawerProps) {
  const t = useT(txMessages)
  const tm = useT(messages)
  const { fmt, locale } = useLocale()
  const { scope } = useScope()
  const queryClient = useQueryClient()
  const errorText = useErrorText(tm)
  const hiddenLabel = useHiddenLabel()
  const index = txId ? ids.indexOf(txId) : -1
  const listed = txId ? items.find((x) => x.id === txId) : undefined
  const fetched = useQuery(
    TransactionService.method.getTransaction,
    { id: txId ?? '' },
    { enabled: txId !== null && !listed && !listPending },
  )
  const tx = listed ?? fetched.data?.transaction
  const prev = index > 0 ? ids[index - 1] : undefined
  const next = index >= 0 ? ids[index + 1] : undefined
  const [tab, setTab] = useState<TxTab>('main')

  // The category form, kept across tabs and reset for each booking (J/K move to the next one).
  const form = useForm<CatValues>({
    defaultValues: { category: '', taxTag: '' },
    resolver: protoResolver(CategorizeTransactionRequestSchema, (v: CatValues) => ({
      id: tx?.id ?? '',
      category: v.category,
      taxTag: v.taxTag,
    })),
  })
  const [after, setAfter] = useState<After>(NOTHING)
  const [scopeChoice, setScopeChoice] = useState<ScopeChoice | null>(null)
  const [tagTouched, setTagTouched] = useState(false)
  const shownId = tx?.id
  const txCategory = tx?.category
  const txTag = tagName(tx?.taxTag)
  // A new booking starts clean. The same booking refetched after a save (its category is
  // now the saved one) only refreshes the form: the offer to make it a rule stays.
  useLayoutEffect(() => {
    if (shownId === undefined) return
    setAfter(NOTHING)
    setScopeChoice(null)
    setTagTouched(false)
  }, [shownId])
  useLayoutEffect(() => {
    if (shownId === undefined) return
    form.reset({ category: txCategory ?? '', taxTag: txTag ?? '' })
  }, [shownId, txCategory, txTag, form])

  const categorize = useMutation(TransactionService.method.categorizeTransaction)
  const activate = useMutation(CategoryService.method.updateRule, {
    onSuccess: () => setAfter((a) => ({ ...a, suggested: null })),
    onSettled: () => void invalidateFinance(queryClient),
  })
  const catApi = useCatScopeApi()
  const category = form.watch('category')
  const isSplit = tx?.categorySource === CategorySource.SPLIT
  const canSave = !!tx && !!category && !(isSplit && category === tx.category)

  const save = form.handleSubmit(async (v) => {
    if (!tx || !canSave) return
    try {
      if (scopeChoice) {
        const res = await catApi.categorizeScoped(tx.id, {
          category: v.category,
          scope: scopeChoice.scope,
          taxTag: v.taxTag,
          neverAuto: scopeChoice.neverAuto,
        })
        setScopeChoice(null)
        setAfter({ suggested: null, scoped: res, saved: false })
      } else {
        const res = await categorize.mutateAsync({
          id: tx.id,
          category: v.category,
          taxTag: v.taxTag,
        })
        setAfter({ suggested: res.suggestedRule ?? null, scoped: null, saved: true })
      }
    } catch (err) {
      if (!applyViolations(err, (name, e) => form.setError(name as keyof CatValues, e)))
        form.setError('root', { type: 'server', message: errorText(err) })
    } finally {
      void invalidateFinance(queryClient)
    }
  })

  const rest = useMemo(() => (tx ? restTx(tx) : null), [tx])
  // The «История» tab in words: a category by its name, where it came from and the tag, not
  // «shopping.online» or «merchant» (the confidence is a percentage in history/format.ts).
  const historyValue = (column: string, value: string): string | undefined => {
    switch (column) {
      case 'category':
      case 'category_key':
        return cats.name(value) || undefined
      case 'category_source':
        return (CATEGORY_SOURCES as readonly string[]).includes(value)
          ? tm(`source.${value as (typeof CATEGORY_SOURCES)[number]}`)
          : undefined
      case 'tax_tag':
        return (TAX_TAGS as readonly string[]).includes(value)
          ? tm(`tag.${value as TaxTag}`)
          : undefined
    }
    return undefined
  }

  if (!tx || !rest) {
    return (
      <RecordDrawer
        open={txId !== null}
        onClose={onClose}
        kind={t('drawer.kind')}
        icon="card"
        returnFocusTo={returnFocusTo}
        testId="tx-detail"
        closeTestId="tx-drawer-close"
        status={
          fetched.isError ? (
            <p className="notice error" role="alert" data-testid="tx-not-found">
              {tm('drawer.notFound')}
            </p>
          ) : (
            <p className={s.meta}>{tm('drawer.loading')}</p>
          )
        }
      />
    )
  }

  const who = tx.merchant || tx.counterparty
  const a = amountOf(tx)
  const account = accounts.get(tx.accountId)
  const accName = account ? accountLabel(account) : tx.accountName
  const outside = period && !periodContains(period, tx.bookingDate)
  const [y, m] = tx.bookingDate.split('-').map(Number) as [number, number]
  const source = sourceName(tx)
  const confidence = tx.categoryConfidence
  const tag = form.watch('taxTag')
  const debit = isDebit(tx)
  const pickCategory = (c: string) => {
    form.setValue('category', c, { shouldDirty: true })
    // The tag follows the category until the person picks one: a changed category must not keep
    // the old category's tag (a merchant-wide rule would spread «Werbungskosten» onto private
    // shopping, §9.66).
    if (!tagTouched) form.setValue('taxTag', c === tx.category ? (tagName(tx.taxTag) ?? '') : '')
  }

  const main = (
    // biome-ignore lint/a11y/noStaticElementInteractions: ⌘/Ctrl+Enter saves from anywhere in the tab.
    <div
      className={s.tab}
      onKeyDown={(e) => {
        if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
          e.preventDefault()
          void save()
        }
      }}
    >
      <ReceiptSuggestion tx={tx} />
      <form
        id={`tx-form-${tx.id}`}
        className={s.form}
        onSubmit={(e) => {
          e.preventDefault()
          void save()
        }}
      >
        <div className={s.field}>
          <label className={s.label} htmlFor={`tx-cat-${tx.id}`}>
            {t('form.category')}
          </label>
          <div className={s.row}>
            <CategorySelect
              id={`tx-cat-${tx.id}`}
              cats={cats}
              value={category}
              placeholder={tm('review.choose')}
              testId="tx-category"
              onChange={pickCategory}
            />
          </div>
          <div className={s.row}>
            {source && (
              <span data-testid="tx-source">
                <Chip tone="accent">
                  {tm(`source.${source}` as Parameters<typeof tm>[0])}
                  {confidence !== undefined && tx.categorySource !== CategorySource.USER
                    ? ` · ${tm('detail.confidence', { pct: Math.round(confidence * 100) })}`
                    : ''}
                </Chip>
              </span>
            )}
            {!tx.category && tx.suggestedCategory && category !== tx.suggestedCategory && (
              <Button
                size="sm"
                variant="ghost"
                data-testid="tx-take-suggestion"
                onPress={() => tx.suggestedCategory && pickCategory(tx.suggestedCategory)}
              >
                {tm('detail.takeSuggested', { category: cats.name(tx.suggestedCategory) })}
              </Button>
            )}
          </div>
          {form.formState.errors.category && (
            <span className={s.error}>{ruleText(t, form.formState.errors.category.type)}</span>
          )}
        </div>
        <div className={s.field}>
          <label className={s.label} htmlFor={`tx-tag-${tx.id}`}>
            {t('form.tag')}
          </label>
          <select
            id={`tx-tag-${tx.id}`}
            className="fld"
            value={tag}
            data-testid="tx-tag"
            onChange={(e) => {
              setTagTouched(true)
              form.setValue('taxTag', e.target.value as TaxTag | '', { shouldDirty: true })
            }}
          >
            <option value="">{tm('detail.tagDefault')}</option>
            {TAX_TAGS.map((x) => (
              <option key={x} value={x}>
                {tm(`tag.${x}`)}
              </option>
            ))}
          </select>
          {form.formState.errors.taxTag && (
            <span className={s.error}>{ruleText(t, form.formState.errors.taxTag.type)}</span>
          )}
        </div>
      </form>
      {who && (
        <CategoryScope
          tx={rest}
          category={category}
          cats={cats}
          value={scopeChoice}
          onChange={setScopeChoice}
        />
      )}
      <TxHide tx={tx} account={account} />
      <CategoryWhy txId={tx.id} cats={cats} />
      {after.saved && !after.suggested && (
        <p className={s.meta} role="status">
          {tm('detail.saved')}
        </p>
      )}
      {after.scoped && (
        <ScopeDone result={after.scoped} who={after.scoped.rule ? (who ?? '') : ''} />
      )}
      {after.suggested && (
        <div className="notice" data-testid="tx-suggestion">
          <span className={s.grow}>
            {tm('detail.suggestion', { who, category: cats.name(after.suggested.category) })}
          </span>
          <Button
            size="sm"
            isDisabled={activate.isPending}
            data-testid="tx-accept-rule"
            onPress={() =>
              after.suggested &&
              activate.mutate({ id: after.suggested.id, status: RuleStatus.ACTIVE })
            }
          >
            {tm('detail.acceptRule')}
          </Button>
        </div>
      )}
      {(form.formState.errors.root || activate.isError) && (
        <div className="notice error" role="alert" data-testid="tx-error">
          {tm('detail.failed', {
            reason: form.formState.errors.root?.message ?? errorText(activate.error),
          })}
        </div>
      )}
      <RuleSuggestion tx={tx} category={category} cats={cats} />

      <section className={s.section} aria-label={t('drawer.links')}>
        <h3 className={s.sectionTitle}>{t('drawer.links')}</h3>
        <TxPair tx={tx} />
        {!tx.isTransfer && <TxStorySection txId={tx.id} debit={debit} />}
        {!debit && (
          <Suspense fallback={null}>
            <TxSalary txId={tx.id} />
          </Suspense>
        )}
        <ul className={s.links} data-testid="tx-related">
          {who && (
            <li>
              <Link
                to={moneyHref({ q: who, period: 'all' }, scope)}
                data-testid="tx-same-counterparty"
              >
                {tm('drawer.sameCounterparty', { who })}
              </Link>
            </li>
          )}
          <li>
            <Link
              to={moneyHref(
                { account: tx.accountId, period: period ? periodParam(period) : undefined },
                scope,
              )}
              data-testid="tx-same-account"
            >
              {tm('drawer.sameAccount', { name: accName })}
            </Link>
          </li>
          <li>
            <Link to={moneyHref({ tab: 'accounts', hash: `acc-${tx.accountId}` }, scope)}>
              {tm('drawer.accountSettings')}
            </Link>
          </li>
        </ul>
      </section>

      <section className={s.section} aria-label={t('drawer.statement')}>
        <h3 className={s.sectionTitle}>{t('drawer.statement')}</h3>
        <dl className={s.kv}>
          {tx.purpose && (
            <div>
              <dt>{tm('detail.purpose')}</dt>
              <dd>{tx.purpose}</dd>
            </div>
          )}
          {!tx.counterparty && tx.displayName && (
            <div>
              <dt>{tm('drawer.derivedName')}</dt>
              <dd data-testid="tx-derived-name">
                {tx.displayName}
                {tx.nameSource
                  ? ` · ${tm(`drawer.nameSource.${restNameSource(rest)}` as Parameters<typeof tm>[0])}`
                  : ''}
              </dd>
            </div>
          )}
          {tx.counterpartyIban && (
            <div>
              <dt>{tm('detail.iban')}</dt>
              <dd className={s.num}>{tx.counterpartyIban}</dd>
            </div>
          )}
          {tx.valueDate && (
            <div>
              <dt>{tm('drawer.valueDate')}</dt>
              <dd className={s.num}>{fmt.date(tx.valueDate)}</dd>
            </div>
          )}
          <div>
            <dt>{tm('drawer.source')}</dt>
            <dd>{tm(`txsource.${txSourceName(tx)}` as Parameters<typeof tm>[0])}</dd>
          </div>
        </dl>
      </section>
    </div>
  )

  const tabs: RecordTab<TxTab>[] = [
    { id: 'main', label: t('drawer.tab.main'), render: () => main },
    {
      id: 'receipts',
      label: t('drawer.tab.receipts'),
      count: tx.receiptCount,
      render: () => <TxReceipts txId={tx.id} />,
    },
    {
      id: 'split',
      label: t('drawer.tab.split'),
      render: () =>
        debit && !tx.isTransfer ? (
          <TxSplitSection tx={rest} cats={cats} />
        ) : (
          <p className={s.meta}>{t('drawer.splitCredit')}</p>
        ),
    },
    {
      id: 'history',
      label: t('drawer.tab.history'),
      render: () => <HistoryList table="transactions" id={tx.id} valueLabel={historyValue} />,
    },
    {
      id: 'comments',
      label: t('drawer.tab.comments'),
      render: () => <CommentsSection kind="transaction" id={tx.id} />,
    },
  ]

  return (
    <RecordDrawer
      open={txId !== null}
      onClose={onClose}
      kind={t('drawer.kind')}
      icon="card"
      title={txTitle(tx)}
      amount={
        <Amount
          value={a.amount}
          currency={a.currency}
          sign="always"
          size="xl"
          tone={tx.isTransfer ? 'muted' : 'auto'}
        />
      }
      meta={
        <>
          <span className={s.num}>{fmt.date(tx.bookingDate)}</span>
          <Chip>{tx.accountName}</Chip>
          <Chip tone={isShared(tx) ? 'neutral' : 'private'}>
            {isShared(tx) ? tm('detail.shared') : tm('detail.private')}
          </Chip>
          {hiddenLabel(tx) && (
            <span data-testid="tx-hidden-chip">
              <Chip tone="private">{hiddenLabel(tx)}</Chip>
            </span>
          )}
          {tx.isTransfer && <Chip tone="outline">{tm('detail.transfer')}</Chip>}
        </>
      }
      notice={
        <>
          {outside && onPeriod && (
            <div className="notice" data-testid="tx-out-of-period">
              <span className={s.grow}>{tm('drawer.outOfPeriod')}</span>
              <Button
                size="sm"
                data-testid="tx-show-month"
                onPress={() => onPeriod({ kind: 'month', year: y, month: m })}
              >
                {tm('drawer.showMonth', {
                  month: `${monthName(m, locale).toLocaleLowerCase()} ${y}`,
                })}
              </Button>
            </div>
          )}
          <TxLockSection txId={tx.id} />
        </>
      }
      tabs={tabs}
      tab={tab}
      onTabChange={setTab}
      nav={{
        onPrev: prev ? () => onMove(prev) : undefined,
        onNext: next ? () => onMove(next) : undefined,
        ...(index >= 0 ? { index, total: ids.length, more: hasMore } : {}),
      }}
      footer={
        tab === 'main' ? (
          <>
            <span className={s.grow}>
              <Kbd keys={['⌘', '↵']} label={t('drawer.saveKey')} />
            </span>
            <Button
              variant="pri"
              type="submit"
              form={`tx-form-${tx.id}`}
              isDisabled={!canSave || form.formState.isSubmitting}
              data-testid="tx-save"
            >
              {tx.category === category && tx.categorySource !== CategorySource.USER && !isSplit
                ? tm('detail.confirm')
                : tm('detail.save')}
            </Button>
          </>
        ) : undefined
      }
      returnFocusTo={returnFocusTo}
      testId="tx-detail"
      closeTestId="tx-drawer-close"
    />
  )
}

// The name source in the messages' spelling (drawer.nameSource.iban).
function restNameSource(rest: { name_source?: string | null | undefined }): string {
  return rest.name_source ?? ''
}
