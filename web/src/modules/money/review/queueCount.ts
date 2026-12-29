import { createClient, type Transport } from '@connectrpc/connect'
import type { Scope } from '../../../app/scope.tsx'
import { ActionsService } from '../../../components/decisions/queries.ts'
import { AccountService } from '../../../gen/lifeholder/finance/v1/accounts_pb.ts'
import { CategoryService } from '../../../gen/lifeholder/finance/v1/categories_pb.ts'
import { LinkService } from '../../../gen/lifeholder/finance/v1/links_pb.ts'
import { ReceiptService } from '../../../gen/lifeholder/finance/v1/receipts_pb.ts'
import { StoryService } from '../../../gen/lifeholder/finance/v1/stories_pb.ts'
import {
  accountIssues,
  liveDebits,
  queueCounts,
  queueRequests,
  suggestedRules,
  waitingStories,
} from './queueSources.ts'

// The badge of «На проверке» away from the page: the queue's sources asked as the page asks them
// and summed as it sums them. Any source failing fails the count (the badge keeps its last number)
// rather than showing a sum short of that source.
export async function fetchQueueCount(transport: Transport, scope: Scope): Promise<number> {
  const req = queueRequests(scope)
  const accounts = createClient(AccountService, transport)
  const [plans, summary, receipts, links, stories, health, rules] = await Promise.all([
    createClient(ActionsService, transport).listDecisions(req.plans),
    accounts.getSummary(req.summary),
    createClient(ReceiptService, transport).listReceipts(req.receipts),
    createClient(LinkService, transport).listLinkSuggestions(req.links),
    createClient(StoryService, transport).listStories(req.stories),
    accounts.getFeedHealth(req.health),
    createClient(CategoryService, transport).listRules(req.rules),
  ])
  return queueCounts({
    plans: plans.items,
    uncategorized: summary.review,
    receipts: receipts.items,
    links: links.suggestions,
    stories: waitingStories(stories.stories),
    accounts: accountIssues(health.accounts),
    debits: liveDebits(health.debits),
    rules: suggestedRules(rules.rules),
  }).all
}
