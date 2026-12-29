import { screen, waitFor, within } from '@testing-library/react'
import type { UserEvent } from '@testing-library/user-event'
import { HttpResponse, http } from 'msw'
import { beforeEach, describe, expect, it } from 'vitest'
import type { components } from '../../api/gen/share.ts'
import { confirmIn } from '../../test/confirm.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'

// The main scenario of the share links («Поделиться», §9.45), written before they become an
// action «Поделиться…» with a links subpage of «Документы» (stage 6, PLAN §2.2): a link made for a
// recipient with a document from the caller's mail, which needs its own consent, the link shown
// once; an existing link extended and revoked. The backend is the REST API's MSW handlers and every
// step reads the screen as a person does, so it holds for the old page and the rewritten one.

setupMswServer()

type Bundle = components['schemas']['Bundle']
type BundleDetail = components['schemas']['BundleDetail']
type Candidate = components['schemas']['Candidate']

const B1 = '00000000-0000-4000-8000-0000000000b1'
const D1 = '00000000-0000-4000-8000-0000000000d1'
const D2 = '00000000-0000-4000-8000-0000000000d2'

const payslip: Candidate = {
  id: D1,
  title: 'Gehaltsabrechnung Oktober',
  mime: 'application/pdf',
  size: 1000,
  doc_type: 'payslip',
  date: '2026-10-31',
  mine: true,
  shared: false,
  from_mail: false,
  allowed: true,
}
const schufa: Candidate = { ...payslip, id: D2, title: 'Schufa-Auskunft', from_mail: true }

const bundle: Bundle = {
  id: B1,
  title: 'Unterlagen für die Wohnungsbewerbung',
  recipient: 'Hausverwaltung Muster',
  purpose: 'flat_application',
  note: '',
  lang: 'de',
  status: 'active',
  expires_at: '2026-12-05T10:00:00Z',
  has_pin: false,
  watermark: true,
  token_hint: 'Ab9z',
  views: 2,
  downloads: 3,
  items: 1,
  created_at: '2026-11-21T10:00:00Z',
}
const detail: BundleDetail = {
  ...bundle,
  entries: [
    {
      id: 'i1',
      kind: 'document',
      title: 'Gehaltsabrechnung Oktober',
      filename: 'Gehaltsabrechnung Oktober.pdf',
      mime: 'application/pdf',
      size: 1000,
      from_mail: false,
      available: true,
      downloads: 2,
    },
  ],
  log: [
    {
      at: '2026-11-21T11:00:00Z',
      action: 'download',
      item_title: 'Gehaltsabrechnung Oktober',
      ip_prefix: '203.0.113.0/24',
      watermarked: true,
    },
  ],
}

interface Sent {
  path: string
  body?: unknown
}

function backend(sent: Sent[]) {
  let state = detail
  server.use(
    http.get('*/api/share/candidates', () => HttpResponse.json({ items: [payslip, schufa] })),
    http.get('*/api/share/summaries', () => HttpResponse.json({ items: [] })),
    // The list carries the links without their items and log, as REST sends them.
    http.get('*/api/share/bundles', () => {
      const { entries: _e, log: _l, ...b } = state
      return HttpResponse.json({ items: [b] })
    }),
    http.get(`*/api/share/bundles/${B1}`, () => HttpResponse.json(state)),
    http.patch(`*/api/share/bundles/${B1}`, async ({ request }) => {
      const body = await request.json()
      sent.push({ path: 'extend', body })
      state = { ...state, expires_at: '2026-12-21T10:00:00Z' }
      return HttpResponse.json(state)
    }),
    http.post(`*/api/share/bundles/${B1}/revoke`, () => {
      sent.push({ path: 'revoke' })
      state = { ...state, status: 'revoked', revoked_at: '2026-11-22T10:00:00Z' }
      return HttpResponse.json(state)
    }),
    http.post('*/api/share/bundles', async ({ request }) => {
      sent.push({ path: 'create', body: await request.json() })
      return HttpResponse.json(
        { bundle: detail, url: 'https://lifeholder.example/share/tok' },
        { status: 201 },
      )
    }),
  )
}

// Opens the existing link's details: a toggle on the old page, the row on the rewritten one.
async function openBundle(user: UserEvent) {
  const toggle = screen.queryByRole('button', { name: /Подробнее/ })
  await user.click(toggle ?? (await screen.findByText('Hausverwaltung Muster')))
}

describe('Поделиться: main scenario', () => {
  let sent: Sent[]
  beforeEach(() => {
    sent = []
    backend(sent)
  })

  it('makes a link with a mail document only after its consent and shows the link once', async () => {
    const { user } = renderApp({ path: '/share' })
    const newLink = await screen.findByRole('button', { name: /Новая ссылка|Создать ссылку/ })
    if (newLink.textContent?.includes('Новая')) await user.click(newLink)
    await user.type(await screen.findByLabelText(/Кому/), 'Hausverwaltung Muster')
    await user.click(await screen.findByRole('checkbox', { name: /Gehaltsabrechnung Oktober/ }))
    await user.click(screen.getByRole('checkbox', { name: /Schufa-Auskunft/ }))
    await user.click(screen.getByRole('button', { name: 'Создать ссылку' }))
    // A document from the caller's mail goes out only with its own consent.
    expect(sent.some((s) => s.path === 'create')).toBe(false)
    await user.click(await screen.findByRole('button', { name: 'Да, передать эти документы' }))
    await waitFor(() =>
      expect(sent).toContainEqual({
        path: 'create',
        body: expect.objectContaining({
          recipient: 'Hausverwaltung Muster',
          documents: [D1, D2],
          confirm_mail: [D2],
        }),
      }),
    )
    expect(await screen.findByDisplayValue('https://lifeholder.example/share/tok')).toBeVisible()
  })

  it('extends a link and revokes it', async () => {
    const { user } = renderApp({ path: '/share' })
    await screen.findByText('Hausverwaltung Muster')
    await openBundle(user)
    const log = await screen.findByText(/203\.0\.113\.0\/24/)
    expect(log).toBeVisible()
    await user.click(screen.getByRole('button', { name: /^Продлить$/ }))
    await waitFor(() => expect(sent).toContainEqual({ path: 'extend', body: { days: 14 } }))
    await user.click(screen.getByRole('button', { name: 'Отозвать сейчас' }))
    await confirmIn(user, /Отозвать ссылку/, 'Отозвать сейчас')
    await waitFor(() => expect(sent).toContainEqual({ path: 'revoke' }))
    const list = screen.getAllByText(/отозвана/)
    expect(within(list[0] as HTMLElement).getByText(/отозвана/)).toBeVisible()
  })
})
