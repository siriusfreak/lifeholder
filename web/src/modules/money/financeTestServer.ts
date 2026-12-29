import { Code, ConnectError, type ConnectRouter, type ServiceImpl } from '@connectrpc/connect'
import type { components } from '../../api/gen/finance.ts'
import { CategorySchema } from '../../gen/lifeholder/finance/v1/categories_pb.ts'
import {
  AccountSchema,
  HiddenBy,
  RuleSchema,
  TransactionSchema,
} from '../../gen/lifeholder/finance/v1/finance_pb.ts'
import { ReceiptSchema } from '../../gen/lifeholder/finance/v1/receipts_pb.ts'
import { SavedViewSchema } from '../../gen/lifeholder/finance/v1/views_pb.ts'
import { fromRest } from '../../test/rest.ts'
import { createTestTransport } from '../../test/transport.ts'
import {
  AccountService,
  CategoryService,
  LinkService,
  ReceiptService,
  SavedViewService,
  StoryService,
  TransactionService,
} from './queries.ts'

// The in-memory lifeholder.finance.v1 of Money's tests (test/transport.ts): fixtures in the REST
// shape of api/finance.yaml (the contract tests hold both APIs to it), every request a page sends
// recorded by method, and a test's own handlers on top. Test-only: nothing in the app imports it.

type S = components['schemas']
export type RestTransaction = S['Transaction']
export type RestAccount = S['Account']
export type RestCategory = S['Category']
export type RestReceipt = S['Receipt']
export type RestSummary = S['Summary']
export type RestView = S['SavedView']
export type RestRule = S['Rule']

export interface FinanceFixtures {
  transactions?: RestTransaction[]
  // More bookings for GetTransaction only (a citation outside the list).
  others?: RestTransaction[]
  // The list in pages: the first answer has a next page token, the second the rest.
  pageSize?: number
  accounts?: RestAccount[]
  categories?: RestCategory[]
  summary?: Partial<RestSummary>
  receipts?: RestReceipt[]
  txReceipts?: Record<string, RestReceipt[]>
  views?: RestView[]
  rules?: RestRule[]
}

export interface FinanceImpl {
  accounts?: Partial<ServiceImpl<typeof AccountService>>
  transactions?: Partial<ServiceImpl<typeof TransactionService>>
  categories?: Partial<ServiceImpl<typeof CategoryService>>
  receipts?: Partial<ServiceImpl<typeof ReceiptService>>
  stories?: Partial<ServiceImpl<typeof StoryService>>
  links?: Partial<ServiceImpl<typeof LinkService>>
  views?: Partial<ServiceImpl<typeof SavedViewService>>
}

// Requests by method name ("listTransactions", "categorizeTransaction"), oldest first.
export type Calls = Record<string, unknown[]>

const ZERO = { amount: '0.00', currency: 'EUR' }

export function financeServer(fx: FinanceFixtures = {}, impl: FinanceImpl = {}) {
  const calls: Calls = {}
  const seen = (name: string, req: unknown) => {
    calls[name] ??= []
    calls[name].push(req)
  }
  const txs = () => (fx.transactions ?? []).map((t) => fromRest(TransactionSchema, t))
  const find = (id: string) => {
    const rest = [...(fx.transactions ?? []), ...(fx.others ?? [])].find((t) => t.id === id)
    if (!rest) throw new ConnectError('not found', Code.NotFound)
    return fromRest(TransactionSchema, rest)
  }
  const routes = (router: ConnectRouter) => {
    router.service(AccountService, {
      listAccounts: (req) => {
        seen('listAccounts', req)
        return { accounts: (fx.accounts ?? []).map((a) => fromRest(AccountSchema, a)) }
      },
      getSummary: (req) => {
        seen('getSummary', req)
        return {
          from: req.from ?? '',
          to: req.to ?? '',
          income: fx.summary?.income ?? ZERO,
          expenses: fx.summary?.expenses ?? ZERO,
          net: fx.summary?.net ?? ZERO,
          transactions: fx.summary?.transactions ?? 0,
          review: fx.summary?.review ?? 0,
          taxRelevant: fx.summary?.tax_relevant ?? 0,
        }
      },
      syncAccount: (req) => {
        seen('syncAccount', req)
        return { imported: 2, duplicates: 5 }
      },
      getFeedHealth: () => ({}),
      acceptAccountBalance: (req) => {
        seen('acceptAccountBalance', req)
        return {}
      },
      dismissDebitAlert: (req) => {
        seen('dismissDebitAlert', req)
        return {}
      },
      ...impl.accounts,
    })
    router.service(TransactionService, {
      listTransactions: (req) => {
        seen('listTransactions', req)
        const all = req.review ? txs().filter((t) => t.needsReview) : txs()
        const size = fx.pageSize ?? all.length
        const start = req.pageToken ? Number(req.pageToken) : 0
        const end = start + Math.max(size, 1)
        return {
          transactions: all.slice(start, end),
          page: { nextPageToken: end < all.length ? String(end) : '' },
        }
      },
      getTransaction: (req) => {
        seen('getTransaction', req)
        return { transaction: find(req.id) }
      },
      categorizeTransaction: (req) => {
        seen('categorizeTransaction', req)
        const tx = find(req.id)
        tx.category = req.category
        return { transaction: tx }
      },
      setTransactionTransfer: (req) => {
        seen('setTransactionTransfer', req)
        return { transaction: find(req.id) }
      },
      bulkEditTransactions: (req) => {
        seen('bulkEditTransactions', req)
        return {
          result: { runId: 'run-1', matched: req.ids.length, changed: req.ids.length },
        }
      },
      undoBulkRun: (req) => {
        seen('undoBulkRun', req)
        return { result: { runId: req.id, changed: 1 } }
      },
      getTransactionLock: (req) => {
        seen('getTransactionLock', req)
        return { lock: { locked: false, canEdit: true } }
      },
      getTransactionSplit: (req) => {
        seen('getTransactionSplit', req)
        return { split: { canEdit: true } }
      },
      setTransactionHidden: (req) => {
        seen('setTransactionHidden', req)
        const tx = find(req.id)
        tx.hiddenBy = req.hidden ? HiddenBy.USER : undefined
        return { transaction: tx }
      },
      listHideRules: (req) => {
        seen('listHideRules', req)
        return { rules: [] }
      },
      createHideRule: (req) => {
        seen('createHideRule', req)
        return { rule: { id: 'h1', value: 'muster gmbh', label: req.label, hidden: 1 }, hidden: 1 }
      },
      deleteHideRule: (req) => {
        seen('deleteHideRule', req)
        return { shown: 1 }
      },
      ...impl.transactions,
    })
    router.service(CategoryService, {
      listCategories: () => ({
        categories: (fx.categories ?? []).map((c) => fromRest(CategorySchema, c)),
      }),
      explainCategory: (req) => {
        seen('explainCategory', req)
        return {}
      },
      createRule: (req) => {
        seen('createRule', req)
        return { rule: { id: 'r9', value: req.value, category: req.category } }
      },
      updateRule: (req) => {
        seen('updateRule', req)
        return { rule: { id: req.id } }
      },
      previewCategoryScope: (req) => {
        seen('previewCategoryScope', req)
        return {}
      },
      listRules: () => ({ rules: (fx.rules ?? []).map((r) => fromRest(RuleSchema, r)) }),
      ...impl.categories,
    })
    router.service(ReceiptService, {
      listReceipts: (req) => {
        seen('listReceipts', req)
        return { items: (fx.receipts ?? []).map((r) => fromRest(ReceiptSchema, r)) }
      },
      listTransactionReceipts: (req) => {
        seen('listTransactionReceipts', req)
        return {
          receipts: (fx.txReceipts?.[req.id] ?? []).map((r) => fromRest(ReceiptSchema, r)),
        }
      },
      matchReceipt: (req) => {
        seen('matchReceipt', req)
        return {}
      },
      markReceiptPaidOther: (req) => {
        seen('markReceiptPaidOther', req)
        return {}
      },
      ...impl.receipts,
    })
    router.service(StoryService, {
      listStories: (req) => {
        seen('listStories', req)
        return { stories: [] }
      },
      getTransactionStory: (req) => {
        seen('getTransactionStory', req)
        return { story: {} }
      },
      closeStory: (req) => {
        seen('closeStory', req)
        return { story: {} }
      },
      ...impl.stories,
    })
    router.service(LinkService, {
      listLinkSuggestions: () => ({ suggestions: [] }),
      confirmLink: (req) => {
        seen('confirmLink', req)
        return {}
      },
      rejectLink: (req) => {
        seen('rejectLink', req)
        return {}
      },
      ...impl.links,
    })
    router.service(SavedViewService, {
      listSavedViews: (req) => {
        seen('listSavedViews', req)
        return { views: (fx.views ?? []).map((v) => fromRest(SavedViewSchema, v)) }
      },
      ...impl.views,
    })
  }
  return { calls, routes, transport: createTestTransport(routes) }
}
