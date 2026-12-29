import { listScope } from '../../../api/listScope.ts'
import type { Scope } from '../../../app/scope.tsx'
import type { Decision } from '../../../components/decisions/queries.ts'
import {
  type AccountHealth,
  type DebitAlert,
  HealthStatus,
} from '../../../gen/lifeholder/finance/v1/accounts_pb.ts'
import { type Rule, RuleStatus } from '../../../gen/lifeholder/finance/v1/finance_pb.ts'
import type { LinkSuggestion } from '../../../gen/lifeholder/finance/v1/links_pb.ts'
import { type Receipt, ReceiptStatus } from '../../../gen/lifeholder/finance/v1/receipts_pb.ts'
import { type Story, StoryStatus } from '../../../gen/lifeholder/finance/v1/stories_pb.ts'
import { isoDay } from '../../decisions/queries.ts'
import { MONEY_PLAN_KINDS } from '../decisions/kinds.ts'

// What «На проверке» is made of, asked and counted one way for the page (useQueue.ts) and for its
// badge on the tab and in the sidebar (queueCount.ts): the same requests, the same filters, the
// same sum, so «На проверке 40» and «Все 41» cannot disagree.

// Receipts older than this are left to «Чеки и счета»: the queue is about the recent ones.
export const RECEIPT_DAYS = 90

export function queueRequests(scope: Scope, today = new Date()) {
  const ls = listScope[scope]
  const since = new Date(today.getTime() - RECEIPT_DAYS * 86_400_000)
  return {
    plans: { kinds: [...MONEY_PLAN_KINDS], pageSize: 50 },
    // The summary's review count covers the whole history; this month's summary carries it.
    summary: {
      scope: ls,
      from: isoDay(new Date(today.getFullYear(), today.getMonth(), 1)),
      to: isoDay(today),
    },
    receipts: {
      scope: ls,
      status: ReceiptStatus.UNMATCHED,
      from: isoDay(since),
      to: isoDay(today),
    },
    // Possible transfers and duplicates, stories, the feed and the rules are the caller's own
    // (not narrowed by the scope).
    links: {},
    stories: { status: StoryStatus.OPEN },
    health: {},
    rules: {},
  }
}

// Stories still waiting for money.
export const waitingStories = (stories: readonly Story[]): Story[] =>
  stories.filter((s) => s.expectations.length > 0)

// Monitored accounts whose feed needs a look.
export const accountIssues = (accounts: readonly AccountHealth[]): AccountHealth[] =>
  accounts.filter((a) => a.monitored && a.status !== HealthStatus.OK && a.status !== 0)

export const liveDebits = (debits: readonly DebitAlert[]): DebitAlert[] =>
  debits.filter((d) => !d.dismissed)

export const suggestedRules = (rules: readonly Rule[]): Rule[] =>
  rules.filter((r) => r.status === RuleStatus.SUGGESTED)

export interface QueueCountsInput {
  plans: readonly Decision[]
  // The bookings waiting for a category (the summary's count, or more once more are loaded).
  uncategorized: number
  receipts: readonly Receipt[]
  links: readonly LinkSuggestion[]
  stories: readonly Story[]
  accounts: readonly AccountHealth[]
  debits: readonly DebitAlert[]
  rules: readonly Rule[]
}

// Counts per kind of already filtered items, and «all» as their sum.
export function queueCounts(x: QueueCountsInput) {
  const parts = {
    plans: x.plans.length,
    uncategorized: x.uncategorized,
    receipts: x.receipts.length,
    links: x.links.length,
    stories: x.stories.length,
    accounts: x.accounts.length + x.debits.length,
    rules: x.rules.length,
  }
  const all = Object.values(parts).reduce((a, b) => a + b, 0)
  return { all, ...parts }
}
