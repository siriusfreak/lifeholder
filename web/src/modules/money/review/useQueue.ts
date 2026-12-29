import { useInfiniteQuery, useQuery, useTransport } from '@connectrpc/connect-query'
import { useQueryClient, useQuery as useTanQuery } from '@tanstack/react-query'
import { useEffect, useMemo } from 'react'
import { listScope } from '../../../api/listScope.ts'
import type { Scope } from '../../../app/scope.tsx'
import { ActionsService, type Decision } from '../../../components/decisions/queries.ts'
import type { AccountHealth, DebitAlert } from '../../../gen/lifeholder/finance/v1/accounts_pb.ts'
import type { Rule, Transaction } from '../../../gen/lifeholder/finance/v1/finance_pb.ts'
import type { LinkSuggestion } from '../../../gen/lifeholder/finance/v1/links_pb.ts'
import type { Receipt } from '../../../gen/lifeholder/finance/v1/receipts_pb.ts'
import type { Story } from '../../../gen/lifeholder/finance/v1/stories_pb.ts'
import { reviewCountKey } from '../keys.ts'
import { feedHealthQuery } from '../lazyApi.ts'
import {
  AccountService,
  CategoryService,
  LinkService,
  ReceiptService,
  StoryService,
  TransactionService,
} from '../queries.ts'
import {
  accountIssues,
  liveDebits,
  queueCounts,
  queueRequests,
  suggestedRules,
  waitingStories,
} from './queueSources.ts'

// «На проверке» is one queue (PLAN §3 Этап 3, money/money-review.html) made of what used to be
// five places: the agent's money plans (ActionsService), the bookings waiting for a category, the
// receipts no payment was found for, the possible transfers and duplicates, the stories still
// waiting for money, the accounts whose feed needs a look and the unusual debits, and the rules
// the pipeline suggests from earlier corrections. Each source is its own query, so one that fails
// leaves the others on screen.

export const KINDS = [
  'all',
  'plans',
  'uncategorized',
  'receipts',
  'links',
  'stories',
  'accounts',
  'rules',
  // The category check by merchant (CategoryService.CategoryReview): loaded only when picked.
  'groups',
] as const
export type Kind = (typeof KINDS)[number]
export type Part = Exclude<Kind, 'all' | 'groups'>

export { RECEIPT_DAYS } from './queueSources.ts'
export const PAGE_SIZE = 100

export interface AccountIssue {
  health: AccountHealth
  name: string
}

export interface Queue {
  plans: readonly Decision[]
  uncategorized: readonly Transaction[]
  // The review count of the whole history (the summary's); more than uncategorized while pages
  // are not loaded.
  uncategorizedTotal: number
  receipts: readonly Receipt[]
  links: readonly LinkSuggestion[]
  stories: readonly Story[]
  accounts: readonly AccountIssue[]
  debits: readonly DebitAlert[]
  rules: readonly Rule[]
  counts: Record<Exclude<Kind, 'groups'>, number>
  pending: boolean
  // The first source that failed, for the notice above the rest.
  error: unknown
  more: { has: boolean; loading: boolean; load: () => void }
  refetch: () => void
}

export function useReviewQueue(scope: Scope, accountNames: ReadonlyMap<string, string>): Queue {
  const req = queueRequests(scope)
  const transport = useTransport()
  const plans = useQuery(ActionsService.method.listDecisions, req.plans)
  const uncat = useInfiniteQuery(
    TransactionService.method.listTransactions,
    { scope: listScope[scope], review: true, pageSize: PAGE_SIZE, pageToken: '' },
    {
      pageParamKey: 'pageToken',
      getNextPageParam: (last) => last.page?.nextPageToken || undefined,
    },
  )
  const summary = useQuery(AccountService.method.getSummary, req.summary)
  const receipts = useQuery(ReceiptService.method.listReceipts, req.receipts)
  const links = useQuery(LinkService.method.listLinkSuggestions, req.links)
  const stories = useQuery(StoryService.method.listStories, req.stories)
  // Home's cache of the feed health (one query key; req.health is the same empty request).
  const health = useTanQuery({ ...feedHealthQuery(transport), select: (d) => d.raw })
  const rules = useQuery(CategoryService.method.listRules, req.rules)

  const queue = useMemo<Queue>(() => {
    const planItems = plans.data?.items ?? []
    const txs = uncat.data?.pages.flatMap((p) => p.transactions) ?? []
    const receiptItems = receipts.data?.items ?? []
    const linkItems = links.data?.suggestions ?? []
    const storyItems = waitingStories(stories.data?.stories ?? [])
    const issues = accountIssues(health.data?.accounts ?? [])
    const accountItems = issues.map((a) => ({
      health: a,
      name: accountNames.get(a.accountId) ?? '',
    }))
    const debitItems = liveDebits(health.data?.debits ?? [])
    const ruleItems = suggestedRules(rules.data?.rules ?? [])
    const uncategorizedTotal = Math.max(summary.data?.review ?? 0, txs.length)
    const counts = queueCounts({
      plans: planItems,
      uncategorized: uncategorizedTotal,
      receipts: receiptItems,
      links: linkItems,
      stories: storyItems,
      accounts: issues,
      debits: debitItems,
      rules: ruleItems,
    })
    const sources = [plans, uncat, receipts, links, stories, health, rules]
    return {
      plans: planItems,
      uncategorized: txs,
      uncategorizedTotal,
      receipts: receiptItems,
      links: linkItems,
      stories: storyItems,
      accounts: accountItems,
      debits: debitItems,
      rules: ruleItems,
      counts,
      // Only the first load: a failed source that refetches stays on screen as it was.
      pending: uncat.isPending && !uncat.isFetched,
      error: sources.find((q) => q.isError)?.error ?? null,
      more: {
        has: uncat.hasNextPage,
        loading: uncat.isFetchingNextPage,
        load: () => void uncat.fetchNextPage(),
      },
      refetch: () => {
        for (const q of [...sources, summary]) void q.refetch()
      },
    }
  }, [plans, uncat, summary, receipts, links, stories, health, rules, accountNames])

  // The badge (navCount.ts) is this sum: once every source has answered, the page hands it its
  // number, so a decision taken here shows on the tab at once and the two never differ.
  const queryClient = useQueryClient()
  const complete = [plans, summary, receipts, links, stories, health, rules].every(
    (q) => q.data !== undefined && !q.isError,
  )
  const all = queue.counts.all
  useEffect(() => {
    if (complete) queryClient.setQueryData(reviewCountKey(scope), all)
  }, [complete, all, scope, queryClient])
  return queue
}
