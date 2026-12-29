import { EmailView, ExtractionKind } from '../../gen/lifeholder/mail/v1/mail_pb.ts'

// The lists of «Входящие → Почта» (papers/inbox-mail.html): the caller's own mail (to sort, all)
// and the receipts, orders, offers and invoices found in it. They were tabs of their own
// (/inbox/receipts); now one filter of the mail tab, ?view=.
export const VIEWS = ['triage', 'all', 'receipts', 'orders', 'offers', 'invoices'] as const
export type MailView = (typeof VIEWS)[number]

export const EXTRACTION_KIND: Partial<Record<MailView, ExtractionKind>> = {
  receipts: ExtractionKind.RECEIPT,
  orders: ExtractionKind.ORDER,
  offers: ExtractionKind.OFFER,
  invoices: ExtractionKind.INVOICE,
}

export function isExtractionView(v: MailView): boolean {
  return EXTRACTION_KIND[v] !== undefined
}

export function emailView(v: MailView): EmailView {
  return v === 'all' ? EmailView.ALL : EmailView.TRIAGE
}

function isView(v: string): v is MailView {
  return (VIEWS as readonly string[]).includes(v)
}

// Where the parcels live now (PLAN §2.2: «Гарантии и возвраты»).
export const PARCELS = '/obligations/warranty?view=parcels'

const MAIL = '/inbox'

// The address of the mail tab for an old one, null when it is current. The old inbox had a path
// per list (/inbox/receipts, /inbox/all), ?tab= before that, and opened a message with ?email= and
// an entity with ?extraction=; now ?view= and ?open=email:<id> / ?open=mail_extraction:<id>. The
// rest of the query (?scope=, ?month=) is kept; ?tab=shipments and /inbox/shipments lead to the
// parcels with theirs.
export function legacyInboxTarget(pathname: string, search: string): string | null {
  const path = pathname.replace(/\/+$/, '') || '/'
  const params = new URLSearchParams(search)
  let changed = false
  let view: string | null = null
  const sub = path.startsWith(`${MAIL}/`) ? path.slice(MAIL.length + 1) : null
  if (sub !== null) {
    if (sub === 'shipments') return withQuery(PARCELS, params, true)
    if (!isView(sub)) return null
    view = sub
    changed = true
  } else if (path !== MAIL) {
    return null
  }
  const tab = params.get('tab')
  if (tab !== null) {
    params.delete('tab')
    changed = true
    if (tab === 'shipments') return withQuery(PARCELS, params, true)
    if (isView(tab)) view = tab
  }
  if (view !== null) {
    if (view === 'triage') params.delete('view')
    else params.set('view', view)
  }
  for (const [old, kind] of [
    ['email', 'email'],
    ['extraction', 'mail_extraction'],
  ] as const) {
    const id = params.get(old)
    if (id === null) continue
    params.delete(old)
    if (id) params.set('open', `${kind}:${id}`)
    changed = true
  }
  return changed ? withQuery(MAIL, params, false) : null
}

function withQuery(path: string, params: URLSearchParams, appended: boolean): string {
  const qs = params.toString()
  if (!qs) return path
  return `${path}${appended ? '&' : '?'}${qs}`
}
