import { useMutation } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { Link, useLocation, useNavigate } from 'react-router'
import { enumName } from '../../../api/restShape.ts'
import { addHref } from '../../../app/ModuleSheet.tsx'
import { scopeSearch, useScope } from '../../../app/scope.tsx'
import { DecisionCard } from '../../../components/decisions/DecisionCard.tsx'
import {
  type Decision,
  isBatchable,
  useDecisionActions,
} from '../../../components/decisions/queries.ts'
import { type DebitAlert, HealthStatus } from '../../../gen/lifeholder/finance/v1/accounts_pb.ts'
import {
  type Rule,
  RuleFieldSchema,
  RuleStatus,
} from '../../../gen/lifeholder/finance/v1/finance_pb.ts'
import { LinkKind, type LinkSuggestion } from '../../../gen/lifeholder/finance/v1/links_pb.ts'
import {
  PaidMethod,
  type Receipt,
  ReceiptSource,
} from '../../../gen/lifeholder/finance/v1/receipts_pb.ts'
import { ExpectationKindSchema, type Story } from '../../../gen/lifeholder/finance/v1/stories_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { Amount } from '../../../ui/kit/Amount.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { toast } from '../../../ui/kit/Toast.tsx'
import { invalidateFinance } from '../financeApi.ts'
import { messages } from '../i18n.ts'
import {
  AccountService,
  CategoryService,
  instant,
  LinkService,
  ReceiptService,
  StoryService,
} from '../queries.ts'
import type { Categories } from '../shared.tsx'
import { storyMessages } from '../stories/i18n.ts'
import { queueMessages } from './messages.ts'
import s from './ReviewQueue.module.css'
import type { AccountIssue } from './useQueue.ts'

// The queue's other items (money/money-review.html: «Чеки к транзакциям», the plans, the side
// cards): one row each with what happened, the amount and big decision buttons on a phone.

function Section({
  id,
  title,
  count,
  hint,
  end,
  children,
}: {
  id: string
  title: string
  count: number
  hint?: string
  end?: ReactNode
  children: ReactNode
}) {
  return (
    <section className={s.section} aria-labelledby={`${id}-title`} data-testid={`queue-${id}`}>
      <header className={s.sectionHead}>
        <h2 id={`${id}-title`} className={s.sectionTitle}>
          {title}
          <span className={s.count}>{count}</span>
        </h2>
        {hint && <span className={s.sectionHint}>{hint}</span>}
        {end && <span className={s.sectionEnd}>{end}</span>}
      </header>
      <ul className={s.items}>{children}</ul>
    </section>
  )
}

function Item({
  title,
  meta,
  amount,
  actions,
  testId,
}: {
  title: ReactNode
  meta?: ReactNode
  amount?: { amount: string; currency: string } | undefined
  actions: ReactNode
  testId: string
}) {
  return (
    <li className={s.item} data-testid={testId}>
      <span className={s.itemText}>
        <span className={s.itemTitle}>{title}</span>
        {meta && <span className={s.sub}>{meta}</span>}
      </span>
      {amount && (
        <span className={s.itemAmount}>
          <Amount value={amount.amount} currency={amount.currency} />
        </span>
      )}
      <span className={s.itemActions}>{actions}</span>
    </li>
  )
}

// A mutation of the queue: it refreshes every money view and says when it failed.
function useAct() {
  const queryClient = useQueryClient()
  const t = useT(queueMessages)
  const errorText = useDescribeError()
  return async (run: () => Promise<unknown>) => {
    try {
      await run()
    } catch (err) {
      toast({ message: t('failed', { reason: errorText(err) }), tone: 'danger' })
    } finally {
      await invalidateFinance(queryClient)
    }
  }
}

// ---- the agent's plans ----

export function Plans({ plans }: { plans: readonly Decision[] }) {
  const t = useT(queueMessages)
  const acts = useDecisionActions()
  const ok = plans.filter(isBatchable).map((d) => d.id)
  const excluded = plans.length - ok.length
  return (
    <section className={s.section} aria-labelledby="plans-title" data-testid="queue-plans">
      <header className={s.sectionHead}>
        <h2 id="plans-title" className={s.sectionTitle}>
          {t('plans.title')}
          <span className={s.count}>{plans.length}</span>
        </h2>
        <span className={s.sectionHint}>{t('plans.hint')}</span>
        {ok.length > 0 && (
          <span className={s.sectionEnd}>
            <Button
              size="sm"
              isDisabled={acts.batch.isPending}
              data-testid="queue-plans-accept"
              onPress={() => acts.batch.mutate({ ids: ok })}
            >
              {t('plans.acceptAll', { n: ok.length })}
              {excluded > 0 && ` · ${t('plans.excluded', { n: excluded })}`}
            </Button>
          </span>
        )}
      </header>
      <div className={s.cards}>
        {plans.map((d) => (
          <DecisionCard key={d.id} decision={d} />
        ))}
      </div>
    </section>
  )
}

// ---- receipts without a payment ----

// The cash sheet's ?receipt= for a receipt (cash/CashParts.tsx receiptRef, kept here so the queue
// does not load the cash module's generated code).
function cashReceiptRef(r: Receipt): string {
  return `${r.source === ReceiptSource.MAIL ? 'mail' : 'document'}:${r.id}`
}

export function Receipts({ items }: { items: readonly Receipt[] }) {
  const t = useT(queueMessages)
  const { fmt } = useLocale()
  const { scope } = useScope()
  const act = useAct()
  const match = useMutation(ReceiptService.method.matchReceipt)
  const paid = useMutation(ReceiptService.method.markReceiptPaidOther)
  const busy = match.isPending || paid.isPending
  const here = useLocation()
  const navigate = useNavigate()
  return (
    <Section
      id="receipts"
      title={t('receipts.title')}
      count={items.length}
      end={
        <Link className={s.more} to={{ pathname: '/money/receipts', search: scopeSearch(scope) }}>
          {t('receipts.all')}
        </Link>
      }
    >
      {items.map((r) => {
        const c = r.candidates[0]
        const meta = [
          r.ownerName,
          fmt.date(r.date),
          r.items.length > 0 ? t('receipts.items', { n: r.items.length }) : '',
        ]
          .filter(Boolean)
          .join(' · ')
        return (
          <Item
            key={r.id}
            testId="queue-receipt"
            title={
              c
                ? t('receipts.candidate', {
                    merchant: r.merchant,
                    name: c.name,
                    date: fmt.date(c.bookingDate),
                  })
                : t('receipts.notFound', { merchant: r.merchant })
            }
            meta={meta}
            amount={r.total}
            actions={
              c ? (
                <Button
                  size="sm"
                  variant="pri"
                  isDisabled={busy}
                  data-testid="queue-receipt-match"
                  onPress={() =>
                    void act(() => match.mutateAsync({ id: r.id, transactionIds: [c.id] }))
                  }
                >
                  {t('receipts.match')}
                </Button>
              ) : (
                <>
                  <Button
                    size="sm"
                    isDisabled={busy}
                    data-testid="queue-receipt-cash"
                    onPress={() =>
                      void act(async () => {
                        await paid.mutateAsync({ id: r.id, method: PaidMethod.CASH })
                        // Paid in cash: the cash sheet opens on it, so the entry is written and
                        // the wallet goes down by it (the receipt waits there until then).
                        const p = new URLSearchParams(here.search)
                        p.set('receipt', cashReceiptRef(r))
                        navigate(addHref(here.pathname, p.toString(), 'cash'))
                      })
                    }
                  >
                    {t('receipts.cash')}
                  </Button>
                  <Button
                    size="sm"
                    variant="ghost"
                    isDisabled={busy}
                    onPress={() =>
                      void act(() => paid.mutateAsync({ id: r.id, method: PaidMethod.OTHER }))
                    }
                  >
                    {t('receipts.other')}
                  </Button>
                </>
              )
            }
          />
        )
      })}
    </Section>
  )
}

// ---- possible transfers and duplicates ----

const LINK_TITLE = {
  [LinkKind.PAIR]: 'links.pair',
  [LinkKind.DUPLICATE]: 'links.duplicate',
  [LinkKind.BROKER]: 'links.broker',
  [LinkKind.STORY]: 'links.story',
} as const

export function Links({
  items,
  onOpen,
}: {
  items: readonly LinkSuggestion[]
  onOpen: (id: string) => void
}) {
  const t = useT(queueMessages)
  const { fmt } = useLocale()
  const act = useAct()
  const confirm = useMutation(LinkService.method.confirmLink)
  const reject = useMutation(LinkService.method.rejectLink)
  const busy = confirm.isPending || reject.isPending
  return (
    <Section id="links" title={t('links.title')} count={items.length}>
      {items.map((x) => {
        const other = x.b?.id ?? x.event?.id ?? ''
        const d = { kind: x.kind, aId: x.a?.id ?? '', bId: other }
        const side = (name: string, date: string, account: string) =>
          [name, fmt.date(date), account].filter(Boolean).join(' · ')
        return (
          <Item
            key={`${x.kind}:${d.aId}:${other}`}
            testId="queue-link"
            title={
              <button
                type="button"
                className={s.open}
                data-testid="queue-link-open"
                onClick={() => d.aId && onOpen(d.aId)}
              >
                {t(LINK_TITLE[x.kind as keyof typeof LINK_TITLE] ?? 'links.pair')}
              </button>
            }
            meta={
              <>
                {x.a && side(x.a.name, x.a.bookingDate, x.a.accountName)}
                {x.b && (
                  <>
                    <br />
                    {side(x.b.name, x.b.bookingDate, x.b.accountName)}
                  </>
                )}
                {x.event && (
                  <>
                    <br />
                    {side(x.event.description, x.event.date, x.event.accountLabel)}
                  </>
                )}
              </>
            }
            amount={x.a?.amount}
            actions={
              <>
                <Button
                  size="sm"
                  variant="pri"
                  isDisabled={busy}
                  data-testid="queue-link-yes"
                  onPress={() => void act(() => confirm.mutateAsync(d))}
                >
                  {t('links.yes')}
                </Button>
                <Button
                  size="sm"
                  isDisabled={busy}
                  data-testid="queue-link-no"
                  onPress={() => void act(() => reject.mutateAsync(d))}
                >
                  {t('links.no')}
                </Button>
              </>
            }
          />
        )
      })}
    </Section>
  )
}

// ---- stories waiting for money ----

export function Stories({
  items,
  onOpen,
  onAll,
}: {
  items: readonly Story[]
  onOpen: (id: string) => void
  // Every story, closed ones too (AllStories).
  onAll: () => void
}) {
  const t = useT(queueMessages)
  const ts = useT(storyMessages)
  const { fmt } = useLocale()
  const act = useAct()
  const close = useMutation(StoryService.method.closeStory)
  return (
    <Section
      id="stories"
      title={t('stories.title')}
      count={items.length}
      end={
        <Button size="sm" variant="ghost" data-testid="queue-stories-all" onPress={onAll}>
          {t('stories.all')}
        </Button>
      }
    >
      {items.map((story) => {
        const anchor = story.anchorId ?? story.members[0]?.id
        return (
          <Item
            key={story.id}
            testId="queue-story"
            title={story.title}
            meta={story.expectations
              .map((e) => {
                const kind = enumName(ExpectationKindSchema, e.kind) as 'refund' | 'owed' | 'share'
                const amount = fmt.money(e.amount?.amount ?? '0', e.amount?.currency ?? 'EUR')
                const text = ts(`story.expect.${kind || 'refund'}`, {
                  amount,
                  who: e.counterparty || ts('story.someone'),
                })
                return e.overdue ? `${text} · ${ts('story.expect.overdue')}` : text
              })
              .join(' · ')}
            amount={story.net}
            actions={
              <>
                {anchor && (
                  <Button size="sm" data-testid="queue-story-open" onPress={() => onOpen(anchor)}>
                    {t('stories.open')}
                  </Button>
                )}
                <Button
                  size="sm"
                  variant="ghost"
                  isDisabled={close.isPending}
                  data-testid="queue-story-close"
                  onPress={() => void act(() => close.mutateAsync({ id: story.id, closed: true }))}
                >
                  {t('stories.close')}
                </Button>
              </>
            }
          />
        )
      })}
    </Section>
  )
}

// ---- accounts whose feed needs a look, unusual debits ----

export function Accounts({
  accounts,
  debits,
  onOpen,
}: {
  accounts: readonly AccountIssue[]
  debits: readonly DebitAlert[]
  onOpen: (id: string) => void
}) {
  const t = useT(queueMessages)
  const { fmt } = useLocale()
  const { scope } = useScope()
  const act = useAct()
  const accept = useMutation(AccountService.method.acceptAccountBalance)
  const dismiss = useMutation(AccountService.method.dismissDebitAlert)
  const toAccounts = { pathname: '/money/accounts', search: scopeSearch(scope) }
  return (
    <Section id="accounts" title={t('accounts.title')} count={accounts.length + debits.length}>
      {accounts.map(({ health: h, name }) => {
        const since = (ts: Parameters<typeof instant>[0]) => {
          const d = instant(ts)
          return d ? fmt.date(d) : ''
        }
        const title =
          h.status === HealthStatus.DRIFT
            ? t('accounts.drift', {
                name,
                amount: fmt.money(h.drift?.amount ?? '0', h.drift?.currency ?? 'EUR'),
              })
            : h.status === HealthStatus.GAP
              ? t('accounts.gap', { name, date: h.gapSince ? fmt.date(h.gapSince) : '' })
              : t('accounts.stale', { name, date: since(h.lastSyncedAt) })
        return (
          <Item
            key={h.accountId}
            testId="queue-account"
            title={title}
            actions={
              <>
                {h.status === HealthStatus.DRIFT && h.isMine && (
                  <Button
                    size="sm"
                    isDisabled={accept.isPending}
                    data-testid="queue-account-accept"
                    onPress={() => void act(() => accept.mutateAsync({ id: h.accountId }))}
                  >
                    {t('accounts.accept')}
                  </Button>
                )}
                <Link className={s.more} to={toAccounts}>
                  {t('accounts.reconcile')}
                </Link>
              </>
            }
          />
        )
      })}
      {debits.map((d) => (
        <Item
          key={d.id}
          testId="queue-debit"
          title={t('debit.title', { name: d.name })}
          meta={[
            fmt.date(d.bookingDate),
            d.accountName,
            d.returnBy ? t('debit.returnBy', { date: fmt.date(d.returnBy) }) : '',
          ]
            .filter(Boolean)
            .join(' · ')}
          amount={d.amount}
          actions={
            <>
              <Button size="sm" onPress={() => onOpen(d.transactionId)}>
                {t('debit.open')}
              </Button>
              {d.isMine && (
                <Button
                  size="sm"
                  variant="ghost"
                  isDisabled={dismiss.isPending}
                  data-testid="queue-debit-dismiss"
                  onPress={() => void act(() => dismiss.mutateAsync({ id: d.id }))}
                >
                  {t('debit.dismiss')}
                </Button>
              )}
            </>
          }
        />
      ))}
    </Section>
  )
}

// ---- suggested rules ----

export function Rules({ items, cats }: { items: readonly Rule[]; cats: Categories }) {
  const t = useT(queueMessages)
  const tm = useT(messages)
  const act = useAct()
  const update = useMutation(CategoryService.method.updateRule)
  return (
    <Section id="rules" title={t('rules.title')} count={items.length}>
      {items.map((r) => {
        const field = enumName(RuleFieldSchema, r.field) as Parameters<typeof fieldKey>[0]
        return (
          <Item
            key={r.id}
            testId="queue-rule"
            title={t('rules.text', {
              field: tm(fieldKey(field)),
              value: r.value,
              category: cats.name(r.category),
            })}
            meta={r.name}
            actions={
              <>
                <Button
                  size="sm"
                  variant="pri"
                  isDisabled={update.isPending}
                  data-testid="queue-rule-accept"
                  onPress={() =>
                    void act(() => update.mutateAsync({ id: r.id, status: RuleStatus.ACTIVE }))
                  }
                >
                  {t('rules.accept')}
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  isDisabled={update.isPending}
                  data-testid="queue-rule-dismiss"
                  onPress={() =>
                    void act(() => update.mutateAsync({ id: r.id, status: RuleStatus.DISMISSED }))
                  }
                >
                  {t('rules.dismiss')}
                </Button>
              </>
            }
          />
        )
      })}
    </Section>
  )
}

const FIELDS = ['merchant', 'counterparty', 'purpose', 'iban', 'creditor_id'] as const
// A rule on «any field» reads as one on the purpose, the widest of them.
function fieldKey(f: string) {
  const name = (FIELDS as readonly string[]).includes(f)
    ? (f as (typeof FIELDS)[number])
    : 'purpose'
  return `field.${name}` as const
}
