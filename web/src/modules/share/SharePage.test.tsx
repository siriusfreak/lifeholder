import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it, vi } from 'vitest'
import type { components } from '../../api/gen/share.ts'
import { cancelIn, confirmIn } from '../../test/confirm.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createFakePdfJs } from '../../ui/viewer/fakePdfJs.ts'
import { messages } from './i18n.ts'

vi.mock('../../ui/viewer/pdfjs.ts', () => ({
  loadPdfJs: async () => createFakePdfJs({ pages: [['Rechnung']] }).module,
  openPdf: (m: { getDocument: (p: { url: string }) => unknown }, url: string) =>
    m.getDocument({ url }),
}))

setupMswServer()

// The REST shapes the RPCs are answered with in tests (restBacked).
type S = components['schemas']
type Candidate = S['Candidate']
type Bundle = S['Bundle']
type BundleDetail = S['BundleDetail']

const D1 = '00000000-0000-4000-8000-0000000000d1'
const D2 = '00000000-0000-4000-8000-0000000000d2'
const D3 = '00000000-0000-4000-8000-0000000000d3'
const B1 = '00000000-0000-4000-8000-0000000000b1'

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
const foreign: Candidate = {
  ...payslip,
  id: D3,
  title: 'Rechnung des Partners',
  mine: false,
  shared: true,
  from_mail: true,
  allowed: false,
}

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

function backend(opts: { bundles?: Bundle[]; summaries?: S['SummaryOption'][] } = {}) {
  const posted: Record<string, unknown>[] = []
  server.use(
    http.get('*/api/share/candidates', () =>
      HttpResponse.json({ items: [payslip, schufa, foreign] }),
    ),
    http.get('*/api/share/summaries', () =>
      HttpResponse.json({
        items: opts.summaries ?? [
          { kind: 'tax_sheet', key: '2025', label: 'Налоги 2025: лист заполнения' },
        ],
      }),
    ),
    http.get('*/api/share/bundles', () => HttpResponse.json({ items: opts.bundles ?? [] })),
    http.post('*/api/share/bundles', async ({ request }) => {
      posted.push((await request.json()) as Record<string, unknown>)
      return HttpResponse.json(
        { bundle: detail, url: 'https://lifeholder.example/share/tok' },
        { status: 201 },
      )
    }),
  )
  return posted
}

describe('«Поделиться…»: a new link', () => {
  it('keeps the spouse’s mail out, asks for the own mail’s consent and shows the link once', async () => {
    const posted = backend()
    const { user } = renderApp({ path: '/papers/documents/links' })
    expect(await screen.findByText('Ссылок пока нет.')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Новая ссылка' }))
    const form = await screen.findByRole('dialog', { name: 'Поделиться…' })
    // The spouse's mail document cannot be picked.
    expect(
      await within(form).findByRole('checkbox', { name: /Rechnung des Partners/ }),
    ).toBeDisabled()
    expect(within(form).getByText(/из чужой почты/)).toBeInTheDocument()
    // Dates and types in the app's words.
    expect(within(form).getByRole('checkbox', { name: /Gehaltsabrechnung/ })).toHaveAccessibleName(
      /Пейслип · 31\.10\.2026/,
    )

    // Without a recipient and an item nothing is sent.
    await user.click(within(form).getByRole('button', { name: /^Создать ссылку/ }))
    expect(await within(form).findByText('Заполните поле')).toBeInTheDocument()
    expect(posted).toHaveLength(0)

    await user.type(within(form).getByRole('textbox', { name: /Кому/ }), 'Hausverwaltung Muster')
    await user.click(within(form).getByRole('checkbox', { name: /Gehaltsabrechnung/ }))
    await user.click(within(form).getByRole('checkbox', { name: /Schufa-Auskunft/ }))
    await user.click(within(form).getByRole('checkbox', { name: /Налоги 2025/ }))
    expect(within(form).getByTestId('share-selected')).toHaveTextContent('Выбрано: 3')
    await user.click(within(form).getByRole('button', { name: /^Создать ссылку/ }))

    // Nothing is sent before the mail document is confirmed.
    const consent = await within(form).findByRole('alertdialog', { name: 'Документы из почты' })
    expect(within(consent).getByText('Schufa-Auskunft')).toBeInTheDocument()
    expect(posted).toHaveLength(0)
    await user.click(within(consent).getByRole('button', { name: 'Да, передать эти документы' }))
    await waitFor(() => expect(posted).toHaveLength(1))
    expect(posted[0]).toMatchObject({
      recipient: 'Hausverwaltung Muster',
      purpose: 'flat_application',
      lang: 'de',
      days: 14,
      watermark: true,
      documents: [D1, D2],
      confirm_mail: [D2],
      summaries: [{ kind: 'tax_sheet', key: '2025' }],
    })
    expect(await screen.findByDisplayValue('https://lifeholder.example/share/tok')).toBeVisible()
    await user.click(screen.getByRole('button', { name: /^Готово/ }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('starts from a document with that document picked', async () => {
    const posted = backend()
    server.use(
      http.get('*/api/documents/:id/related', () => HttpResponse.json({ items: [] })),
      http.get('*/api/documents/:id/versions', () =>
        HttpResponse.json({ chain: [], candidates: [] }),
      ),
      http.get('*/api/documents/:id', () =>
        HttpResponse.json({
          id: D2,
          owner_id: 'u1',
          is_mine: true,
          visibility: 'private',
          title: 'Schufa-Auskunft',
          label: 'Schufa-Auskunft',
          filename: 'schufa.pdf',
          mime_type: 'application/pdf',
          size_bytes: 1000,
          sha256: 'ab',
          source: 'gmail',
          status: 'extracted',
          effective_date: '2026-11-02',
          date_source: 'imported',
          copies: 1,
          created_at: '2026-11-02T09:30:00Z',
          updated_at: '2026-11-02T09:30:00Z',
        }),
      ),
    )
    const { user } = renderApp({ path: `/papers/documents/${D2}` })
    await user.click(await screen.findByRole('button', { name: 'Поделиться…' }))
    const form = await screen.findByRole('dialog', { name: 'Поделиться…' })
    expect(within(form).getByTestId('share-picked')).toHaveTextContent('Schufa-Auskunft')
    await user.type(within(form).getByRole('textbox', { name: /Кому/ }), 'Vermieter Muster')
    await user.click(within(form).getByRole('button', { name: /^Создать ссылку/ }))
    await user.click(
      await within(form).findByRole('button', { name: 'Да, передать эти документы' }),
    )
    await waitFor(() => expect(posted[0]).toMatchObject({ documents: [D2], confirm_mail: [D2] }))
  })

  it('shares the documents’ selection, never the spouse’s mail', async () => {
    const posted = backend()
    const doc = (id: string, label: string, over: object) => ({
      id,
      owner_id: 'u1',
      is_mine: true,
      visibility: 'household',
      title: label,
      label,
      filename: `${label}.pdf`,
      mime_type: 'application/pdf',
      size_bytes: 1000,
      sha256: 'ab',
      source: 'upload',
      status: 'extracted',
      effective_date: '2026-11-02',
      date_source: 'imported',
      copies: 1,
      created_at: '2026-11-02T09:30:00Z',
      updated_at: '2026-11-02T09:30:00Z',
      ...over,
    })
    server.use(
      http.get('*/api/documents', () =>
        HttpResponse.json({
          items: [
            doc(D1, 'Mietvertrag', {}),
            doc(D3, 'Rechnung des Partners', { is_mine: false, owner_id: 'u2', source: 'gmail' }),
          ],
          total: 2,
        }),
      ),
    )
    const { user } = renderApp({ path: '/papers/documents' })
    const list = await screen.findByTestId('documents-list')
    await within(list).findAllByTestId('document-row')
    await user.click(within(list).getByRole('checkbox', { name: 'Выбрать все' }))
    await user.click(screen.getByRole('button', { name: 'Поделиться…' }))
    const form = await screen.findByRole('dialog', { name: 'Поделиться…' })
    expect(within(form).getByTestId('share-picked')).toHaveTextContent('Mietvertrag')
    expect(within(form).getByTestId('share-picked')).not.toHaveTextContent('Rechnung des Partners')
    expect(within(form).getByTestId('share-foreign')).toHaveTextContent('из почты супруга(и)')
    await user.type(within(form).getByRole('textbox', { name: /Кому/ }), 'Steuerberater Muster')
    await user.click(within(form).getByRole('button', { name: /^Создать ссылку/ }))
    await waitFor(() => expect(posted[0]).toMatchObject({ documents: [D1] }))
  })

  it('starts from the Notfallordner with its binder picked', async () => {
    const posted = backend({
      summaries: [
        { kind: 'emergency_binder', key: 'de', label: 'Notfallordner (Deutsch)' },
        { kind: 'tax_sheet', key: '2025', label: 'Налоги 2025: лист заполнения' },
      ],
    })
    const { user } = renderApp({ path: '/papers/emergency' })
    await user.click(await screen.findByTestId('emergency-share'))
    const form = await screen.findByRole('dialog', { name: 'Поделиться…' })
    await waitFor(() =>
      expect(within(form).getByRole('checkbox', { name: 'Notfallordner (Deutsch)' })).toBeChecked(),
    )
    await user.type(within(form).getByRole('textbox', { name: /Кому/ }), 'Boris Muster')
    await user.click(within(form).getByRole('button', { name: /^Создать ссылку/ }))
    await waitFor(() =>
      expect(posted[0]).toMatchObject({ summaries: [{ kind: 'emergency_binder', key: 'de' }] }),
    )
  })
})

describe('«Документы → Ссылки»', () => {
  it('lists the links with their state and opens one with its log; revokes after the dialog', async () => {
    let revoked = false
    backend({ bundles: [bundle] })
    server.use(
      http.get(`*/api/share/bundles/${B1}`, () =>
        HttpResponse.json(revoked ? { ...detail, status: 'revoked' } : detail),
      ),
      http.post(`*/api/share/bundles/${B1}/revoke`, () => {
        revoked = true
        return HttpResponse.json({ ...detail, status: 'revoked' })
      }),
    )
    const { user } = renderApp({ path: '/share' })
    const row = await screen.findByTestId('share-bundle')
    expect(within(row).getByTestId('share-status')).toHaveTextContent('действует')
    expect(row).toHaveTextContent(/открыта 2 раз · скачиваний 3/)
    expect(row).toHaveTextContent('…Ab9z')
    // A subpage of «Документы», with the way back.
    expect(
      within(screen.getByTestId('share-page')).getByRole('link', { name: 'Документы' }),
    ).toHaveAttribute('href', '/papers/documents')
    await user.click(within(row).getByText('Hausverwaltung Muster'))
    const drawer = await screen.findByTestId('share-detail')
    expect(await within(drawer).findByTestId('share-log')).toHaveTextContent('203.0.113.0/24')
    const revoke = within(drawer).getByRole('button', { name: 'Отозвать сейчас' })
    await user.click(revoke)
    await cancelIn(user, 'Отозвать ссылку сейчас?')
    expect(revoked).toBe(false)
    await user.click(revoke)
    await confirmIn(
      user,
      'Отозвать ссылку сейчас?',
      'Отозвать сейчас',
      'Получатель больше не откроет эти документы; сами документы останутся.',
    )
    await waitFor(() => expect(revoked).toBe(true))
  })

  it('deletes an ended link with its log only after the dialog', async () => {
    let removed = false
    const ended: Bundle = { ...bundle, status: 'revoked', revoked_at: '2026-11-22T10:00:00Z' }
    backend({ bundles: [ended] })
    server.use(
      http.get(`*/api/share/bundles/${B1}`, () => HttpResponse.json({ ...detail, ...ended })),
      http.delete(`*/api/share/bundles/${B1}`, () => {
        removed = true
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderApp({ path: '/papers/documents/links' })
    await user.click(await screen.findByText('Hausverwaltung Muster'))
    const drawer = await screen.findByTestId('share-detail')
    await user.click(await within(drawer).findByRole('button', { name: 'Удалить с журналом' }))
    await confirmIn(
      user,
      'Удалить ссылку вместе с журналом доступа?',
      'Удалить с журналом',
      'Записи о том, кто и когда открывал документы, пропадут.',
    )
    await waitFor(() => expect(removed).toBe(true))
  })
})

describe('share messages', () => {
  it('has the same keys in both languages', () => {
    expect(Object.keys(messages.en).sort()).toEqual(Object.keys(messages.ru).sort())
  })
})
