import type { RecordKind } from '../gen/lifeholder/common/v1/ref_pb.ts'
import { HUB_INFO, type HubId } from './hubs.ts'
import { DEFAULT_SCOPE, SCOPE_PARAM, type Scope } from './scope.tsx'

// The addresses of the app as a contract (owner decision fe-links_contract, ARCH-V2 §5.5): every
// link to a hub or a record is built here, an agent answer or a notification may cite one, and
// the old addresses redirect (app/legacy.ts). A record opens with one parameter on its hub page,
// ?open=<kind>:<id>, kind being the RecordKind name without its prefix, in lower case
// (RECORD_KIND_TAX_ITEM → tax_item), the subject kind the server already uses. RECORD_KIND_EXTENSION
// is no kind: a pack's or plugin's record carries its kind in Ref.kind_name (ADR 0002 §4).

export type RecordKindName = Exclude<
  Lowercase<keyof typeof RecordKind>,
  'unspecified' | 'extension'
>

export const OPEN_PARAM = 'open'
// Home's parameter for one decision of the queue (a plan is not a record kind).
export const DECISION_PARAM = 'decision'

interface RecordPage {
  // The page that lists the record.
  path: string
  // A record with a page of its own (a document's viewer): its links go there, and ?open= on the
  // list page still finds it (legacy).
  href?: (id: string) => string
  // Until that page reads ?open= itself: the URL it understands today (its own parameter).
  legacy?: (id: string) => { pathname?: string; params?: Record<string, string> }
}

// Where each kind of record opens. Pages that are not redesigned yet keep their own parameters
// (?task=, ?sub=); the shell translates ?open= for them (OpenParamAdapter in AppShell).
export const RECORD_PAGES: Readonly<Record<RecordKindName, RecordPage>> = {
  // Money reads ?open= itself (and rewrites the old ?tx=).
  transaction: { path: '/money' },
  // «Бумаги и дела → Документы»; a document opens on its own page (papers/document-view.html).
  document: {
    path: '/papers/documents',
    href: documentHref,
    legacy: (id) => ({ pathname: documentHref(id) }),
  },
  broker_account: { path: '/plan/invest', legacy: (id) => ({ params: { account: id } }) },
  // «Инвестиции → Операции» opens an event's drawer from ?event=.
  broker_event: {
    path: '/plan/invest/events',
    legacy: (id) => ({ params: { event: id } }),
  },
  // «Дела и сроки» reads ?open= itself, for a task and for a case.
  case: { path: '/papers/tasks' },
  comment_thread: { path: '/comments' },
  dunning_letter: { path: '/obligations/dunning' },
  // «Входящие → Почта» reads ?open= itself, for a message and for what was found in one.
  email: { path: '/inbox' },
  fee_hint: { path: '/money/analysis/fees' },
  mail_extraction: { path: '/inbox' },
  // «Доходы» lists the year's payslips (the old documents' filter=payroll redirects there).
  payslip: { path: '/plan/income' },
  // «Гарантии и возвраты» reads ?open= itself, for its returns and its parcels.
  purchase_return: { path: '/obligations/warranty' },
  shipment: { path: '/obligations/warranty' },
  // «Подписки» reads ?open= itself (and rewrites the old ?sub=).
  subscription: { path: '/obligations/subscriptions' },
  task: { path: '/papers/tasks' },
  // «Налоги» reads ?open= itself: /papers/tax sends a tax item to «Декларация → позиции», a
  // finding to «Декларация → проверки» and the records of «Расходы» to their section, of the year
  // ?year= names (links.record(kind, id, { params: { year } })) or else the default year
  // (modules/tax/paths.ts).
  tax_finding: { path: '/papers/tax' },
  tax_item: { path: '/papers/tax' },
  tax_trip: { path: '/papers/tax' },
  tax_purchase_line: { path: '/papers/tax' },
  tax_insurance: { path: '/papers/tax' },
  tax_unterhalt_recipient: { path: '/papers/tax' },
  tax_nebenkosten: { path: '/papers/tax' },
  utility_contract: { path: '/obligations/utilities' },
  utility_switch: { path: '/obligations/utilities' },
}

function documentHref(id: string): string {
  return `/papers/documents/${encodeURIComponent(id)}`
}

export const RECORD_KINDS = Object.keys(RECORD_PAGES) as RecordKindName[]

export function isRecordKind(v: string): v is RecordKindName {
  return Object.hasOwn(RECORD_PAGES, v)
}

export interface OpenRef {
  kind: RecordKindName
  id: string
}

// ?open=<kind>:<id>; null for anything else (an unknown kind, an empty or over-long id).
export function parseOpen(value: string | null): OpenRef | null {
  if (!value) return null
  const at = value.indexOf(':')
  if (at <= 0) return null
  const kind = value.slice(0, at)
  const id = value.slice(at + 1)
  if (!isRecordKind(kind) || id === '' || id.length > 64 || !/^[\w-]+$/.test(id)) return null
  return { kind, id }
}

export function formatOpen(ref: OpenRef): string {
  return `${ref.kind}:${ref.id}`
}

function withQuery(path: string, params: URLSearchParams): string {
  const qs = params.toString()
  return qs ? `${path}?${qs}` : path
}

function scoped(scope: Scope | undefined): URLSearchParams {
  const p = new URLSearchParams()
  if (scope && scope !== DEFAULT_SCOPE) p.set(SCOPE_PARAM, scope)
  return p
}

export const links = {
  // A hub, or a page below it ('analysis/fees' → /money/analysis/fees); the hub root opens its
  // first tab.
  hub(id: HubId, opts: { tab?: string; scope?: Scope } = {}): string {
    const base = HUB_INFO[id].path
    const path = opts.tab ? `${base === '/' ? '' : base}/${opts.tab.replace(/^\/+/, '')}` : base
    return withQuery(path, scoped(opts.scope))
  },
  // A decision of the queue («Решения»): Home shows it first, open or decided.
  decision(id: string): string {
    return `/?${DECISION_PARAM}=${encodeURIComponent(id)}`
  },
  // A record, opened on its page.
  // params: the page's own parameters beside ?open= (the payslip's ?year= on «Доходы»).
  record(
    kind: RecordKindName,
    id: string,
    opts: { scope?: Scope; params?: Record<string, string> } = {},
  ): string {
    const p = scoped(opts.scope)
    for (const [k, v] of Object.entries(opts.params ?? {})) p.set(k, v)
    const page = RECORD_PAGES[kind]
    if (page.href) return withQuery(page.href(id), p)
    p.set(OPEN_PARAM, formatOpen({ kind, id }))
    return withQuery(page.path, p)
  },
  // A document's page: ?page= and the search found in it (?q=) open it where it matters.
  document(id: string, opts: { page?: number; q?: string } = {}): string {
    const p = new URLSearchParams()
    if (opts.page && opts.page > 1) p.set('page', String(opts.page))
    if (opts.q) p.set('q', opts.q)
    return withQuery(documentHref(id), p)
  },
  // The share links made for outside parties (a subpage of «Документы»).
  shareLinks(): string {
    return '/papers/documents/links'
  },
}

// The URL a record page understands today for ?open=<kind>:<id>: that page with its own
// parameters, the other parameters (?scope=) kept; null when there is nothing to translate (no ?open=, a value that is not a
// record reference, or a page that reads ?open= itself).
export function translateOpen(search: string): string | null {
  const params = new URLSearchParams(search)
  const ref = parseOpen(params.get(OPEN_PARAM))
  if (!ref) return null
  const page = RECORD_PAGES[ref.kind]
  if (!page.legacy) return null
  params.delete(OPEN_PARAM)
  const target = page.legacy(ref.id)
  for (const [k, v] of Object.entries(target.params ?? {})) params.set(k, v)
  return withQuery(target.pathname ?? page.path, params)
}
