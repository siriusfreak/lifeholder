import type { DescMessage, DescMethodUnary, DescService } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { fromRest, type RestShapeOptions, toRest } from '../api/restShape.ts'
import { BudgetService } from '../gen/lifeholder/budget/v1/budget_pb.ts'
import { CalendarService } from '../gen/lifeholder/calendar/v1/calendar_pb.ts'
import { CasesService } from '../gen/lifeholder/cases/v1/cases_pb.ts'
import { AppError } from '../gen/lifeholder/common/v1/errors_pb.ts'
import { DocumentService } from '../gen/lifeholder/documents/v1/documents_pb.ts'
import { DriveService } from '../gen/lifeholder/drive/v1/drive_pb.ts'
import { DunningService } from '../gen/lifeholder/dunning/v1/dunning_pb.ts'
import { AccountService } from '../gen/lifeholder/finance/v1/accounts_pb.ts'
import { BankService } from '../gen/lifeholder/finance/v1/bank_pb.ts'
import { CategoryService } from '../gen/lifeholder/finance/v1/categories_pb.ts'
import { ImportService } from '../gen/lifeholder/finance/v1/imports_pb.ts'
import { LinkService } from '../gen/lifeholder/finance/v1/links_pb.ts'
import { ReceiptService } from '../gen/lifeholder/finance/v1/receipts_pb.ts'
import { TransactionService } from '../gen/lifeholder/finance/v1/transactions_pb.ts'
import { SavedViewService } from '../gen/lifeholder/finance/v1/views_pb.ts'
import { FxService } from '../gen/lifeholder/fx/v1/fx_pb.ts'
import { InventoryService } from '../gen/lifeholder/inventory/v1/inventory_pb.ts'
import { InvestService } from '../gen/lifeholder/invest/v1/invest_pb.ts'
import { MailService } from '../gen/lifeholder/mail/v1/mail_pb.ts'
import { NetWorthService } from '../gen/lifeholder/networth/v1/networth_pb.ts'
import { PayrollService } from '../gen/lifeholder/payroll/v1/payroll_pb.ts'
import { PensionService } from '../gen/lifeholder/pension/v1/pension_pb.ts'
import { ReceivableService } from '../gen/lifeholder/receivables/v1/receivables_pb.ts'
import { RentService } from '../gen/lifeholder/rent/v1/rent_pb.ts'
import { ReportService } from '../gen/lifeholder/reports/v1/reports_pb.ts'
import { SettleService } from '../gen/lifeholder/settle/v1/settle_pb.ts'
import { ShareService } from '../gen/lifeholder/share/v1/share_pb.ts'
import { ShipmentService } from '../gen/lifeholder/shipments/v1/shipments_pb.ts'
import { ContractService } from '../gen/lifeholder/subscriptions/v1/contracts_pb.ts'
import { PoolService } from '../gen/lifeholder/subscriptions/v1/pools_pb.ts'
import { SubscriptionService } from '../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import { UtilityService } from '../gen/lifeholder/utilities/v1/utilities_pb.ts'
import { rpcError } from './transport.ts'
import { uploads } from './uploads.ts'

// The services Money (stage 3), Обязательства (stage 4), План и капитал (stage 5), Бумаги и дела (stage 6) moved to RPC, answered in tests by the MSW handlers their REST
// twins had (ARCH-V2 §7.2: both APIs side by side, the contract tests hold them to the same
// answers). A call goes out as the REST request — path, query or JSON body in the REST shape — to
// MSW, and its JSON comes back as the RPC response, so the fixtures and request checks of the
// screens that kept their REST types stay as they were. createTestTransport serves them unless a
// test implements the service itself. Transitional: it goes with the REST handlers (a separate
// PR), whose tests then move to in-memory services like the pages rewritten here.

type Verb = 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE'

interface Route {
  // REST path under /api; {x} is the request's field x.
  path: string
  verb: Verb
  // The response's field the REST body goes into (a REST list or a bare record).
  wrap?: string
  // Field names that differ: REST name by RPC name (page_size → limit).
  rename?: Readonly<Record<string, string>>
  // A request field also sent as a header (cash's client_id is the Idempotency-Key).
  header?: Readonly<Record<string, string>>
  // Money fields the REST request writes as the amount string (finance's Amount fields).
  flat?: readonly string[]
  // Reshape the REST answer (the paged lists); status is the HTTP status.
  out?: (json: unknown, status: number) => unknown
  // Request fields a POST or PUT sends in the query string, not the body (?share=true).
  query?: readonly string[]
  // The request's field whose message is the REST body (UpdateLeaseRequest.lease: PUT
  // /rent/leases/{id} takes the lease's fields themselves).
  body?: string
  // Reshape the REST request (lists the RPC wraps in a message: PageNumbers.pages).
  in?: (rest: Record<string, unknown>) => Record<string, unknown>
}

const PAGE = { page_size: 'limit', page_token: 'cursor' }
const paged = (field: string) => (json: unknown) => {
  const j = (json ?? {}) as {
    items?: unknown[]
    next_cursor?: string | null
    totals?: { currency?: string }
  }
  // ViewTotals: the REST amounts are EUR strings with a currency field the message does not have.
  const { currency: _, ...totals } = j.totals ?? {}
  return {
    [field]: j.items ?? [],
    page: { next_page_token: j.next_cursor ?? '' },
    ...(j.totals ? { totals } : {}),
  }
}

type Table = Readonly<Record<string, Route>>

const FINANCE: readonly [DescService, Table][] = [
  [
    AccountService,
    {
      listAccounts: { verb: 'GET', path: '/finance/accounts', wrap: 'accounts' },
      updateAccount: { verb: 'PATCH', path: '/finance/accounts/{id}', wrap: 'account' },
      deleteAccount: { verb: 'DELETE', path: '/finance/accounts/{id}' },
      syncAccount: { verb: 'POST', path: '/finance/accounts/{id}/sync' },
      acceptAccountBalance: { verb: 'POST', path: '/finance/accounts/{id}/health/accept' },
      dismissDebitAlert: { verb: 'POST', path: '/finance/debit-alerts/{id}/dismiss' },
      getFeedHealth: { verb: 'GET', path: '/finance/health' },
      getSummary: { verb: 'GET', path: '/finance/summary' },
    },
  ],
  [
    TransactionService,
    {
      listTransactions: {
        verb: 'GET',
        path: '/finance/transactions',
        rename: PAGE,
        out: paged('transactions'),
      },
      searchTransactions: {
        verb: 'POST',
        path: '/finance/transactions/search',
        rename: PAGE,
        out: paged('transactions'),
      },
      getTransaction: { verb: 'GET', path: '/finance/transactions/{id}', wrap: 'transaction' },
      categorizeTransaction: { verb: 'PATCH', path: '/finance/transactions/{id}' },
      setTransactionTransfer: {
        verb: 'PUT',
        path: '/finance/transactions/{id}/transfer',
        wrap: 'transaction',
      },
      bulkEditTransactions: { verb: 'POST', path: '/finance/transactions/bulk', wrap: 'result' },
      listBulkRuns: { verb: 'GET', path: '/finance/bulk-runs', wrap: 'runs' },
      undoBulkRun: { verb: 'POST', path: '/finance/bulk-runs/{id}/undo', wrap: 'result' },
      getTransactionLock: { verb: 'GET', path: '/finance/transactions/{id}/lock', wrap: 'lock' },
      unlockTransaction: { verb: 'POST', path: '/finance/transactions/{id}/unlock', wrap: 'lock' },
      relockTransaction: { verb: 'POST', path: '/finance/transactions/{id}/relock', wrap: 'lock' },
      listReconciliations: {
        verb: 'GET',
        path: '/finance/reconciliations',
        wrap: 'reconciliations',
      },
      reconcileAccount: {
        verb: 'POST',
        path: '/finance/reconciliations',
        wrap: 'reconciliation',
        flat: ['statement_balance'],
      },
      reconcileSuggestion: { verb: 'GET', path: '/finance/accounts/{id}/reconcile' },
      unlockReconciliation: {
        verb: 'POST',
        path: '/finance/reconciliations/{id}/unlock',
        wrap: 'reconciliation',
      },
    },
  ],
  [
    CategoryService,
    {
      listCategories: { verb: 'GET', path: '/finance/categories', wrap: 'categories' },
      categoryReview: { verb: 'GET', path: '/finance/category-review' },
      recategorize: { verb: 'POST', path: '/finance/category-review/apply' },
      explainCategory: { verb: 'GET', path: '/finance/transactions/{id}/category-explanation' },
      previewCategoryScope: {
        verb: 'GET',
        path: '/finance/transactions/{id}/category-scope/preview',
      },
      categorizeScoped: { verb: 'POST', path: '/finance/transactions/{id}/category-scope' },
      listRules: { verb: 'GET', path: '/finance/rules', wrap: 'rules' },
      createRule: { verb: 'POST', path: '/finance/rules', wrap: 'rule' },
      updateRule: { verb: 'PATCH', path: '/finance/rules/{id}', wrap: 'rule' },
      deleteRule: { verb: 'DELETE', path: '/finance/rules/{id}' },
      previewRule: { verb: 'POST', path: '/finance/rules/preview' },
      reorderRules: { verb: 'PUT', path: '/finance/rules/order', wrap: 'rules' },
      applyRule: { verb: 'POST', path: '/finance/rules/{id}/apply' },
      listMerchantNoAuto: { verb: 'GET', path: '/finance/merchant-noauto', wrap: 'merchants' },
      addMerchantNoAuto: { verb: 'POST', path: '/finance/merchant-noauto', wrap: 'merchant' },
      deleteMerchantNoAuto: { verb: 'DELETE', path: '/finance/merchant-noauto/{id}' },
    },
  ],
  [
    ReceiptService,
    {
      listReceipts: { verb: 'GET', path: '/finance/receipts' },
      getReceipt: { verb: 'GET', path: '/finance/receipts/{id}', wrap: 'receipt' },
      listReceiptCandidates: {
        verb: 'GET',
        path: '/finance/receipts/{id}/candidates',
        wrap: 'candidates',
      },
      matchReceipt: { verb: 'POST', path: '/finance/receipts/{id}/match', wrap: 'receipt' },
      markReceiptPaidOther: {
        verb: 'POST',
        path: '/finance/receipts/{id}/paid-other',
        wrap: 'receipt',
      },
      unlinkReceipt: { verb: 'POST', path: '/finance/receipts/{id}/unlink', wrap: 'receipt' },
      listTransactionReceipts: {
        verb: 'GET',
        path: '/finance/transactions/{id}/receipts',
        wrap: 'receipts',
      },
    },
  ],
  [
    LinkService,
    {
      listLinkSuggestions: { verb: 'GET', path: '/finance/links/suggestions', wrap: 'suggestions' },
      confirmLink: { verb: 'POST', path: '/finance/links/confirm' },
      rejectLink: { verb: 'POST', path: '/finance/links/reject' },
    },
  ],
  [
    SavedViewService,
    {
      listSavedViews: { verb: 'GET', path: '/finance/views', wrap: 'views' },
      createSavedView: { verb: 'POST', path: '/finance/views', wrap: 'view' },
      updateSavedView: { verb: 'PATCH', path: '/finance/views/{id}', wrap: 'view' },
      deleteSavedView: { verb: 'DELETE', path: '/finance/views/{id}' },
    },
  ],
  [ImportService, { listImports: { verb: 'GET', path: '/finance/imports', wrap: 'imports' } }],
  [
    BankService,
    {
      getBankStatus: { verb: 'GET', path: '/finance/bank/status' },
      listBanks: { verb: 'GET', path: '/finance/bank/aspsps', wrap: 'banks' },
      startBankLink: { verb: 'POST', path: '/finance/bank/links' },
      deleteBankConnection: { verb: 'DELETE', path: '/finance/bank/connections/{id}' },
    },
  ],
]

const STRING_MONEY: readonly [DescService, Table][] = [
  [
    ReportService,
    {
      getReview: { verb: 'GET', path: '/reports/review' },
      getReportPrefs: { verb: 'GET', path: '/reports/prefs' },
      setReportPrefs: { verb: 'PUT', path: '/reports/prefs' },
    },
  ],
  [FxService, { getFxStatus: { verb: 'GET', path: '/fx/status' } }],
  // Stage 4: «Подписки» and «Договоры» (api/subscriptions.yaml).
  [
    SubscriptionService,
    {
      listSubscriptions: { verb: 'GET', path: '/subscriptions' },
      createSubscription: { verb: 'POST', path: '/subscriptions', wrap: 'subscription' },
      getSubscriptionSummary: { verb: 'GET', path: '/subscriptions/summary' },
      detectSubscriptions: { verb: 'POST', path: '/subscriptions/detect' },
      listSubscriptionSignals: { verb: 'GET', path: '/subscriptions/signals' },
      updateSubscriptionSignal: { verb: 'PATCH', path: '/subscriptions/signals/{id}' },
      dismissSubscriptionEvent: { verb: 'POST', path: '/subscriptions/events/{id}/dismiss' },
      getSubscription: { verb: 'GET', path: '/subscriptions/{id}' },
      updateSubscription: { verb: 'PATCH', path: '/subscriptions/{id}', wrap: 'subscription' },
      deleteSubscription: { verb: 'DELETE', path: '/subscriptions/{id}' },
      mergeSubscription: { verb: 'POST', path: '/subscriptions/{id}/merge' },
      splitSubscription: { verb: 'POST', path: '/subscriptions/{id}/split' },
      listSubscriptionPromos: { verb: 'GET', path: '/subscriptions/{id}/promos' },
      setSubscriptionPromo: { verb: 'PUT', path: '/subscriptions/{id}/promo', wrap: 'promo' },
      dismissSubscriptionPromo: { verb: 'DELETE', path: '/subscriptions/{id}/promos/{promo_id}' },
    },
  ],
  [
    ContractService,
    {
      listContracts: { verb: 'GET', path: '/subscriptions/contracts' },
      acceptTermsSuggestion: {
        verb: 'POST',
        path: '/subscriptions/terms-suggestions/{id}/accept',
        wrap: 'subscription',
        query: ['share'],
      },
      dismissTermsSuggestion: {
        verb: 'POST',
        path: '/subscriptions/terms-suggestions/{id}/dismiss',
      },
      markCancellationSent: {
        verb: 'POST',
        path: '/subscriptions/{id}/cancellation',
        wrap: 'subscription',
      },
      undoCancellation: {
        verb: 'DELETE',
        path: '/subscriptions/{id}/cancellation',
        wrap: 'subscription',
      },
      confirmCancellation: {
        verb: 'POST',
        path: '/subscriptions/{id}/cancellation/confirm',
        wrap: 'subscription',
      },
      cancellationLetter: { verb: 'POST', path: '/subscriptions/{id}/cancellation/letter' },
      setSubscriptionTerms: {
        verb: 'PUT',
        path: '/subscriptions/{id}/terms',
        wrap: 'subscription',
      },
      extractSubscriptionTerms: { verb: 'POST', path: '/subscriptions/{id}/terms/extract' },
      linkSubscriptionDocument: { verb: 'POST', path: '/subscriptions/{id}/documents' },
      unlinkSubscriptionDocument: {
        verb: 'DELETE',
        path: '/subscriptions/{id}/documents/{document_id}',
      },
    },
  ],
  [
    PoolService,
    {
      listPoolDebts: { verb: 'GET', path: '/subscriptions/pools' },
      getSubscriptionPool: { verb: 'GET', path: '/subscriptions/{id}/pool', wrap: 'pool' },
      setSubscriptionPoolMembers: {
        verb: 'PUT',
        path: '/subscriptions/{id}/pool/members',
        wrap: 'pool',
      },
      addSubscriptionPoolPayment: {
        verb: 'POST',
        path: '/subscriptions/{id}/pool/payments',
        wrap: 'pool',
      },
      deleteSubscriptionPoolPayment: {
        verb: 'DELETE',
        path: '/subscriptions/{id}/pool/payments/{payment_id}',
        wrap: 'pool',
      },
      listSubscriptionPoolCandidates: { verb: 'GET', path: '/subscriptions/{id}/pool/candidates' },
      assignSubscriptionPoolCredit: {
        verb: 'PUT',
        path: '/subscriptions/{id}/pool/assign',
        wrap: 'pool',
      },
    },
  ],
  // «Долги нам» (api/receivables.yaml).
  [
    ReceivableService,
    {
      listReceivables: { verb: 'GET', path: '/receivables' },
      createReceivable: { verb: 'POST', path: '/receivables', wrap: 'receivable' },
      listReceivableOrigins: { verb: 'GET', path: '/receivables/origin-candidates', wrap: 'items' },
      checkReceivables: { verb: 'POST', path: '/receivables/check' },
      updateReceivable: { verb: 'PUT', path: '/receivables/{id}', wrap: 'receivable' },
      deleteReceivable: { verb: 'DELETE', path: '/receivables/{id}' },
      setReceivableStatus: { verb: 'POST', path: '/receivables/{id}/status', wrap: 'receivable' },
      listReceivableCandidates: {
        verb: 'GET',
        path: '/receivables/{id}/candidates',
        wrap: 'items',
      },
      settleReceivable: { verb: 'PUT', path: '/receivables/{id}/settle', wrap: 'receivable' },
      unsettleReceivable: { verb: 'DELETE', path: '/receivables/{id}/settle', wrap: 'receivable' },
    },
  ],
  // «Mahnungen» (api/dunning.yaml).
  [
    DunningService,
    {
      listDunning: { verb: 'GET', path: '/dunning' },
      createDunning: { verb: 'POST', path: '/dunning', wrap: 'letter' },
      checkDunning: { verb: 'POST', path: '/dunning/check' },
      getDunning: { verb: 'GET', path: '/dunning/{id}', wrap: 'letter' },
      updateDunning: { verb: 'PUT', path: '/dunning/{id}', wrap: 'letter' },
      deleteDunning: { verb: 'DELETE', path: '/dunning/{id}' },
      setDunningStatus: { verb: 'POST', path: '/dunning/{id}/status', wrap: 'letter' },
      listDunningPaymentCandidates: {
        verb: 'GET',
        path: '/dunning/{id}/payment-candidates',
        wrap: 'items',
      },
      setDunningPayment: { verb: 'PUT', path: '/dunning/{id}/payment', wrap: 'letter' },
      clearDunningPayment: { verb: 'DELETE', path: '/dunning/{id}/payment', wrap: 'letter' },
      buildDunningReply: { verb: 'POST', path: '/dunning/{id}/reply' },
    },
  ],
]

// Stage 4, part 2: «Аренда», «Коммуналка», «Страхование» and «Гарантии» with the parcels; their
// REST APIs write money as an amount string.
const OBLIGATIONS: readonly [DescService, Table][] = [
  // «Аренда» (api/rent.yaml).
  [
    RentService,
    {
      getRent: { verb: 'GET', path: '/rent' },
      checkRent: { verb: 'POST', path: '/rent/check' },
      createLease: { verb: 'POST', path: '/rent/leases', body: 'lease', wrap: 'lease' },
      updateLease: { verb: 'PUT', path: '/rent/leases/{id}', body: 'lease', wrap: 'lease' },
      deleteLease: { verb: 'DELETE', path: '/rent/leases/{id}' },
      setLeaseStatus: { verb: 'POST', path: '/rent/leases/{id}/status', wrap: 'lease' },
      addStep: { verb: 'POST', path: '/rent/leases/{id}/steps', body: 'step', wrap: 'step' },
      updateStep: { verb: 'PUT', path: '/rent/steps/{id}', body: 'step', wrap: 'step' },
      deleteStep: { verb: 'DELETE', path: '/rent/steps/{id}' },
      addIncreaseRequest: {
        verb: 'POST',
        path: '/rent/leases/{id}/requests',
        body: 'request',
        wrap: 'request',
      },
      updateIncreaseRequest: {
        verb: 'PUT',
        path: '/rent/requests/{id}',
        body: 'request',
        wrap: 'request',
      },
      deleteIncreaseRequest: { verb: 'DELETE', path: '/rent/requests/{id}' },
      buildIncreaseRequestLetter: {
        verb: 'GET',
        path: '/rent/requests/{id}/letter',
        wrap: 'letter',
      },
      buildRuegeLetter: { verb: 'GET', path: '/rent/leases/{id}/letter', wrap: 'letter' },
      createStatement: {
        verb: 'POST',
        path: '/rent/statements',
        body: 'statement',
        wrap: 'statement',
      },
      updateStatement: {
        verb: 'PUT',
        path: '/rent/statements/{id}',
        body: 'statement',
        wrap: 'statement',
      },
      deleteStatement: { verb: 'DELETE', path: '/rent/statements/{id}' },
      buildStatementLetter: { verb: 'GET', path: '/rent/statements/{id}/letter', wrap: 'letter' },
    },
  ],
  // «Коммуналка» (api/utilities.yaml); the meter photo stays a plain upload.
  [
    UtilityService,
    {
      getUtilities: { verb: 'GET', path: '/utilities' },
      checkUtilities: { verb: 'POST', path: '/utilities/check' },
      createUtilityContract: {
        verb: 'POST',
        path: '/utilities/contracts',
        body: 'contract',
        wrap: 'contract',
      },
      updateUtilityContract: {
        verb: 'PUT',
        path: '/utilities/contracts/{id}',
        body: 'contract',
        wrap: 'contract',
      },
      deleteUtilityContract: { verb: 'DELETE', path: '/utilities/contracts/{id}' },
      addUtilityReading: {
        verb: 'POST',
        path: '/utilities/contracts/{id}/readings',
        body: 'reading',
        wrap: 'reading',
      },
      deleteUtilityReading: { verb: 'DELETE', path: '/utilities/readings/{id}' },
      createUtilityMeter: { verb: 'POST', path: '/utilities/meters', body: 'meter', wrap: 'meter' },
      updateUtilityMeter: {
        verb: 'PUT',
        path: '/utilities/meters/{id}',
        body: 'meter',
        wrap: 'meter',
      },
      deleteUtilityMeter: { verb: 'DELETE', path: '/utilities/meters/{id}' },
      addUtilityMeterReading: {
        verb: 'POST',
        path: '/utilities/meters/{id}/readings',
        body: 'reading',
        wrap: 'reading',
      },
      addUtilityPrice: { verb: 'POST', path: '/utilities/contracts/{id}/prices', wrap: 'price' },
      deleteUtilityPrice: { verb: 'DELETE', path: '/utilities/contracts/{id}/prices/{price_id}' },
      createUtilitySwitch: {
        verb: 'POST',
        path: '/utilities/switches',
        body: 'switch',
        wrap: 'switch',
      },
      updateUtilitySwitch: {
        verb: 'PUT',
        path: '/utilities/switches/{id}',
        body: 'switch',
        wrap: 'switch',
      },
      deleteUtilitySwitch: { verb: 'DELETE', path: '/utilities/switches/{id}' },
      confirmUtilitySwitch: {
        verb: 'POST',
        path: '/utilities/switches/{id}/confirm',
        wrap: 'switch',
      },
      markUtilitySwitchStep: { verb: 'PUT', path: '/utilities/switches/{id}/steps/{step}' },
      unmarkUtilitySwitchStep: { verb: 'DELETE', path: '/utilities/switches/{id}/steps/{step}' },
      applyUtilityLetter: { verb: 'POST', path: '/utilities/letters/{id}/apply', wrap: 'letter' },
      ignoreUtilityLetter: { verb: 'POST', path: '/utilities/letters/{id}/ignore' },
      scanUtilityLetter: { verb: 'POST', path: '/utilities/letters/scan' },
      backfillUtilityLetters: { verb: 'POST', path: '/utilities/letters/backfill' },
    },
  ],
  // «Страхование» (api/inventory.yaml); the claim pack stays a plain download.
  [
    InventoryService,
    {
      listInventoryItems: { verb: 'GET', path: '/inventory/items' },
      createInventoryItem: { verb: 'POST', path: '/inventory/items', body: 'item', wrap: 'item' },
      updateInventoryItem: {
        verb: 'PUT',
        path: '/inventory/items/{id}',
        body: 'item',
        wrap: 'item',
      },
      deleteInventoryItem: { verb: 'DELETE', path: '/inventory/items/{id}' },
      setInventoryItemVisibility: {
        verb: 'PUT',
        path: '/inventory/items/{id}/visibility',
        wrap: 'item',
      },
      addInventoryAttachment: {
        verb: 'POST',
        path: '/inventory/items/{id}/attachments',
        wrap: 'item',
      },
      deleteInventoryAttachment: {
        verb: 'DELETE',
        path: '/inventory/items/{id}/attachments/{attachment_id}',
      },
      listInventoryCandidates: { verb: 'GET', path: '/inventory/candidates' },
      importInventoryCandidates: { verb: 'POST', path: '/inventory/import' },
      getInventoryHausrat: { verb: 'GET', path: '/inventory/hausrat', wrap: 'hausrat' },
      saveInventoryHausrat: { verb: 'PUT', path: '/inventory/hausrat', wrap: 'hausrat' },
      setInventoryPrivateShare: { verb: 'PUT', path: '/inventory/private-share', wrap: 'hausrat' },
    },
  ],
  // «Гарантии и возвраты» and the parcels (api/shipments.yaml).
  [
    ShipmentService,
    {
      listShipments: {
        verb: 'GET',
        path: '/shipments',
        rename: PAGE,
        out: (json) => {
          const j = (json ?? {}) as {
            items?: unknown[]
            next_cursor?: string | null
            total?: number
          }
          return {
            items: j.items ?? [],
            page: { next_page_token: j.next_cursor ?? '', total_size: j.total ?? 0 },
          }
        },
      },
      addShipment: {
        verb: 'POST',
        path: '/shipments',
        out: (json, status) => ({ shipment: json, created: status === 201 }),
      },
      listCarriers: { verb: 'GET', path: '/shipments/carriers', wrap: 'items' },
      detectCarrier: { verb: 'GET', path: '/shipments/detect' },
      getShipment: { verb: 'GET', path: '/shipments/{id}', wrap: 'shipment' },
      updateShipment: { verb: 'PATCH', path: '/shipments/{id}', wrap: 'shipment' },
      deleteShipment: { verb: 'DELETE', path: '/shipments/{id}' },
      refreshShipment: { verb: 'POST', path: '/shipments/{id}/refresh', wrap: 'shipment' },
      listPurchases: { verb: 'GET', path: '/shipments/purchases' },
      getPurchaseSummary: { verb: 'GET', path: '/shipments/purchases/summary' },
      checkPurchases: { verb: 'POST', path: '/shipments/purchases/check' },
      updatePurchase: { verb: 'PATCH', path: '/shipments/purchases/{id}', wrap: 'purchase' },
      listReturns: { verb: 'GET', path: '/shipments/returns' },
      startReturn: { verb: 'POST', path: '/shipments/returns', wrap: 'return' },
      decideReturn: { verb: 'POST', path: '/shipments/returns/{id}/decide', wrap: 'return' },
      listRefundCandidates: {
        verb: 'GET',
        path: '/shipments/returns/{id}/candidates',
        wrap: 'items',
      },
    },
  ],
]

// Stage 5: «План и капитал» (api/budget.yaml, api/networth.yaml, api/settle.yaml, …).
const PLAN: readonly [DescService, Table][] = [
  [
    BudgetService,
    {
      getBudgetOverview: { verb: 'GET', path: '/budget/overview' },
      saveBudgetSettings: { verb: 'PUT', path: '/budget/settings', wrap: 'settings' },
      createBudgetEnvelope: { verb: 'POST', path: '/budget/envelopes', wrap: 'envelope' },
      updateBudgetEnvelope: { verb: 'PUT', path: '/budget/envelopes/{id}', wrap: 'envelope' },
      deleteBudgetEnvelope: { verb: 'DELETE', path: '/budget/envelopes/{id}' },
      createBudgetPot: { verb: 'POST', path: '/budget/pots', wrap: 'pot' },
      updateBudgetPot: { verb: 'PUT', path: '/budget/pots/{id}', wrap: 'pot' },
      deleteBudgetPot: { verb: 'DELETE', path: '/budget/pots/{id}' },
      addBudgetPotMove: { verb: 'POST', path: '/budget/pots/{id}/moves', wrap: 'move' },
      deleteBudgetPotMove: { verb: 'DELETE', path: '/budget/pots/{id}/moves/{move_id}' },
      saveBudgetAllowance: { verb: 'PUT', path: '/budget/allowance', wrap: 'allowance' },
      deleteBudgetAllowance: { verb: 'DELETE', path: '/budget/allowance' },
      checkBudget: { verb: 'POST', path: '/budget/check' },
    },
  ],
  [
    NetWorthService,
    {
      getNetWorth: { verb: 'GET', path: '/networth' },
      rebuildNetWorth: { verb: 'POST', path: '/networth/rebuild' },
      setNetWorthShares: { verb: 'PUT', path: '/networth/shares/{kind}/{id}' },
      resetNetWorthShares: { verb: 'DELETE', path: '/networth/shares/{kind}/{id}' },
      setNetWorthOptIn: { verb: 'PUT', path: '/networth/opt-in/{kind}/{id}' },
      createNetWorthAsset: { verb: 'POST', path: '/networth/assets', body: 'asset', wrap: 'asset' },
      updateNetWorthAsset: {
        verb: 'PUT',
        path: '/networth/assets/{id}',
        body: 'asset',
        wrap: 'asset',
      },
      deleteNetWorthAsset: { verb: 'DELETE', path: '/networth/assets/{id}' },
      createNetWorthLiability: {
        verb: 'POST',
        path: '/networth/liabilities',
        body: 'liability',
        wrap: 'liability',
      },
      getNetWorthLiability: { verb: 'GET', path: '/networth/liabilities/{id}' },
      updateNetWorthLiability: {
        verb: 'PUT',
        path: '/networth/liabilities/{id}',
        body: 'liability',
        wrap: 'liability',
      },
      deleteNetWorthLiability: { verb: 'DELETE', path: '/networth/liabilities/{id}' },
      saveNetWorthSavingsTerm: {
        verb: 'PUT',
        path: '/networth/savings-terms/{account_id}',
        wrap: 'term',
      },
      deleteNetWorthSavingsTerm: { verb: 'DELETE', path: '/networth/savings-terms/{account_id}' },
    },
  ],
  [
    InvestService,
    {
      getInvestSummary: { verb: 'GET', path: '/invest/summary' },
      getInvestYears: { verb: 'GET', path: '/invest/years' },
      listBrokerAccounts: { verb: 'GET', path: '/invest/accounts' },
      setExemptionOrder: { verb: 'PUT', path: '/invest/accounts/{account_id}/exemptions/{year}' },
      listPositions: { verb: 'GET', path: '/invest/positions' },
      listBrokerEvents: {
        verb: 'GET',
        path: '/invest/events',
        rename: PAGE,
        out: (json) => {
          const j = (json ?? {}) as { items?: unknown[]; next_cursor?: string | null }
          return { items: j.items ?? [], page: { next_page_token: j.next_cursor ?? '' } }
        },
      },
      getCapitalIncome: { verb: 'GET', path: '/invest/income' },
      listImports: { verb: 'GET', path: '/invest/imports' },
      getUpcomingVests: { verb: 'GET', path: '/invest/upcoming-vests', wrap: 'schedule' },
      getIbkrConnections: { verb: 'GET', path: '/invest/ibkr' },
      syncIbkr: { verb: 'POST', path: '/invest/ibkr/sync' },
      backfillIbkr: { verb: 'POST', path: '/invest/ibkr/backfill' },
      addIbkrConnection: { verb: 'POST', path: '/invest/ibkr/connections', wrap: 'connection' },
      updateIbkrConnection: {
        verb: 'PATCH',
        path: '/invest/ibkr/connections/{id}',
        wrap: 'connection',
      },
      deleteIbkrConnection: { verb: 'DELETE', path: '/invest/ibkr/connections/{id}' },
      syncIbkrConnection: {
        verb: 'POST',
        path: '/invest/ibkr/connections/{id}/sync',
        wrap: 'import',
      },
      backfillIbkrConnection: {
        verb: 'POST',
        path: '/invest/ibkr/connections/{id}/backfill',
        wrap: 'import',
      },
      classifyInstrument: { verb: 'PATCH', path: '/invest/instruments/{id}', wrap: 'instrument' },
      setInstrumentPrice: { verb: 'PUT', path: '/invest/instruments/{id}/prices/{date}' },
      createTransfer: { verb: 'POST', path: '/invest/transfers', wrap: 'transfer' },
      getTransfer: { verb: 'GET', path: '/invest/transfers/{id}', wrap: 'transfer' },
      setTransferLots: { verb: 'PUT', path: '/invest/transfers/{id}/lots', wrap: 'transfer' },
      deleteTransferLots: { verb: 'DELETE', path: '/invest/transfers/{id}/lots' },
      suggestTransferLots: { verb: 'GET', path: '/invest/transfers/{id}/lot-suggestions' },
      confirmTaxStatement: { verb: 'POST', path: '/invest/tax-statements/{id}/confirm' },
    },
  ],
  [
    PayrollService,
    {
      listPayslips: { verb: 'GET', path: '/payroll/payslips', wrap: 'items' },
      fixPayslip: { verb: 'PUT', path: '/payroll/payslips/{id}' },
      getWageSummary: { verb: 'GET', path: '/payroll/summary', wrap: 'items' },
      listPayslipNotices: { verb: 'GET', path: '/payroll/notices', wrap: 'items' },
      dismissPayslipNotice: { verb: 'POST', path: '/payroll/notices/{id}/dismiss' },
      listSalaryMatches: { verb: 'GET', path: '/payroll/salary', wrap: 'items' },
      checkSalary: { verb: 'POST', path: '/payroll/salary/check' },
      getTransactionSalary: {
        verb: 'GET',
        path: '/payroll/salary/transactions/{id}',
        wrap: 'items',
      },
      setPayslipSalary: { verb: 'PUT', path: '/payroll/payslips/{id}/salary' },
    },
  ],
  [
    PensionService,
    {
      getPensionOverview: { verb: 'GET', path: '/pension/overview' },
      savePensionProfile: { verb: 'PUT', path: '/pension/profile', wrap: 'profile' },
      addPensionStatement: { verb: 'POST', path: '/pension/statements', wrap: 'statement' },
      updatePensionStatement: {
        verb: 'PATCH',
        path: '/pension/statements/{id}',
        wrap: 'statement',
      },
      deletePensionStatement: { verb: 'DELETE', path: '/pension/statements/{id}' },
      addPensionProduct: { verb: 'POST', path: '/pension/products', wrap: 'product' },
      updatePensionProduct: { verb: 'PATCH', path: '/pension/products/{id}', wrap: 'product' },
      deletePensionProduct: { verb: 'DELETE', path: '/pension/products/{id}' },
      checkPension: { verb: 'POST', path: '/pension/check' },
    },
  ],
  [
    SettleService,
    {
      getSettle: { verb: 'GET', path: '/settle' },
      updateSettleSettings: { verb: 'PUT', path: '/settle/settings', wrap: 'settings' },
      checkSettle: { verb: 'POST', path: '/settle/check' },
      setSettleAccountMode: { verb: 'PUT', path: '/settle/accounts/{id}' },
      createSettleEntry: { verb: 'POST', path: '/settle/entries', wrap: 'entry' },
      deleteSettleEntry: { verb: 'DELETE', path: '/settle/entries/{id}' },
      listSettleBookings: { verb: 'GET', path: '/settle/bookings' },
      setSettleOverride: { verb: 'PUT', path: '/settle/bookings/{id}/override' },
    },
  ],
]

// An email's detail-only fields left out of a list item (EmailSummary).
function summaries(json: unknown): unknown {
  const j = (json ?? {}) as { items?: Record<string, unknown>[] }
  const detail = new Set(['body_text', 'to', 'llm_model', 'attachments', 'actions'])
  return {
    ...j,
    items: (j.items ?? []).map((e) =>
      Object.fromEntries(Object.entries(e).filter(([k]) => !detail.has(k))),
    ),
  }
}

// A documents page of REST (items, next_cursor, total) as ListDocumentsResponse.
const documentsPage = (json: unknown) => {
  const j = (json ?? {}) as { items?: unknown[]; next_cursor?: string | null; total?: number }
  return {
    items: j.items ?? [],
    page: { next_page_token: j.next_cursor ?? '', total_size: j.total ?? 0 },
  }
}

// «Входящие» and «Бумаги и дела» (stage 6): the mail tab and the Google connection, the documents
// with their paper work, the scanner folder and the share links.
const PAPERS: readonly [DescService, Table][] = [
  [
    DocumentService,
    {
      listDocuments: {
        verb: 'GET',
        path: '/documents',
        rename: PAGE,
        out: documentsPage,
      },
      getDocumentFacets: { verb: 'GET', path: '/documents/facets' },
      getDocument: { verb: 'GET', path: '/documents/{id}', wrap: 'document' },
      updateDocument: { verb: 'PATCH', path: '/documents/{id}', wrap: 'document' },
      deleteDocument: { verb: 'DELETE', path: '/documents/{id}' },
      listRelatedDocumentRecords: { verb: 'GET', path: '/documents/{id}/related' },
      getDocumentVersions: {
        verb: 'GET',
        path: '/documents/{id}/versions',
        // REST writes «no source» as "", the RPC leaves the optional enum unset.
        out: (json) => {
          const j = (json ?? {}) as {
            chain?: { source?: string }[]
            candidates?: { source?: string }[]
          }
          const clean = (v: { source?: string }) => {
            const { source, ...rest } = v
            return source ? v : rest
          }
          return {
            ...j,
            chain: (j.chain ?? []).map(clean),
            candidates: (j.candidates ?? []).map(clean),
          }
        },
      },
      detectDocumentVersions: { verb: 'POST', path: '/documents/versions/detect' },
      setDocumentSupersedes: {
        verb: 'PUT',
        path: '/documents/{id}/supersedes',
        wrap: 'document',
        // Unset unlinks: REST says so with null.
        in: (r) => ({ ...r, older_id: r.older_id ?? null }),
      },
      listPdfPasswords: { verb: 'GET', path: '/documents/pdf-passwords' },
      addPdfPassword: { verb: 'POST', path: '/documents/pdf-passwords' },
      deletePdfPassword: { verb: 'DELETE', path: '/documents/pdf-passwords/{id}' },
      detectDocumentPages: { verb: 'POST', path: '/documents/{id}/pages/detect', wrap: 'document' },
      acceptDocumentPages: { verb: 'POST', path: '/documents/{id}/pages/accept' },
      dismissDocumentPages: {
        verb: 'POST',
        path: '/documents/{id}/pages/dismiss',
        wrap: 'document',
      },
      rotateDocumentPages: { verb: 'POST', path: '/documents/{id}/pages/rotate', wrap: 'document' },
      deleteDocumentPages: { verb: 'POST', path: '/documents/{id}/pages/delete', wrap: 'document' },
      mergeDocuments: { verb: 'POST', path: '/documents/{id}/merge', wrap: 'document' },
      reactivateDocument: { verb: 'POST', path: '/documents/{id}/reactivate', wrap: 'document' },
      restoreDocumentOriginal: {
        verb: 'POST',
        path: '/documents/{id}/restore-original',
        wrap: 'document',
      },
      getDocumentLineage: { verb: 'GET', path: '/documents/{id}/lineage' },
      listDuplexPairs: { verb: 'GET', path: '/documents/duplex' },
      createDuplexPair: { verb: 'POST', path: '/documents/duplex', wrap: 'pair' },
      acceptDuplexPair: {
        verb: 'POST',
        path: '/documents/duplex/accept/{id}',
        // REST takes the page lists as arrays, the RPC as PageNumbers (unset is not empty).
        in: (r) => ({
          ...r,
          drop_backs: (r.drop_backs as { pages?: number[] } | undefined)?.pages ?? [],
          rotate_backs: (r.rotate_backs as { pages?: number[] } | undefined)?.pages ?? [],
        }),
        out: (json, status) => ({ document: json, created: status === 201 }),
      },
      dismissDuplexPair: { verb: 'POST', path: '/documents/duplex/dismiss/{id}', wrap: 'pair' },
      undoDuplexPair: { verb: 'POST', path: '/documents/duplex/undo/{id}' },
      detectDocumentDuplex: { verb: 'POST', path: '/documents/{id}/duplex/detect' },
      getScanProfile: { verb: 'GET', path: '/documents/scan-profile', wrap: 'profile' },
      putScanProfile: { verb: 'PUT', path: '/documents/scan-profile', wrap: 'profile' },
    },
  ],
  [
    DriveService,
    {
      getDriveSettings: { verb: 'GET', path: '/drive/settings', wrap: 'settings' },
      saveDriveSettings: { verb: 'PUT', path: '/drive/settings', wrap: 'settings' },
      syncDrive: { verb: 'POST', path: '/drive/sync' },
      listDriveImports: { verb: 'GET', path: '/drive/imports', wrap: 'items' },
    },
  ],
  [
    CalendarService,
    {
      getCalendarSettings: { verb: 'GET', path: '/calendar/settings', wrap: 'settings' },
      saveCalendarSettings: { verb: 'PUT', path: '/calendar/settings', wrap: 'settings' },
      syncCalendar: { verb: 'POST', path: '/calendar/sync' },
      getWorkdays: { verb: 'GET', path: '/calendar/workdays', wrap: 'summary' },
      listDays: { verb: 'GET', path: '/calendar/days', wrap: 'items' },
      setDay: { verb: 'PUT', path: '/calendar/days/{date}', wrap: 'day' },
      resetDay: { verb: 'DELETE', path: '/calendar/days/{date}', wrap: 'day' },
      getWorkdaySources: { verb: 'GET', path: '/calendar/sources', wrap: 'sources' },
      refreshWorkdaySources: { verb: 'POST', path: '/calendar/sources/refresh' },
      setHiBobFeed: { verb: 'PUT', path: '/calendar/sources/hibob-feed', wrap: 'sources' },
      removeHiBobFeed: { verb: 'DELETE', path: '/calendar/sources/hibob-feed', wrap: 'sources' },
      importHiBobCurl: { verb: 'POST', path: '/calendar/sources/hibob-curl' },
    },
  ],
  [
    CasesService,
    {
      listCases: { verb: 'GET', path: '/cases' },
      createCase: { verb: 'POST', path: '/cases', wrap: 'case' },
      casesForSubject: { verb: 'GET', path: '/cases/for-subject' },
      listCaseSuggestions: { verb: 'GET', path: '/cases/suggestions' },
      acceptCaseSuggestion: { verb: 'POST', path: '/cases/suggestions/accept', wrap: 'case' },
      dismissCaseSuggestion: { verb: 'POST', path: '/cases/suggestions/dismiss' },
      getCase: { verb: 'GET', path: '/cases/{id}', wrap: 'case' },
      updateCase: { verb: 'PATCH', path: '/cases/{id}', wrap: 'case' },
      deleteCase: { verb: 'DELETE', path: '/cases/{id}' },
      setCaseVisibility: { verb: 'PUT', path: '/cases/{id}/visibility', wrap: 'case' },
      addCaseItem: { verb: 'POST', path: '/cases/{id}/items', wrap: 'case' },
      removeCaseItem: { verb: 'DELETE', path: '/cases/{id}/items/{item_id}' },
      addCaseTask: { verb: 'POST', path: '/cases/{id}/tasks', wrap: 'case' },
      caseSteps: { verb: 'GET', path: '/cases/{id}/steps' },
    },
  ],
  [
    ShareService,
    {
      listShareBundles: { verb: 'GET', path: '/share/bundles' },
      createShareBundle: { verb: 'POST', path: '/share/bundles' },
      getShareBundle: { verb: 'GET', path: '/share/bundles/{id}', wrap: 'bundle' },
      updateShareBundle: { verb: 'PATCH', path: '/share/bundles/{id}', wrap: 'bundle' },
      deleteShareBundle: { verb: 'DELETE', path: '/share/bundles/{id}' },
      revokeShareBundle: { verb: 'POST', path: '/share/bundles/{id}/revoke', wrap: 'bundle' },
      listShareCandidates: { verb: 'GET', path: '/share/candidates' },
      listShareSummaries: { verb: 'GET', path: '/share/summaries' },
    },
  ],
  [
    MailService,
    {
      getGoogleAccount: { verb: 'GET', path: '/google/account', wrap: 'account' },
      disconnectGoogle: { verb: 'DELETE', path: '/google/account' },
      syncGoogle: { verb: 'POST', path: '/google/sync' },
      getMailSummary: { verb: 'GET', path: '/mail/summary', wrap: 'summary' },
      // The fixtures list whole messages; a list item is their summary.
      listEmails: {
        verb: 'GET',
        path: '/mail/emails',
        rename: PAGE,
        out: (json) => paged('items')(summaries(json)),
      },
      listEmailMonths: { verb: 'GET', path: '/mail/emails/months' },
      getEmail: { verb: 'GET', path: '/mail/emails/{id}', wrap: 'email' },
      setEmailDone: { verb: 'POST', path: '/mail/emails/{id}/done', wrap: 'email' },
      requestEmailAction: { verb: 'POST', path: '/mail/emails/{id}/actions', wrap: 'action' },
      revertEmailAction: { verb: 'POST', path: '/mail/actions/{id}/revert' },
      listExtractions: {
        verb: 'GET',
        path: '/mail/extractions',
        rename: PAGE,
        out: paged('items'),
      },
      listExtractionMonths: { verb: 'GET', path: '/mail/extractions/months' },
      getExtraction: { verb: 'GET', path: '/mail/extractions/{id}', wrap: 'extraction' },
      updateExtraction: { verb: 'PATCH', path: '/mail/extractions/{id}', wrap: 'extraction' },
    },
  ],
]

export interface RestBackedService {
  service: DescService
  impl: Record<string, unknown>
}

// restBacked is every moved service with its methods forwarded to MSW.
export const restBacked: readonly RestBackedService[] = [
  ...FINANCE.map(([service, table]) => ({
    service,
    impl: {
      ...forward(service, table, 'object'),
      ...(service.typeName === ImportService.typeName ? importsImpl() : {}),
    },
  })),
  ...[...STRING_MONEY, ...OBLIGATIONS, ...PLAN, ...PAPERS].map(([service, table]) => ({
    service,
    impl: {
      ...forward(service, table, 'string'),
      ...(service.typeName === InvestService.typeName ? investImpl() : {}),
      ...(service.typeName === CalendarService.typeName ? calendarImpl() : {}),
    },
  })),
]

// The broker files went up as multipart with their options (REST: /invest/imports/tr-csv,
// /equateplus-csv, /pdf and their previews, /upcoming-vests); the RPCs name an upload
// (uploads.ts), whose file goes to the REST handlers as before.
interface InvestOptions {
  accountId?: string
  skipRows?: number[]
  isin?: string
  date?: string
  taxPaid?: number
}

// The HiBob export went up as multipart (REST: /calendar/sources/hibob-file); the RPC names an
// upload (uploads.ts) by id or, from the generic endpoint, by token, whose file goes to the REST
// handler as before.
function calendarImpl() {
  return {
    importHiBobFile: async (req: { uploadId: string; uploadToken: string }) => {
      const form = new FormData()
      form.append('file', uploaded(req.uploadToken || req.uploadId))
      const { json } = await send('/calendar/sources/hibob-file', form)
      return fromRest(CalendarService.method.importHiBobFile.output, json)
    },
  }
}

function investForm(uploadId: string, o: InvestOptions = {}, preview = false): FormData {
  const form = new FormData()
  if (o.accountId) form.append('account_id', o.accountId)
  if (!preview && o.skipRows && o.skipRows.length > 0)
    form.append('skip_rows', o.skipRows.join(','))
  if (o.date) form.append('date', o.date)
  if (o.isin) form.append('isin', o.isin)
  if (o.taxPaid) form.append('tax_paid', o.taxPaid === 1 ? 'sold' : 'payroll')
  form.append('file', uploaded(uploadId))
  return form
}

function investImpl() {
  const m = InvestService.method
  const path = (format: number) =>
    format === 1
      ? '/invest/imports/tr-csv'
      : format === 2
        ? '/invest/imports/equateplus-csv'
        : '/invest/imports/pdf'
  return {
    previewImport: async (req: { uploadId: string; format: number; options?: InvestOptions }) => {
      const { json } = await send(
        `${path(req.format)}/preview`,
        investForm(req.uploadId, req.options, true),
      )
      return fromRest(
        m.previewImport.output,
        req.format === 1 ? { trade_republic: json } : { equateplus: json },
      )
    },
    commitImport: async (req: { uploadId: string; format: number; options?: InvestOptions }) => {
      const { json } = await send(path(req.format), investForm(req.uploadId, req.options))
      return fromRest(m.commitImport.output, { import: json })
    },
    importUpcomingVests: async (req: { uploadId: string }) => {
      const form = new FormData()
      form.append('file', uploaded(req.uploadId))
      const { json } = await send('/invest/upcoming-vests', form)
      return fromRest(m.importUpcomingVests.output, { schedule: json })
    },
  }
}

// The import and its preview took the statement file itself (multipart); the RPCs name an upload
// (uploads.ts), whose file goes to the REST handlers as before.
function importsImpl() {
  return {
    previewImport: async (req: { uploadId: string; accountId?: string }) => {
      const form = new FormData()
      if (req.accountId) form.append('account_id', req.accountId)
      form.append('file', uploaded(req.uploadId))
      const { json } = await send('/finance/imports/preview', form)
      return fromRest(ImportService.method.previewImport.output, json)
    },
    commitImport: async (req: {
      uploadId: string
      accountId?: string
      visibility?: number
      skipRows: number[]
      skipRowsSet: boolean
    }) => {
      const form = new FormData()
      if (req.accountId) form.append('account_id', req.accountId)
      form.append('visibility', req.visibility === 2 ? 'household' : 'private')
      if (req.skipRowsSet) form.append('skip_rows', req.skipRows.join(','))
      form.append('file', uploaded(req.uploadId))
      const { json, status } = await send('/finance/imports', form)
      return fromRest(ImportService.method.commitImport.output, {
        import: json,
        created: status === 201,
      })
    },
  }
}

function uploaded(id: string): File {
  const f = uploads.get(id)
  if (!f) throw rpcError(AppError.NOT_FOUND, 'not_found', { code: Code.NotFound })
  return f
}

async function send(path: string, form: FormData) {
  const res = await fetch(`${window.location.origin}/api${path}`, {
    method: 'POST',
    body: form,
    headers: { 'X-Lifeholder-CSRF': '1' },
  })
  const text = await res.text()
  const json: unknown = text ? JSON.parse(text) : null
  if (!res.ok) throw problemError(res.status, json)
  return { json, status: res.status }
}

function forward(
  service: DescService,
  table: Table,
  money: NonNullable<RestShapeOptions['money']>,
): Record<string, unknown> {
  const impl: Record<string, unknown> = {}
  for (const [name, route] of Object.entries(table)) {
    const method = (service.method as Record<string, DescMethodUnary<DescMessage, DescMessage>>)[
      name
    ]
    if (!method) throw new Error(`${service.typeName} has no method ${name}`)
    impl[name] = (req: never) => call(method, route, money, req)
  }
  return impl
}

async function call(
  method: DescMethodUnary<DescMessage, DescMessage>,
  route: Route,
  money: NonNullable<RestShapeOptions['money']>,
  req: never,
) {
  const shaped = { ...(toRest(method.input, req, { money }) as Record<string, unknown>) }
  const rest = route.in ? route.in(shaped) : shaped
  const path = route.path.replace(/\{(\w+)\}/g, (_, k: string) => {
    const v = String(rest[k] ?? '')
    delete rest[k]
    return encodeURIComponent(v)
  })
  const headers: Record<string, string> = { 'X-Lifeholder-CSRF': '1' }
  for (const [field, header] of Object.entries(route.header ?? {})) {
    // Also kept in the body, as the REST request had it.
    if (rest[field] !== undefined) headers[header] = String(rest[field])
  }
  for (const f of route.flat ?? []) {
    const v = rest[f] as { amount?: string } | undefined
    if (v && typeof v === 'object') rest[f] = v.amount
  }
  // The body is one field's message: its fields go as the REST body, beside the path's.
  const fields: Record<string, unknown> = route.body
    ? { ...((rest[route.body] as Record<string, unknown> | undefined) ?? {}) }
    : rest
  // Request flags the REST API does not take (ids_set, skip_rows_set, lines_set).
  for (const k of Object.keys(fields)) if (k.endsWith('_set')) delete fields[k]
  const body: Record<string, unknown> = {}
  for (const [k, v] of Object.entries(fields)) body[route.rename?.[k] ?? k] = v
  let url = `${window.location.origin}/api${path}`
  const init: RequestInit = { method: route.verb, headers }
  const inQuery = new URLSearchParams()
  for (const k of route.query ?? []) {
    if (body[k] !== undefined && body[k] !== null && body[k] !== false)
      inQuery.set(k, String(body[k]))
    delete body[k]
  }
  if (inQuery.size > 0) url += `?${inQuery}`
  if (route.verb === 'GET' || route.verb === 'DELETE') {
    const q = new URLSearchParams()
    for (const [k, v] of Object.entries(body)) {
      if (v === undefined || v === null || v === '') continue
      q.set(k, Array.isArray(v) ? v.join(',') : String(v))
    }
    if (q.size > 0) url += `?${q}`
  } else if (Object.keys(body).length > 0) {
    init.body = JSON.stringify(body)
    headers['Content-Type'] = 'application/json'
  }
  const res = await fetch(url, init)
  const text = await res.text()
  const json: unknown = text ? JSON.parse(text) : null
  if (!res.ok) throw problemError(res.status, json)
  const out = route.out ? route.out(json, res.status) : route.wrap ? { [route.wrap]: json } : json
  return fromRest(method.output, out ?? {})
}

// The REST problem as the RPC error the server sends for it: its code is the catalogue reason.
function problemError(status: number, json: unknown) {
  const code = (json as { code?: string } | null)?.code ?? ''
  // A problem's field errors are the detail's params (the file that booked a vest already).
  const params: Record<string, string> = {}
  for (const e of (json as { errors?: { field?: string; message?: string }[] } | null)?.errors ??
    [])
    if (e.field && e.message) params[e.field] = e.message
  const app = (AppError as unknown as Record<string, number>)[code.toUpperCase()]
  const connect =
    status === 404
      ? Code.NotFound
      : status === 403
        ? Code.PermissionDenied
        : status === 409
          ? Code.FailedPrecondition
          : status === 429
            ? Code.ResourceExhausted
            : status >= 500
              ? Code.Internal
              : Code.InvalidArgument
  return rpcError((app ?? AppError.UNSPECIFIED) as AppError, code || `http_${status}`, {
    code: connect,
    params,
  })
}
