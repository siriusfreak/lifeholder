import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import type { ServiceImpl } from '@connectrpc/connect'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { type ListScope, Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { ReceiptService } from '../../gen/lifeholder/finance/v1/receipts_pb.ts'
import {
  AccountStatus,
  BackfillStatus,
  Capability,
  EmailKind,
  ExtractionKind,
  MailService,
} from '../../gen/lifeholder/mail/v1/mail_pb.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport } from '../../test/transport.ts'
import { legacyInboxTarget, PARCELS } from './views.ts'

setupMswServer()

const at = (iso: string) => timestampFromDate(new Date(iso))

const receipt = {
  id: 'x1',
  kind: ExtractionKind.RECEIPT,
  merchant: 'REWE',
  total: { amount: '54.12', currency: 'EUR' },
  currency: 'EUR',
  occurredOn: '2026-11-18',
  items: [{ desc: 'Milch' }],
  visibility: Visibility.PRIVATE,
  isMine: true,
  ownerName: 'Anna',
  createdAt: at('2026-11-18T17:45:00Z'),
}

const emails = [
  {
    id: 'e1',
    accountEmail: 'anna@example.de',
    gmailUrl: 'https://mail.google.com/mail/#all/1',
    fromName: 'REWE',
    fromAddr: 'ebon@rewe.de',
    subject: 'Dein eBon',
    snippet: 'Danke',
    receivedAt: at('2026-11-18T17:42:00Z'),
    kind: EmailKind.RECEIPT,
    labels: [],
    inInbox: true,
    done: false,
    extractions: [receipt],
  },
  {
    id: 'e2',
    accountEmail: 'anna@example.de',
    gmailUrl: 'https://mail.google.com/mail/#all/2',
    fromName: 'Muster GmbH',
    fromAddr: 'rechnung@muster.example',
    subject: 'Rechnung RE 2026-311',
    snippet: 'anbei',
    receivedAt: at('2026-11-17T09:00:00Z'),
    kind: EmailKind.INVOICE,
    labels: ['lh/invoice'],
    inInbox: false,
    done: true,
    extractions: [],
  },
]

interface Calls {
  label: unknown[]
  extractionScopes: ListScope[]
}

function transport(calls: Calls, linked = true) {
  return createTestTransport((router) => {
    router.service(MailService, {
      getGoogleAccount: () => ({
        account: {
          configured: true,
          linked,
          ...(linked
            ? {
                email: 'anna@example.de',
                status: AccountStatus.ACTIVE,
                capabilities: [Capability.GMAIL],
                backfillStatus: BackfillStatus.DONE,
                lastSyncAt: at('2026-11-20T08:40:00Z'),
              }
            : {}),
        },
      }),
      getMailSummary: () => ({ summary: { triage: 1, receipts: 1 } }),
      listEmails: () => ({ items: emails }),
      listEmailMonths: () => ({ items: [{ month: '2026-11', count: 2 }] }),
      getEmail: (req) => {
        const e = emails.find((x) => x.id === req.id)
        return { email: { ...e, bodyText: 'Hallo', to: 'anna@example.de' } }
      },
      requestEmailAction: (req) => {
        calls.label.push({ id: req.id, kind: req.kind, add: req.add, approve: req.approve })
        return { action: { id: 'a1', kind: req.kind } }
      },
      listExtractions: (req) => {
        calls.extractionScopes.push(req.scope)
        return { items: [receipt] }
      },
      listExtractionMonths: () => ({ items: [] }),
      getExtraction: () => ({ extraction: receipt }),
    } satisfies Partial<ServiceImpl<typeof MailService>>)
    router.service(ReceiptService, {
      listReceipts: () => ({ items: [] }),
      getReceipt: () => ({}),
    })
  })
}

const params = (search: string) => new URLSearchParams(search)

describe('Входящие → Почта', () => {
  it('keeps the mail private and lets the found receipts follow the header scope', async () => {
    const calls: Calls = { label: [], extractionScopes: [] }
    const { user, router } = renderApp({ path: '/inbox', transport: transport(calls) })
    expect(await screen.findByTestId('scope-private')).toHaveTextContent('Только мои')
    expect(await screen.findByText('Rechnung RE 2026-311')).toBeInTheDocument()
    expect(screen.getByText(/почта проверена/)).toBeInTheDocument()
    await user.click(screen.getByRole('radio', { name: /^Чеки/ }))
    await waitFor(() => expect(params(router.state.location.search).get('view')).toBe('receipts'))
    expect(await screen.findByRole('radio', { name: 'Мои' })).toBeInTheDocument()
    await waitFor(() => expect(calls.extractionScopes.length).toBeGreaterThan(0))
  })

  it('walks the list with J and K and goes back to it on a phone', async () => {
    const calls: Calls = { label: [], extractionScopes: [] }
    const { user, router } = renderApp({ path: '/inbox', transport: transport(calls) })
    await screen.findByText('Dein eBon')
    await user.keyboard('j')
    await waitFor(() => expect(params(router.state.location.search).get('open')).toBe('email:e1'))
    expect(await screen.findByRole('heading', { level: 2, name: 'Dein eBon' })).toBeInTheDocument()
    await user.keyboard('j')
    await waitFor(() => expect(params(router.state.location.search).get('open')).toBe('email:e2'))
    await user.keyboard('k')
    await waitFor(() => expect(params(router.state.location.search).get('open')).toBe('email:e1'))
    // The message is the person's own: «только вам», private.
    const pane = await screen.findByRole('region', { name: 'Dein eBon' })
    expect(pane).toHaveTextContent('кому: anna@example.de · только вам')
    expect(pane).toHaveTextContent('Приватно')
    await user.click(within(pane).getByRole('button', { name: 'Метка lh/receipt' }))
    await waitFor(() =>
      expect(calls.label).toEqual([
        { id: 'e1', kind: 'gmail.label', add: ['lh/receipt'], approve: true },
      ]),
    )
    await user.click(within(pane).getByRole('button', { name: 'К списку' }))
    await waitFor(() => expect(params(router.state.location.search).has('open')).toBe(false))
  })

  it('asks to connect Gmail instead of listing mail', async () => {
    const calls: Calls = { label: [], extractionScopes: [] }
    renderApp({ path: '/inbox', transport: transport(calls, false) })
    expect(await screen.findByTestId('mail-connect')).toHaveTextContent('Подключите Gmail')
    expect(screen.queryByRole('region', { name: 'Письма' })).toBeNull()
  })

  it('shows the hub as Почта · Захват · Не распознано · Решения', async () => {
    const calls: Calls = { label: [], extractionScopes: [] }
    renderApp({ path: '/inbox', transport: transport(calls) })
    const bar = await screen.findByRole('navigation', { name: /^Разделы: / })
    const names = Array.from(bar.querySelectorAll('a[data-testid^="hub-tab-"]')).map((a) =>
      a.textContent?.replace(/\d+$/, '').trim(),
    )
    expect(names).toEqual(['Почта', 'Захват', 'Не распознано', 'Решения'])
  })
})

describe('old addresses of the inbox', () => {
  it('rewrites the lists, tabs and record parameters of the old inbox', () => {
    expect(legacyInboxTarget('/inbox', '')).toBeNull()
    expect(legacyInboxTarget('/inbox', '?view=all&open=email:e1')).toBeNull()
    expect(legacyInboxTarget('/inbox/receipts', '?extraction=x1&scope=mine')).toBe(
      '/inbox?scope=mine&view=receipts&open=mail_extraction%3Ax1',
    )
    expect(legacyInboxTarget('/inbox/all', '?email=e1')).toBe('/inbox?view=all&open=email%3Ae1')
    expect(legacyInboxTarget('/inbox/triage', '')).toBe('/inbox')
    expect(legacyInboxTarget('/inbox', '?tab=invoices&month=2026-10')).toBe(
      '/inbox?month=2026-10&view=invoices',
    )
    expect(legacyInboxTarget('/inbox', '?tab=nope')).toBe('/inbox')
    expect(legacyInboxTarget('/inbox', '?tab=shipments&shipment=s1')).toBe(`${PARCELS}&shipment=s1`)
    expect(legacyInboxTarget('/inbox/shipments', '?shipment=s1')).toBe(`${PARCELS}&shipment=s1`)
    expect(legacyInboxTarget('/inbox/capture', '')).toBeNull()
  })

  it.each([
    ['/inbox/receipts?extraction=x1', '/inbox', { view: 'receipts', open: 'mail_extraction:x1' }],
    ['/inbox/orders', '/inbox', { view: 'orders' }],
    ['/inbox/offers', '/inbox', { view: 'offers' }],
    ['/inbox/invoices', '/inbox', { view: 'invoices' }],
    ['/inbox/all?email=e1', '/inbox', { view: 'all', open: 'email:e1' }],
    ['/inbox?tab=orders', '/inbox', { view: 'orders' }],
    ['/inbox?email=e2', '/inbox', { open: 'email:e2' }],
    ['/inbox?open=email:e2', '/inbox', { open: 'email:e2' }],
    ['/inbox/shipments?shipment=p1', '/obligations/warranty', { view: 'parcels', shipment: 'p1' }],
    ['/capture', '/inbox/capture', {}],
    ['/capture?share=s1', '/inbox/capture', { share: 's1' }],
    ['/capture/share', '/inbox/capture/share', {}],
  ] as const)('%s opens %s', async (from, path, want) => {
    const calls: Calls = { label: [], extractionScopes: [] }
    const { router } = renderApp({ path: from, transport: transport(calls) })
    await waitFor(() => {
      expect(router.state.location.pathname).toBe(path)
      const got = params(router.state.location.search)
      for (const [k, v] of Object.entries(want)) expect(got.get(k), k).toBe(v)
      for (const k of ['tab', 'email', 'extraction']) expect(got.has(k), k).toBe(false)
    })
  })
})
