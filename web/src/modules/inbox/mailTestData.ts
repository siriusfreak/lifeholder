// MSW fixtures for the mail tests (imported by *.test.tsx only).
import { HttpResponse, http } from 'msw'
import type { components } from '../../api/gen/mail.ts'
import type { Receipt } from '../../test/restTypes.ts'

// The REST shapes of the MSW handlers, which answer the RPCs in tests (test/restBacked.ts).
type S = components['schemas']
type EmailDetail = S['EmailDetail']
type Extraction = S['Extraction']
type GoogleAccount = S['GoogleAccount']
type MailSummary = S['MailSummary']

// Overrides may set optional fields to undefined to leave them out.
type Overrides<T> = { [K in keyof T]?: T[K] | undefined }

function withoutUndefined<T extends object>(v: T): T {
  return Object.fromEntries(Object.entries(v).filter(([, x]) => x !== undefined)) as T
}

export function extraction(over: Overrides<Extraction> = {}): Extraction {
  return withoutUndefined({
    id: 'x1',
    kind: 'receipt',
    merchant: 'REWE',
    total: '54.12',
    currency: 'EUR',
    occurred_on: '2026-11-18',
    order_ref: '',
    items: [{ desc: 'Milch' }, { desc: 'Brot' }, { desc: 'Käse' }],
    discount_code: '',
    discount_text: '',
    visibility: 'private',
    is_mine: true,
    owner_name: 'Вера',
    source: {
      email_id: 'e1',
      subject: 'Dein eBon vom 18.11.2026',
      from: 'REWE',
      received_at: '2026-11-18T17:42:00Z',
      documents: [],
    },
    created_at: '2026-11-18T17:45:00Z',
    ...over,
  } as Extraction)
}

export function email(over: Partial<EmailDetail> = {}): EmailDetail {
  return {
    id: 'e1',
    account_email: 'owner@example.com',
    gmail_url: 'https://mail.google.com/mail/?authuser=owner%40example.com#all/18c1',
    from_name: 'REWE',
    from_addr: 'ebon@rewe.de',
    subject: 'Dein eBon vom 18.11.2026',
    snippet: 'Vielen Dank für Ihren Einkauf',
    received_at: '2026-11-18T17:42:00Z',
    kind: 'receipt',
    classified_by: 'llm',
    labels: ['INBOX'],
    in_inbox: true,
    done: false,
    extractions: [extraction()],
    body_text: 'Summe 54,12 EUR',
    to: 'owner@example.com',
    llm_model: 'claude-haiku-5-5',
    attachments: [],
    actions: [],
    ...over,
  }
}

export function googleAccount(over: Partial<GoogleAccount> = {}): GoogleAccount {
  return {
    configured: true,
    linked: true,
    email: 'owner@example.com',
    status: 'active',
    capabilities: ['gmail'],
    backfill_status: 'done',
    backfill_count: 1200,
    last_sync_at: '2026-11-20T08:00:00Z',
    ...over,
  }
}

export const summary: MailSummary = { triage: 14, receipts: 3, orders: 1, offers: 2, invoices: 1 }

// Default mail backend: a linked account with one receipt mail.
export function mailHandlers(opts: { account?: GoogleAccount } = {}) {
  return [
    http.get('*/api/mail/summary', () => HttpResponse.json(summary)),
    http.get('*/api/google/account', () => HttpResponse.json(opts.account ?? googleAccount())),
    http.get('*/api/mail/emails', () => HttpResponse.json({ items: [email()] })),
    http.get('*/api/mail/emails/months', () =>
      HttpResponse.json({ items: [{ month: '2026-11', count: 1 }] }),
    ),
    http.get('*/api/mail/extractions/months', () =>
      HttpResponse.json({ items: [{ month: '2026-11', count: 1 }] }),
    ),
    http.get('*/api/mail/emails/e1', () => HttpResponse.json(email())),
    http.get('*/api/mail/extractions', () => HttpResponse.json({ items: [extraction()] })),
    http.get('*/api/mail/extractions/x1', () => HttpResponse.json(extraction())),
    // Finance's verdicts for the receipt rows (the «в банке ✓» chip and the payment row).
    http.get('*/api/finance/receipts', ({ request }) => {
      const ids = (new URL(request.url).searchParams.get('ids') ?? '').split(',').filter(Boolean)
      return HttpResponse.json({
        items: ids.map((id) => bankReceipt(id, id === 'x1' ? 'matched' : 'unmatched')),
        counts: { matched: 1, unmatched: ids.length - 1, paid_other: 0, awaiting: 0 },
        truncated: false,
      })
    }),
    http.get('*/api/finance/receipts/:id', ({ params }) =>
      HttpResponse.json(
        bankReceipt(String(params.id), params.id === 'x1' ? 'matched' : 'unmatched'),
      ),
    ),
  ]
}

// A finance receipt verdict for an extraction id.
export function bankReceipt(id: string, status: Receipt['status']): Receipt {
  return {
    id,
    source: 'mail',
    owner_id: 'u1',
    owner_name: 'Вера',
    is_mine: true,
    visibility: 'private',
    kind: 'receipt',
    merchant: 'REWE',
    date: '2026-11-18',
    total: { amount: '54.12', currency: 'EUR' },
    order_ref: '',
    items: [],
    status,
    manual: false,
    transactions:
      status === 'matched'
        ? [
            {
              id: 'tx1',
              booking_date: '2026-03-19',
              amount: { amount: '-54.12', currency: 'EUR' },
              name: 'REWE',
              account_name: 'Giro',
              role: 'payment',
            },
          ]
        : [],
    candidates: [],
    documents: [],
  }
}
