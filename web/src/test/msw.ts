import { cleanup } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { setupServer } from 'msw/node'
import { afterAll, afterEach, beforeAll } from 'vitest'
import {
  genericUploadHandler,
  hibobUploadHandler,
  investUploadHandler,
  uploadHandler,
} from './uploads.ts'

// The signed-in member lives in identity.ts now (IdentityService of the in-memory RPC server).
export { testMe } from './identity.ts'

// Default backend for shell tests; individual tests override with server.use(...).
export const defaultHandlers = [
  http.get('*/api/documents', () => HttpResponse.json({ items: [], next_cursor: null, total: 0 })),
  http.get('*/api/documents/duplex', () => HttpResponse.json({ items: [] })),
  http.get('*/api/documents/scan-profile', () =>
    HttpResponse.json({
      enabled: true,
      sources: ['drive'],
      filename_pattern: '^(\\d{14})_\\d{3}\\.pdf$',
      ts_layout: '20060102150405',
      window_s: 600,
      created_window_s: 900,
      order_prior: 'reversed',
      auto_merge: false,
      accepted: 0,
      flipped: 0,
      auto_merge_ready: false,
      stored: false,
    }),
  ),
  http.get('*/api/documents/facets', () =>
    HttpResponse.json({ merchants: [], types: [], tax_categories: [] }),
  ),
  http.get('*/api/shipments', () => HttpResponse.json({ items: [], next_cursor: null })),
  http.get('*/api/shipments/detect', ({ request }) =>
    HttpResponse.json({
      number: new URL(request.url).searchParams.get('number'),
      valid: true,
      carriers: [],
    }),
  ),
  http.get('*/api/shipments/carriers', () =>
    HttpResponse.json([
      { id: 'dhl', name: 'DHL', api_tracking: true },
      { id: 'hermes', name: 'Hermes', api_tracking: false },
      { id: 'other', name: 'Other', api_tracking: false },
    ]),
  ),
]

// Empty, unlinked state of every module the shell renders outside its own page: sidebar counters
// (mail triage, finance review, failed documents), Home's queue and «Состояние», and the Settings
// cards.
const zero = { amount: '0.00', currency: 'EUR' }
export const emptyModuleHandlers = [
  http.get('*/api/mail/summary', () =>
    HttpResponse.json({ triage: 0, receipts: 0, orders: 0, offers: 0, invoices: 0 }),
  ),
  http.get('*/api/mail/emails', () => HttpResponse.json({ items: [], next_cursor: null })),
  http.get('*/api/google/account', () =>
    HttpResponse.json({ configured: false, linked: false, capabilities: [] }),
  ),
  http.get('*/api/finance/summary', ({ request }) => {
    const q = new URL(request.url).searchParams
    return HttpResponse.json({
      from: q.get('from'),
      to: q.get('to'),
      income: zero,
      expenses: zero,
      net: zero,
      transactions: 0,
      review: 0,
      by_category: [],
    })
  }),
  http.get('*/api/finance/categories', () => HttpResponse.json([])),
  http.get('*/api/finance/accounts', () => HttpResponse.json([])),
  uploadHandler,
  investUploadHandler,
  hibobUploadHandler,
  genericUploadHandler,
  // The forecast and the tasks are RPCs now: test/rpcDefaults.ts answers them.
  http.get('*/api/finance/links/suggestions', () => HttpResponse.json([])),
  http.get('*/api/finance/transactions/:id/story', () =>
    HttpResponse.json({ candidates: [], can_edit: false }),
  ),
  http.get('*/api/finance/stories', () => HttpResponse.json([])),
  // Reconciliation lock and saved views (§9.56, §9.57): nothing locked, no views.
  http.get('*/api/finance/transactions/:id/lock', () =>
    HttpResponse.json({ locked: false, can_edit: true }),
  ),
  http.get('*/api/finance/views', () => HttpResponse.json([])),
  http.get('*/api/finance/health', () => HttpResponse.json({ accounts: [], debits: [] })),
  http.get('*/api/finance/bank/status', () =>
    HttpResponse.json({ configured: false, connections: [], links: [] }),
  ),
  http.get('*/api/invest/summary', ({ request }) =>
    HttpResponse.json({
      year: Number(new URL(request.url).searchParams.get('year')),
      value_eur: '0',
      by_broker: [],
      valued_at_cost: 0,
      dividends_eur: '0',
      foreign_tax_paid: '0',
      foreign_tax_creditable: '0',
      realized_eur: '0',
      stock_losses: [],
      exemption_ordered: '0',
      exemption_used: '0',
      exemption_allowance: '0',
      foreign_funds: 0,
      vorabpauschale: [],
      warnings: [],
    }),
  ),
  http.get('*/api/invest/ibkr', () => HttpResponse.json({ connected: false, schedule: '06:05' })),
  http.get('*/api/invest/upcoming-vests', () =>
    HttpResponse.json({ items: [], shares: '0', value_eur: '0.00', unvalued: 0, past: 0 }),
  ),
  http.get('*/api/payroll/salary', () => HttpResponse.json([])),
  http.get('*/api/payroll/salary/transactions/:id', () => HttpResponse.json([])),
  http.get('*/api/subscriptions/summary', () =>
    HttpResponse.json({
      monthly: '0.00',
      yearly: '0.00',
      shared_monthly: '0.00',
      active: 0,
      suggested: 0,
      open_events: 0,
      by_person: [],
      upcoming: [],
      deadlines: [],
    }),
  ),
  http.get('*/api/shipments/purchases/summary', () =>
    HttpResponse.json({
      awaiting: 0,
      announced: 0,
      overdue: 0,
      expected: '0.00',
      returns: [],
      ending: [],
      covered: 0,
    }),
  ),
  http.get('*/api/subscriptions/signals', () => HttpResponse.json({ items: [] })),
  // The «Долги нам» tab badge asks on every page.
  http.get('*/api/receivables', () =>
    HttpResponse.json({
      items: [],
      summary: {
        outstanding: '0.00',
        expected: 0,
        unknown_amount: 0,
        overdue: 0,
        proposed: 0,
        claim_soon: 0,
      },
    }),
  ),
  http.get('*/api/subscriptions/:id/promos', () => HttpResponse.json({ items: [] })),
  http.get('*/api/subscriptions/pools', () => HttpResponse.json({ items: [], totals: [] })),
  http.get('*/api/subscriptions/:id/pool', ({ params }) =>
    HttpResponse.json({
      subscription_id: String(params.id),
      editable: true,
      is_mine: true,
      owner_name: 'Вера',
      currency: 'EUR',
      cadence: 'monthly',
      amount: '0.00',
      monthly: '0.00',
      my_share: '0.00',
      my_monthly: '0.00',
      charged: '0.00',
      collected: '0.00',
      owed_to_me: '0.00',
      members: [],
      history: [],
    }),
  ),
  http.get('*/api/subscriptions', () => HttpResponse.json({ items: [] })),
  http.get('*/api/drive/settings', () =>
    HttpResponse.json({
      configured: false,
      enabled: false,
      folder_name: '',
      default_visibility: 'private',
      status: 'pending',
      imported_count: 0,
      connection: 'not_connected',
    }),
  ),
  http.get('*/api/drive/imports', () => HttpResponse.json([])),
  http.get('*/api/calendar/settings', () =>
    HttpResponse.json({
      configured: false,
      enabled: false,
      office_days: [],
      commute_km: '0',
      status: 'pending',
      lifeholder_calendar: false,
      connection: 'not_connected',
    }),
  ),
  http.get('*/api/emergency/overview', () =>
    HttpResponse.json({
      settings: { deadman_days: null, reviewed_on: null, armed: false, released: false },
      items: [],
      releases: [],
      partners: [],
      deadman_choices: [7, 14, 30, 60, 90, 180],
    }),
  ),
  http.post('*/api/emergency/presence', () => new HttpResponse(null, { status: 204 })),
]

export const server = setupServer(...defaultHandlers, ...emptyModuleHandlers)

// Call at the top of a test file that talks HTTP.
export function setupMswServer() {
  beforeAll(() => server.listen({ onUnhandledFrame: 'error' }))
  afterEach(() => {
    // Unmount first: a test that ends on a navigation leaves its transition pending, and the page
    // it commits would fetch against the defaults, or the next test's handlers ("unhandled").
    // setup.ts cleans up too, but its afterEach runs after this one (hooks unwind as a stack).
    cleanup()
    server.resetHandlers()
  })
  afterAll(() => server.close())
}
