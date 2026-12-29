import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { components } from '../../api/gen/dunning.ts'
import { cancelIn, confirmIn } from '../../test/confirm.ts'
import { meInEnglish } from '../../test/identity.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import dunningModule from './index.ts'

setupMswServer()

type Letter = components['schemas']['Letter']
type LetterList = components['schemas']['LetterList']

// letter builds a row; drop leaves optional fields out (exactOptionalPropertyTypes).
function letter(over: Partial<Letter>, drop: (keyof Letter)[] = []): Letter {
  const out: Letter = {
    id: 'l1',
    source: 'document',
    stage: 'inkasso',
    level: 0,
    title: 'Zahlungsaufforderung',
    creditor: 'Fernsprech Nordwest GmbH',
    collector: 'Musterinkasso GmbH',
    reference: 'IK-2026-778812',
    invoice_refs: ['4711-2023-99'],
    customer_refs: [],
    iban: '',
    letter_date: '2026-11-03',
    claim_date: '2023-03-15',
    principal: '89.90',
    collection_fees: '91.26',
    dunning_fees: '5.00',
    total: '198.50',
    currency: 'EUR',
    flat_fee_40: false,
    public_law: false,
    facts_manual: false,
    status: 'open',
    status_auto: false,
    note: '',
    case_id: over.id ?? 'l1',
    case_size: 1,
    latest: true,
    deadline: '2026-11-17',
    deadline_kind: 'pay_by',
    limitation_end: '2026-12-31',
    findings: [
      {
        code: 'paid_before',
        severity: 'critical',
        params: { date: '2023-03-28', amount: '89.90', name: 'FERNSPRECH NORDWEST', account: '' },
        sources: [{ label: '§ 362 BGB', url: 'https://www.gesetze-im-internet.de/bgb/__362.html' }],
      },
      {
        code: 'collection_high',
        severity: 'warn',
        params: {
          charged: '91.26',
          usual: '66.19',
          max: '95.60',
          simple: '36.77',
          value: '89.90',
          table: 'RVG 2025',
        },
        sources: [{ label: '§ 13e RDG', url: 'https://www.gesetze-im-internet.de/rdg/__13e.html' }],
      },
    ],
    replies: ['paid', 'fees', 'disputed', 'time_barred'],
    payment: {
      transaction_id: 'tx1',
      date: '2023-03-28',
      amount: '89.90',
      name: 'FERNSPRECH NORDWEST',
      account_name: 'Girokonto',
      manual: false,
      before_letter: true,
    },
    invoice: {
      kind: 'document',
      id: 'd1',
      title: 'Rechnung März',
      date: '2023-03-15',
      total: '89.90',
    },
    ...over,
  }
  for (const k of drop) delete out[k]
  return out
}

function list(items: Letter[]): LetterList {
  return {
    items,
    summary: {
      open: items.filter((l) => l.status === 'open').length,
      court: items.filter((l) => l.stage === 'court_order').length,
      paid_before: 1,
      time_barred: 0,
      stale: 0,
      open_total: '198.50',
      next_deadline: '2026-11-17',
    },
  }
}

describe('DunningPage', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-11-21T09:00:00'))
  })
  afterEach(() => vi.useRealTimers())

  it('shows the checks, the payment and builds a reply without sending anything', async () => {
    const statuses: unknown[] = []
    const replies: unknown[] = []
    let asked = ''
    server.use(
      http.get('*/api/dunning', ({ request }) => {
        asked = new URL(request.url).search
        return HttpResponse.json(
          list([
            letter({}),
            letter(
              {
                id: 'mb',
                stage: 'court_order',
                collector: 'Amtsgericht Coburg',
                deadline: '2026-12-04',
                deadline_kind: 'widerspruch',
                findings: [
                  {
                    code: 'court_deadline',
                    severity: 'critical',
                    params: { deadline: '2026-12-04', kind: 'widerspruch' },
                    sources: [
                      {
                        label: '§ 692 ZPO',
                        url: 'https://www.gesetze-im-internet.de/zpo/__692.html',
                      },
                    ],
                  },
                ],
                source: 'manual',
              },
              ['payment', 'invoice'],
            ),
          ]),
        )
      }),
      http.post('*/api/dunning/:id/status', async ({ request, params }) => {
        statuses.push({ id: params.id, ...((await request.json()) as object) })
        return HttpResponse.json(letter({ status: 'disputed' }))
      }),
      http.post('*/api/dunning/:id/reply', async ({ request, params }) => {
        replies.push({ id: params.id, ...((await request.json()) as object) })
        return HttpResponse.json({
          kind: 'paid',
          sender: 'Max',
          recipient: 'Musterinkasso GmbH',
          place_date: 'Berlin, 21.11.2026',
          subject: 'Ihr Schreiben vom 03.11.2026',
          body: 'Sehr geehrte Damen und Herren, … bereits am 28.03.2023 beglichen …',
          law: ['§ 362 Abs. 1 BGB'],
          sources: [],
        })
      }),
    )
    const { user } = renderApp({ modules: [dunningModule], path: '/dunning' })
    const kpis = await screen.findByTestId('dun-kpis')
    expect(asked).toContain('status=active')
    expect(within(kpis).getByTestId('dun-open')).toHaveTextContent('2')
    expect(within(kpis).getByTestId('dun-court')).toHaveTextContent('1')
    expect(kpis).toHaveTextContent('17.11.2026')
    // The court letter's two weeks are the first thing to act on.
    const actions = screen.getByTestId('dun-actions')
    expect(within(actions).getAllByTestId('action-item')[0]).toHaveAttribute('data-urgent')
    expect(actions).toHaveTextContent('Widerspruch до 04.12.2026')

    const rows = screen.getAllByTestId('dun-row')
    const ink = rows.find((r) => r.dataset.id === 'l1') as HTMLElement
    expect(ink).toHaveTextContent('Musterinkasso GmbH')
    expect(ink).toHaveTextContent('Кредитор: Fernsprech Nordwest GmbH')
    expect(ink).toHaveTextContent('198,50')

    // The court letter, entered by hand: delete instead of «не Mahnung».
    const mb = rows.find((r) => r.dataset.id === 'mb') as HTMLElement
    await user.click(within(mb).getByRole('button', { name: /Amtsgericht Coburg/ }))
    let drawer = await screen.findByTestId('dun-drawer')
    expect(within(drawer).getByTestId('dun-deadline')).toHaveTextContent(
      'Widerspruch до 04.12.2026',
    )
    expect(within(drawer).getByTestId('dun-f-court_deadline')).toHaveTextContent('двух недель')
    expect(within(drawer).queryByTestId('dun-dismiss')).toBeNull()
    expect(within(drawer).getByTestId('dun-delete')).toBeInTheDocument()

    await user.click(within(ink).getByRole('button', { name: /Musterinkasso GmbH/ }))
    drawer = await screen.findByTestId('dun-drawer')
    await waitFor(() => expect(drawer).toHaveTextContent('Musterinkasso GmbH'))
    expect(within(drawer).getByTestId('dun-invoice')).toHaveTextContent('Rechnung März')
    expect(within(drawer).getByTestId('dun-f-paid_before')).toHaveTextContent(
      'Уже оплачено: 28.03.2023',
    )
    expect(within(drawer).getByTestId('dun-f-collection_high')).toHaveTextContent('91,26')
    expect(within(drawer).getByTestId('dun-f-collection_high')).toHaveTextContent('§ 13e RDG')
    expect(drawer).toHaveTextContent('31.12.2026')

    await user.click(within(drawer).getByTestId('dun-dispute'))
    await waitFor(() => expect(statuses).toContainEqual({ id: 'l1', action: 'dispute' }))

    await user.click(within(drawer).getByRole('tab', { name: 'Платёж' }))
    expect(await screen.findByTestId('dun-payment')).toHaveTextContent('28.03.2023')
    expect(screen.getByTestId('dun-payment')).toHaveTextContent('до письма')

    await user.click(screen.getByTestId('dun-reply'))
    const sheet = await screen.findByTestId('dun-reply-sheet')
    expect(sheet).toHaveTextContent('Musterinkasso GmbH')
    expect(sheet).toHaveTextContent('28.03.2023')
    await waitFor(() =>
      expect(replies).toContainEqual(expect.objectContaining({ id: 'l1', kind: 'paid' })),
    )
    const reply = screen.getByRole('dialog', { name: 'Ответ на письмо' })
    await user.click(within(reply).getByRole('button', { name: /Ответ/ }))
    await user.click(await screen.findByRole('option', { name: /^Verjährung/ }))
    await waitFor(() =>
      expect(replies).toContainEqual(expect.objectContaining({ id: 'l1', kind: 'time_barred' })),
    )
  })

  it('deletes a letter entered by hand only after the dialog', async () => {
    const deleted: string[] = []
    server.use(
      http.get('*/api/dunning', () =>
        HttpResponse.json(list([letter({ id: 'm1', source: 'manual' })])),
      ),
      http.delete('*/api/dunning/:id', ({ params }) => {
        deleted.push(String(params.id))
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderApp({
      modules: [dunningModule],
      path: '/obligations/dunning?open=dunning_letter:m1',
    })
    const button = await screen.findByRole('button', { name: 'Удалить' })
    await user.click(button)
    await cancelIn(user, 'Удалить письмо «Musterinkasso GmbH»?')
    expect(deleted).toEqual([])
    await user.click(button)
    await confirmIn(
      user,
      'Удалить письмо «Musterinkasso GmbH»?',
      'Удалить',
      'Связанные платежи и документы останутся.',
    )
    await waitFor(() => expect(deleted).toEqual(['m1']))
  })

  it('picks a payment and adds a letter by hand in English', async () => {
    let created: unknown
    let linked: unknown
    meInEnglish()
    server.use(
      http.get('*/api/dunning', () =>
        HttpResponse.json(list([letter({ findings: [], status: 'open' }, ['payment'])])),
      ),
      http.get('*/api/dunning/:id/payment-candidates', () =>
        HttpResponse.json([
          {
            id: 'tx9',
            date: '2023-03-30',
            amount: '-89.90',
            currency: 'EUR',
            name: 'Fernsprech',
            account_name: 'Giro',
            is_shared: false,
          },
        ]),
      ),
      http.put('*/api/dunning/:id/payment', async ({ request }) => {
        linked = await request.json()
        return HttpResponse.json(letter({}))
      }),
      http.post('*/api/dunning', async ({ request }) => {
        created = await request.json()
        return HttpResponse.json(letter({ source: 'manual' }), { status: 201 })
      }),
    )
    const { user } = renderApp({ modules: [dunningModule], path: '/dunning', locale: 'en' })
    const row = await screen.findByTestId('dun-row')
    await user.click(within(row).getByRole('button', { name: /Musterinkasso/ }))
    await user.click(await screen.findByRole('tab', { name: 'Payment' }))
    expect(await screen.findByText('No payment found')).toBeInTheDocument()
    await user.click(screen.getByTestId('dun-pick'))
    const cand = await screen.findByTestId('dun-candidate')
    expect(cand).toHaveTextContent('Fernsprech')
    await user.click(within(cand).getByTestId('dun-link'))
    await waitFor(() => expect(linked).toEqual({ transaction_id: 'tx9' }))

    await user.click(screen.getByTestId('dun-add'))
    const form = await screen.findByRole('dialog', { name: 'New letter' })
    await user.click(within(form).getByRole('button', { name: /Kind of letter/ }))
    await user.click(await screen.findByRole('option', { name: 'Mahnbescheid' }))
    await user.type(within(form).getByLabelText(/^Creditor/), 'Shop')
    await user.type(within(form).getByLabelText(/^Invoice numbers/), 'RE-1, RE-2')
    await user.type(within(form).getByLabelText(/^Principal/), '300,00')
    await user.click(within(form).getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(created).toMatchObject({
        stage: 'court_order',
        title: '',
        creditor: 'Shop',
        collector: '',
        invoice_refs: ['RE-1', 'RE-2'],
        principal: '300.00',
      }),
    )
  })

  it('does not send a German-typed «1.200» principal as 1,20 €', async () => {
    let posted = 0
    server.use(
      http.get('*/api/dunning', () => HttpResponse.json(list([letter({})]))),
      http.post('*/api/dunning', () => {
        posted++
        return HttpResponse.json(letter({ source: 'manual' }), { status: 201 })
      }),
    )
    const { user } = renderApp({ modules: [dunningModule], path: '/dunning' })
    await screen.findByTestId('dun-row')
    await user.click(screen.getByTestId('dun-add'))
    const form = await screen.findByRole('dialog', { name: 'Новое письмо' })
    await user.type(within(form).getByLabelText(/^Кредитор/), 'Muster GmbH')
    await user.type(within(form).getByLabelText(/^Основной долг/), '1.200')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    expect(await within(form).findByText('Проверьте значение')).toBeInTheDocument()
    expect(posted).toBe(0)
  })

  it('puts a letter on a case («Дела») as a private dunning_letter item', async () => {
    let added: unknown = null
    let subject = ''
    server.use(
      http.get('*/api/dunning', () => HttpResponse.json(list([letter({})]))),
      http.get('*/api/cases/for-subject', ({ request }) => {
        subject = new URL(request.url).search
        return HttpResponse.json({ items: [] })
      }),
      http.get('*/api/cases', () =>
        HttpResponse.json({
          items: [
            {
              id: 'c1',
              is_mine: true,
              visibility: 'private',
              title: 'Streit Fernsprech',
              kind: 'dispute',
              status: 'open',
              reference: '',
              notes: '',
              opened_on: '2026-11-01',
              items: 0,
              last_activity: '2026-11-01T09:00:00Z',
              created_at: '2026-11-01T09:00:00Z',
              updated_at: '2026-11-01T09:00:00Z',
            },
          ],
        }),
      ),
      http.post('*/api/cases/c1/items', async ({ request }) => {
        added = await request.json()
        return HttpResponse.json({ id: 'c1', timeline: [] })
      }),
    )
    const { user } = renderApp({
      modules: [dunningModule],
      path: '/obligations/dunning?open=dunning_letter:l1',
    })
    const drawer = await screen.findByTestId('dun-drawer')
    expect(within(drawer).queryByTestId('case-links')).not.toBeInTheDocument()
    await user.click(await within(drawer).findByRole('tab', { name: 'Дела' }))
    const card = await within(drawer).findByTestId('case-links')
    await waitFor(() => expect(within(card).getByTestId('case-links-select')).toBeInTheDocument())
    expect(subject).toContain('kind=dunning_letter')
    expect(subject).toContain('id=l1')
    await user.click(within(card).getByRole('button', { name: /Выберите дело/ }))
    await user.click(await screen.findByRole('option', { name: 'Streit Fernsprech' }))
    await user.click(within(card).getByTestId('case-links-add'))
    await waitFor(() => expect(added).toMatchObject({ kind: 'dunning_letter', subject_id: 'l1' }))
  })

  it('shows a claim as one row with its course, and the archive as a tab', async () => {
    const asked: string[] = []
    const steps = [
      {
        id: 'r1',
        stage: 'reminder' as const,
        level: 0,
        date: '2026-09-11',
        status: 'open' as const,
        sender: 'Beispieltickets',
      },
      {
        id: 'm1',
        stage: 'mahnung' as const,
        level: 1,
        date: '2026-09-16',
        status: 'open' as const,
        total: '151.30',
        sender: 'Beispieltickets',
      },
      {
        id: 'i1',
        stage: 'inkasso' as const,
        level: 0,
        date: '2026-11-03',
        status: 'open' as const,
        total: '198.50',
        sender: 'Musterinkasso GmbH',
      },
    ]
    const caseOf = (id: string, over: Partial<Letter>) =>
      letter({ id, case_id: 'r1', case_size: 3, case_steps: steps, ...over }, ['payment'])
    const open = list([
      caseOf('i1', {}),
      caseOf('m1', {
        stage: 'mahnung',
        level: 1,
        collector: '',
        creditor: 'Beispieltickets',
        latest: false,
      }),
      caseOf('r1', {
        stage: 'reminder',
        collector: '',
        creditor: 'Beispieltickets',
        latest: false,
      }),
    ])
    open.summary.stale = 1
    const stale = list([
      letter(
        {
          id: 'old',
          case_id: 'old',
          status: 'stale',
          status_auto: true,
          stale_reason: 'time_barred',
          creditor: 'Dentallabor Beispiel GmbH',
          collector: '',
        },
        ['payment'],
      ),
    ])
    server.use(
      http.get('*/api/dunning', ({ request }) => {
        const q = new URL(request.url).searchParams.get('status') ?? ''
        asked.push(q)
        return HttpResponse.json(q === 'stale' ? stale : open)
      }),
    )
    const { user } = renderApp({ modules: [dunningModule], path: '/dunning' })
    // One row for the three letters of the claim, the newest shown.
    const row = await screen.findByTestId('dun-row')
    expect(screen.getAllByTestId('dun-row')).toHaveLength(1)
    expect(row).toHaveTextContent('Musterinkasso GmbH')
    expect(row).toHaveTextContent('Письмо 3 по этому требованию')
    await user.click(within(row).getByRole('button', { name: /Musterinkasso/ }))
    await user.click(await screen.findByRole('tab', { name: /Ход требования/ }))
    const timeline = await screen.findByTestId('dun-timeline')
    expect(within(timeline).getAllByTestId('dun-step')).toHaveLength(3)
    expect(timeline).toHaveTextContent('Zahlungserinnerung')
    expect(timeline).toHaveTextContent('1. Mahnung')
    // Picking an earlier step opens that letter.
    await user.click(within(timeline).getByRole('button', { name: /16\.09\.2026/ }))
    await waitFor(() =>
      expect(
        screen.getByRole('heading', { level: 2, name: 'Beispieltickets' }),
      ).toBeInTheDocument(),
    )

    // The archive is a tab of its own, with its count, loaded when chosen.
    expect(asked).not.toContain('stale')
    await user.click(screen.getByRole('radio', { name: /Архив/ }))
    await waitFor(() => expect(asked).toContain('stale'))
    const old = await screen.findByTestId('dun-row')
    await user.click(within(old).getByRole('button', { name: /Dentallabor Beispiel/ }))
    expect(await screen.findByTestId('dun-stale-reason')).toHaveTextContent('Verjährung истекла')
    expect(screen.getByTestId('dun-reopen')).toBeInTheDocument()
  })

  it('keeps the tab in the URL and words a settled letter as a record', async () => {
    let asked = ''
    server.use(
      http.get('*/api/dunning', ({ request }) => {
        asked = new URL(request.url).search
        return HttpResponse.json(
          list([
            letter({
              status: 'paid',
              findings: [
                { ...(letter({}).findings[0] as Letter['findings'][number]), severity: 'info' },
              ],
            }),
          ]),
        )
      }),
    )
    const { user } = renderApp({ modules: [dunningModule], path: '/dunning?status=closed' })
    const row = await screen.findByTestId('dun-row')
    expect(asked).toContain('status=closed')
    expect(screen.getByRole('radio', { name: 'Закрытые' })).toBeChecked()
    expect(screen.queryByTestId('scope-switcher')).toBeNull()
    await user.click(within(row).getByRole('button', { name: /Musterinkasso/ }))
    const f = await screen.findByTestId('dun-f-paid_before')
    expect(f).toHaveTextContent('Оплачено до письма')
    expect(f).not.toHaveTextContent('bereits bezahlt')
    expect(f).toHaveTextContent('к сведению')
  })
})
