// Routes of the visual run (web/e2e/visual/shoot.ts). `key` routes are screenshotted at desktop and
// phone width in light and dark; every route gets the horizontal overflow check at 360 and 390.
// Paths come from web/src/modules/*/index.ts (the hubs of app/hubs.ts); a new module adds its page
// here. The old addresses are covered by src/app/legacy.test.tsx.

// seed.ts uploads a real PDF under this name; the document page opens it.
export const visualPdfName = 'visual-rechnung.pdf'

export type Route = { name: string; path: string; key?: boolean }

// The tax views (/papers/tax/:year/:view/:section, modules/tax/paths.ts); 2025 is the year
// seed-tax-demo fills.
const taxViews = [
  'summary',
  'expenses',
  'expenses/purchases',
  'expenses/workroom',
  'expenses/trips',
  'expenses/insurances',
  'expenses/medical',
  'expenses/unterhalt',
  'expenses/nebenkosten',
  'declaration/items',
  'declaration/sheet',
  'declaration/checks',
  'year/params',
  'year/bescheid',
  'year/simulator',
]
const taxKey = new Set([
  'summary',
  'expenses/purchases',
  'expenses/trips',
  'expenses/unterhalt',
  'declaration/sheet',
  'year/params',
])

const key = (name: string, path: string): Route => ({ name, path, key: true })
const r = (name: string, path: string): Route => ({ name, path })

// docId is the document the document page opens; without one that page is left out.
export function routes(docId: string | undefined): Route[] {
  return [
    key('home', '/'),
    key('inbox', '/inbox'),
    // The mail's lists are one filter of the mail tab (?view=) since stage 6.
    ...['receipts', 'orders', 'offers', 'invoices', 'all'].map((t) =>
      r(`inbox_${t}`, `/inbox?view=${t}`),
    ),
    r('inbox_unparsed', '/inbox/unparsed'),
    r('inbox_decisions', '/inbox/decisions'),
    r('comments', '/comments'),
    key('tasks', '/papers/tasks'),
    key('documents', '/papers/documents'),
    ...(docId ? [key('document_detail', `/papers/documents/${docId}`)] : []),
    r('capture', '/inbox/capture'),
    r('capture_share', '/inbox/capture/share'),
    // «Задачи», «Сроки» and «Дела» are one tab since stage 6; its cases are a filter.
    r('tasks_cases', '/papers/tasks?kind=cases'),
    key('export', '/system/export'),
    key('retention', '/system/retention'),
    r('share_links', '/papers/documents/links'),
    key('money', '/money'),
    ...['receipts', 'accounts', 'views'].map((t) => r(`money_${t}`, `/money/${t}`)),
    r('forecast', '/plan/forecast'),
    // «На проверке» is one queue (the category check is its kind); it overflowed at 390 before.
    key('money_review', '/money/review'),
    r('money_review_groups', '/money/review?kind=groups'),
    key('money_analysis', '/money/analysis'),
    r('money_configure', '/money?configure=rules'),
    r('money_cash_sheet', '/money/accounts?add=cash'),
    key('budget', '/plan/budget'),
    r('fees', '/money/analysis/fees'),
    key('networth', '/plan/networth'),
    r('prices', '/money/analysis/prices'),
    r('receivables', '/obligations/receivables'),
    r('settle', '/plan/settle'),
    r('invest', '/plan/invest'),
    r('pension', '/plan/pension'),
    r('income', '/plan/income'),
    ...taxViews.map((v) =>
      (taxKey.has(v) ? key : r)(`tax_${v.replace('/', '_')}`, `/papers/tax/2025/${v}`),
    ),
    r('nebenkosten_redirect', '/nebenkosten'),
    r('dunning', '/obligations/dunning'),
    r('inventory', '/obligations/inventory'),
    r('rent', '/obligations/rent'),
    r('rent_increases', '/obligations/rent?view=increases'),
    r('rent_nk', '/obligations/rent?view=nk'),
    key('warranty', '/obligations/warranty'),
    r('warranty_returns', '/obligations/warranty?view=returns'),
    // The parcels left the inbox for «Гарантии и возвраты» (PLAN §2.2).
    r('warranty_parcels', '/obligations/warranty?view=parcels'),
    key('subscriptions', '/obligations/subscriptions'),
    r('subscriptions_contracts', '/obligations/contracts'),
    r('utilities', '/obligations/utilities'),
    r('emergency', '/papers/emergency'),
    r('health', '/papers/health'),
    r('permits', '/papers/permits'),
    r('chat', '/assistant'),
    key('llm-log', '/system/llm-log'),
    key('pipelines', '/system/automation'),
    r('pipelines_proposals', '/system/automation/proposals'),
    r('pipelines_runs', '/system/automation/runs'),
    key('health-sources', '/system/sources'),
    key('settings', '/system/settings'),
    key('settings_notifications', '/system/settings?section=notifications'),
    key('agents', '/system/agents'),
    key('agents_autonomy', '/system/agents/autonomy'),
    key('agents_calls', '/system/agents/calls'),
    key('agents_instructions', '/system/agents/instructions'),
    key('agents_schedules', '/system/agents/schedules'),
    r('not_found', '/definitely-not-here'),
  ]
}
