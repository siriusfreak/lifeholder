import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import type { components } from '../../api/gen/inventory.ts'
import { cancelIn, confirmIn } from '../../test/confirm.ts'
import { meInEnglish } from '../../test/identity.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import inventoryModule from './index.ts'
import { claimPackUrl, warrantyEnd } from './queries.ts'

type S = components['schemas']
type Item = S['Item']
type Hausrat = S['Hausrat']
type Candidate = S['Candidate']

setupMswServer()

function item(over: Partial<Item> = {}): Item {
  return {
    id: 'i1',
    mine: true,
    visibility: 'household',
    name: 'OLED TV',
    room: 'Wohnzimmer',
    category: 'electronics',
    valuable: false,
    quantity: 1,
    merchant: 'MediaMarkt',
    brand: 'Samsung',
    model: 'S95',
    serial_no: 'SN123',
    purchased_on: '2026-03-02',
    purchase_price: '1299.00',
    value: '1299.00',
    total: '1299.00',
    warranty_until: '2099-03-02',
    warranty_source: 'order',
    warranty_active: true,
    notes: '',
    source_kind: 'tax_line',
    order_returned: false,
    attachments: [
      {
        id: 'a1',
        document_id: 'd1',
        role: 'receipt',
        title: 'Rechnung',
        mime_type: 'application/pdf',
        auto: true,
        mine: true,
      },
    ],
    created_at: '2026-03-03T10:00:00Z',
    ...over,
  }
}

function ring(): Item {
  const { warranty_until: _w, warranty_source: _s, ...base } = item()
  return {
    ...base,
    id: 'i2',
    name: 'Ring',
    room: 'Schlafzimmer',
    category: 'jewellery',
    valuable: true,
    visibility: 'private',
    purchase_price: '900.00',
    value: '900.00',
    total: '900.00',
    attachments: [],
  }
}

function hausrat(over: Partial<Hausrat> = {}): Hausrat {
  return {
    configured: true,
    insured_sum: '30000.00',
    living_area_m2: '80.0',
    per_m2: '650.00',
    verzicht: false,
    valuables_cap_pct: '20.00',
    items_count: 2,
    household_total: '40000.00',
    shared_private_total: '0.00',
    shared_private_members: 0,
    own_private_total: '900.00',
    own_private_count: 1,
    own_share_private: false,
    total: '40000.00',
    valuables_total: '0.00',
    recommended_sum: '52000.00',
    suggested_sum: '52000.00',
    ratio: '0.7500',
    findings: [
      { code: 'below_items', severity: 'critical', amount: '40000.00', limit: '30000.00' },
      { code: 'below_rule', severity: 'warning', amount: '52000.00', limit: '30000.00' },
    ],
    policies: [
      {
        id: 'c1',
        kind: 'contract',
        name: 'Hausrat Komfort',
        insurer: 'Muster',
        number_tail: '4711',
        documents: 1,
        linked: false,
      },
    ],
    suggestions: [
      { field: 'insured_sum', value: '58500.00', document_id: 'pd', source: 'Hausrat Komfort' },
    ],
    ...over,
  }
}

// withoutSum is a Hausrat answer with no Versicherungssumme entered (the field is left out).
function withoutSum(over: Partial<Hausrat>): Hausrat {
  const { insured_sum, ...rest } = hausrat(over)
  return rest
}

const candidate: Candidate = {
  key: 'tax_line:l1',
  kind: 'tax_line',
  name: 'Kaffeevollautomat',
  merchant: 'Otto',
  purchased_on: '2026-05-01',
  price: '699.00',
  quantity: 1,
  visibility: 'private',
  shared_payment: true,
  category: 'kitchen',
  documents: 1,
  mine: true,
}

type Seen = { method: string; url: string; body?: unknown }

function backend(seen: Seen[], items: Item[] = [item(), ring()]) {
  const record = async (request: Request) => {
    const body =
      request.method === 'GET' || request.method === 'DELETE' ? undefined : await request.json()
    seen.push({ method: request.method, url: request.url, body })
  }
  server.use(
    http.get('*/api/inventory/items', () =>
      HttpResponse.json({
        items,
        rooms: ['Schlafzimmer', 'Wohnzimmer'],
        count: items.length,
        total: '2199.00',
        valuables_total: '900.00',
        unvalued: 0,
      }),
    ),
    http.get('*/api/inventory/hausrat', () => HttpResponse.json(hausrat())),
    http.put('*/api/inventory/hausrat', async ({ request }) => {
      await record(request)
      return HttpResponse.json(
        hausrat({ insured_sum: '58500.00', findings: [{ code: 'ok', severity: 'ok' }] }),
      )
    }),
    http.put('*/api/inventory/private-share', async ({ request }) => {
      await record(request)
      return HttpResponse.json(hausrat({ own_share_private: true }))
    }),
    http.post('*/api/inventory/items', async ({ request }) => {
      await record(request)
      return HttpResponse.json(item({ id: 'i3', name: 'Sofa' }), { status: 201 })
    }),
    http.put('*/api/inventory/items/:id', async ({ request }) => {
      await record(request)
      return HttpResponse.json(item())
    }),
    http.get('*/api/inventory/candidates', () => HttpResponse.json({ items: [candidate] })),
    http.post('*/api/inventory/import', async ({ request }) => {
      await record(request)
      return HttpResponse.json({ created: 1, skipped: 0 })
    }),
  )
}

describe('InventoryPage', () => {
  it('shows the things by room, the Hausrat findings and builds the claim pack links', async () => {
    const seen: Seen[] = []
    backend(seen)
    const { user } = renderApp({ modules: [inventoryModule], path: '/inventory' })
    const rows = await screen.findAllByTestId('inv-row')
    expect(rows).toHaveLength(2)
    // Rooms in order: Schlafzimmer, then Wohnzimmer.
    expect(rows[0]).toHaveTextContent('Ring')
    expect(rows[0]).toHaveTextContent('личное')
    expect(rows[0]).toHaveTextContent('Wertsache')
    expect(rows[1]).toHaveTextContent('OLED TV')
    expect(rows[1]).toHaveTextContent('SN SN123')
    expect(rows[1]).toHaveTextContent('гарантия до 02.03.2099')
    expect(screen.getByTestId('inv-kpi-count')).toHaveTextContent('2')

    const actions = screen.getByTestId('inv-actions')
    expect(actions).toHaveTextContent(
      'Versicherungssumme 30 000,00 € ниже Neuwert вещей 40 000,00 €',
    )
    const card = await screen.findByTestId('inv-hausrat')
    expect(within(card).getByTestId('inv-finding-below_items')).toHaveTextContent(
      'Versicherungssumme 30 000,00 € ниже Neuwert вещей 40 000,00 €',
    )
    expect(card).toHaveTextContent('около 75 %')
    expect(card).toHaveTextContent('Рекомендуемая сумма: 52 000,00 €')
    expect(screen.getByTestId('inv-kpi-sum')).toHaveTextContent('30 000,00 €')

    // Nothing selected: the pack covers every item.
    expect(screen.getByTestId('inv-claim-count')).toHaveTextContent('все вещи (2)')
    expect(screen.getByTestId('inv-claim-zip').getAttribute('href')).toMatch(
      /\/api\/inventory\/claim-pack\.zip$/,
    )
    await user.click(within(rows[1] as HTMLElement).getByRole('checkbox'))
    expect(screen.getByTestId('inv-claim-count')).toHaveTextContent('Выбрано вещей: 1')
    expect(screen.getByTestId('inv-claim-html').getAttribute('href')).toMatch(
      /claim-pack\.html\?ids=i1$/,
    )

    await user.type(screen.getByRole('textbox', { name: 'Поиск' }), 'ring')
    expect(screen.getAllByTestId('inv-row')).toHaveLength(1)
  })

  it('saves the Hausrat data with a suggestion and opts private items in', async () => {
    const seen: Seen[] = []
    backend(seen)
    const { user } = renderApp({ modules: [inventoryModule], path: '/inventory' })
    const actions = await screen.findByTestId('inv-actions')
    expect(actions).toHaveTextContent('Из «Hausrat Komfort»: 58 500,00 €')
    await user.click(within(actions).getByRole('button', { name: 'Подставить' }))
    const form = await screen.findByTestId('inv-hausrat-form')
    expect(within(form).getByLabelText(/^Versicherungssumme/)).toHaveValue('58500,00')
    // Decimals are shown the way the locale types them.
    expect(within(form).getByLabelText(/^Лимит Wertsachen/)).toHaveValue('20,00')
    await user.click(within(form).getByRole('button', { name: /Полис/ }))
    await user.click(
      await screen.findByRole('option', { name: 'Hausrat Komfort · Muster · …4711' }),
    )
    await user.click(within(form).getByRole('checkbox', { name: /Unterversicherungsverzicht/ }))
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(seen.find((s) => s.url.endsWith('/inventory/hausrat'))).toBeTruthy())
    expect(seen.find((s) => s.url.endsWith('/inventory/hausrat'))?.body).toEqual({
      insured_sum: '58500.00',
      sum_document_id: 'pd',
      living_area_m2: '80.0',
      per_m2: '650.00',
      valuables_cap_pct: '20.00',
      verzicht: true,
      contract_id: 'c1',
    })

    await user.click(screen.getByRole('switch', { name: /Учитывать мои личные вещи/ }))
    await waitFor(() =>
      expect(seen.find((s) => s.url.endsWith('/private-share'))?.body).toEqual({ share: true }),
    )
  })

  it('deletes an item from its drawer only after the dialog', async () => {
    const seen: Seen[] = []
    backend(seen, [item()])
    server.use(
      http.delete('*/api/inventory/items/:id', ({ request }) => {
        seen.push({ method: 'DELETE', url: request.url, body: undefined })
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderApp({ modules: [inventoryModule], path: '/inventory' })
    const row = await screen.findByTestId('inv-row')
    await user.click(within(row).getByRole('button', { name: /OLED TV/ }))
    const drawer = await screen.findByTestId('inv-drawer')
    expect(drawer).toHaveTextContent('MediaMarkt')
    await user.click(within(drawer).getByRole('tab', { name: /Фото и чеки/ }))
    expect(within(drawer).getByTestId('inv-file')).toHaveTextContent('Rechnung')
    const del = within(drawer).getByRole('button', { name: 'Удалить' })
    await user.click(del)
    await cancelIn(user, 'Удалить вещь?')
    expect(seen.filter((s) => s.method === 'DELETE')).toEqual([])
    await user.click(del)
    await confirmIn(user, 'Удалить вещь?', 'Удалить', 'Документы останутся в «Документах».')
    await waitFor(() =>
      expect(seen).toContainEqual(
        expect.objectContaining({ method: 'DELETE', url: expect.stringContaining('/items/i1') }),
      ),
    )
  })

  it('adds an item by hand and imports a purchase as shared', async () => {
    const seen: Seen[] = []
    backend(seen, [])
    const { user, router } = renderApp({ modules: [inventoryModule], path: '/inventory' })
    expect(await screen.findByTestId('inv-empty')).toBeInTheDocument()

    await user.click(screen.getByTestId('inv-add'))
    const form = await screen.findByTestId('inv-form')
    await user.type(within(form).getByLabelText(/^Название/), 'Sofa')
    await user.type(within(form).getByLabelText(/^Комната/), 'Wohnzimmer')
    await user.click(within(form).getByRole('button', { name: /Категория/ }))
    await user.click(await screen.findByRole('option', { name: 'Украшения' }))
    expect(within(form).getByRole('checkbox', { name: /^Wertsache/ })).toBeChecked()
    await user.click(within(form).getByRole('button', { name: /Категория/ }))
    await user.click(await screen.findByRole('option', { name: 'Мебель' }))
    expect(within(form).getByRole('checkbox', { name: /^Wertsache/ })).not.toBeChecked()
    await user.type(within(form).getByLabelText(/^Цена покупки/), '1200,50')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() =>
      expect(seen.some((s) => s.method === 'POST' && s.url.endsWith('/inventory/items'))).toBe(
        true,
      ),
    )
    expect(seen.find((s) => s.url.endsWith('/inventory/items'))?.body).toEqual({
      name: 'Sofa',
      room: 'Wohnzimmer',
      category: 'furniture',
      valuable: false,
      quantity: 1,
      brand: '',
      model: '',
      serial_no: '',
      merchant: '',
      purchase_price: '1200.50',
      notes: '',
      visibility: 'household',
    })
    // The new thing opens in its drawer.
    await waitFor(() => expect(router.state.location.search).toBe('?item=i3'))

    await user.click(screen.getByTestId('inv-import-open'))
    const cand = await screen.findByTestId('inv-candidate')
    expect(cand).toHaveTextContent('Kaffeevollautomat')
    expect(cand).toHaveTextContent('с общего счёта')
    await user.click(within(cand).getByRole('checkbox', { name: 'Kaffeevollautomat' }))
    const dialog = screen.getByTestId('inv-import')
    await user.click(within(dialog).getByRole('button', { name: 'Добавить выбранные (1)' }))
    expect(await screen.findByTestId('inv-import-done')).toHaveTextContent('Добавлено: 1')
    expect(seen.find((s) => s.url.endsWith('/inventory/import'))?.body).toEqual({
      items: [{ key: 'tax_line:l1', visibility: 'household' }],
    })
  })

  // Review #4: unchecking «shared» on one's own already shared purchase imports it as private.
  it('imports an own shared purchase as private when unchecked', async () => {
    const seen: Seen[] = []
    backend(seen, [])
    server.use(
      http.get('*/api/inventory/candidates', () =>
        HttpResponse.json({ items: [{ ...candidate, visibility: 'household' }] }),
      ),
    )
    const { user } = renderApp({ modules: [inventoryModule], path: '/inventory' })
    await screen.findByTestId('inv-empty')
    await user.click(screen.getByTestId('inv-import-open'))
    const cand = await screen.findByTestId('inv-candidate')
    await user.click(within(cand).getByRole('checkbox', { name: 'Kaffeevollautomat' }))
    const shared = within(cand).getByRole('checkbox', { name: /общая/ })
    expect(shared).toBeChecked()
    await user.click(shared)
    const dialog = screen.getByTestId('inv-import')
    await user.click(within(dialog).getByRole('button', { name: 'Добавить выбранные (1)' }))
    await screen.findByTestId('inv-import-done')
    expect(seen.find((s) => s.url.endsWith('/inventory/import'))?.body).toEqual({
      items: [{ key: 'tax_line:l1', visibility: 'private' }],
    })
  })

  // Review #2/#3: a valid waiver is no §75 cut; a returned order is flagged on its item.
  it('shows a waived underinsurance and a returned order', async () => {
    backend([], [item({ order_returned: true })])
    server.use(
      http.get('*/api/inventory/hausrat', () => {
        const { ratio: _r, ...base } = hausrat()
        return HttpResponse.json({
          ...base,
          verzicht: true,
          insured_sum: '60000.00',
          findings: [
            {
              code: 'below_items_waived',
              severity: 'warning',
              amount: '70000.00',
              limit: '60000.00',
            },
          ],
        })
      }),
    )
    renderApp({ modules: [inventoryModule], path: '/inventory' })
    await screen.findByTestId('inv-row')
    expect(screen.getByTestId('inv-actions')).toHaveTextContent('заказ возвращён')
    const card = await screen.findByTestId('inv-hausrat')
    expect(within(card).getByTestId('inv-finding-below_items_waived')).toHaveTextContent(
      'при полной потере выплата не больше 60 000,00 €',
    )
    expect(card).not.toHaveTextContent('около')
  })

  it('renders in English', async () => {
    backend([])
    meInEnglish()
    renderApp({ modules: [inventoryModule], path: '/inventory', locale: 'en' })
    const card = await screen.findByTestId('inv-hausrat')
    expect(card).toHaveTextContent('Hausrat check')
    expect(screen.getByTestId('inv-claim-zip')).toHaveTextContent('Download ZIP with receipts')
  })
})

describe('inventory helpers', () => {
  it('offers no claim pack without items and names a policy once', async () => {
    backend([])
    server.use(
      http.get('*/api/inventory/items', () =>
        HttpResponse.json({
          items: [],
          rooms: [],
          count: 0,
          total: '0.00',
          valuables_total: '0.00',
          unvalued: 0,
        }),
      ),
      http.get('*/api/inventory/hausrat', () =>
        HttpResponse.json(
          withoutSum({
            policies: [
              {
                id: 'c2',
                kind: 'insurance',
                name: 'Muster',
                insurer: 'Muster',
                number_tail: '',
                documents: 0,
                linked: false,
              },
            ],
          }),
        ),
      ),
    )
    const { user } = renderApp({ modules: [inventoryModule], path: '/inventory' })
    const claim = await screen.findByTestId('inv-claim')
    expect(within(claim).getByTestId('inv-claim-empty')).toBeInTheDocument()
    expect(within(claim).queryByTestId('inv-claim-zip')).toBeNull()
    expect(within(claim).queryByTestId('inv-claim-html')).toBeNull()
    expect(screen.getByTestId('inv-kpi-sum')).toHaveTextContent('не указана')
    await user.click(screen.getByTestId('inv-hausrat-setup'))
    const form = await screen.findByTestId('inv-hausrat-form')
    await user.click(within(form).getByRole('button', { name: /Полис/ }))
    expect(await screen.findByRole('option', { name: 'Muster' })).toBeInTheDocument()
  })

  it('builds claim pack URLs and the warranty end', () => {
    expect(claimPackUrl('zip', ['a', 'b'], '', 'https://x/api')).toBe(
      'https://x/api/inventory/claim-pack.zip?ids=a%2Cb',
    )
    expect(claimPackUrl('html', [], 'Küche', 'https://x/api')).toBe(
      'https://x/api/inventory/claim-pack.html?room=K%C3%BCche',
    )
    expect(warrantyEnd({ warrantyUntil: '2027-01-01', garantieUntil: '2029-01-01' })).toBe(
      '2029-01-01',
    )
    expect(warrantyEnd({})).toBeNull()
  })
})
