import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import type { ServiceImpl } from '@connectrpc/connect'
import { act, screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { beforeAll, describe, expect, it } from 'vitest'
import {
  ActionsService,
  Consent,
  type Decision,
  DecisionSchema,
  DecisionStatus,
  Origin,
  RiskClass,
  Surface,
} from '../../gen/lifeholder/actions/v1/actions_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  BriefPart,
  ChangeEvent,
  HomeService,
  Surface as HomeSurface,
  KpiKey,
} from '../../gen/lifeholder/home/v1/home_pb.ts'
import { TaskService, TaskStatus } from '../../gen/lifeholder/tasks/v1/tasks_pb.ts'
import { fakeEventSourceFactory } from '../../test/fakeEventSource.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport } from '../../test/transport.ts'

setupMswServer()

// The toast's listener is a lazy chunk of the shell: loaded before the tests emit their notices.
beforeAll(() => import('../../app/agentRunsListener.tsx'))

type Init = MessageInitShape<typeof DecisionSchema>
// Overrides of a fixture's fields (plain objects for nested messages).
type Over = Record<string, unknown>

const now = new Date()
const ts = (d: Date) => timestampFromDate(d)
const inDays = (n: number) => new Date(now.getTime() + n * 86_400_000)

// A C1 plan of an MCP client, read from a mail, that makes a record visible to the spouse.
function c1(over: Over = {}): Decision {
  return create(DecisionSchema, {
    id: '11111111-1111-4111-8111-111111111111',
    kind: 'finance.set_category',
    status: DecisionStatus.PROPOSED,
    origin: Origin.MCP,
    author: { isMe: true, surface: Surface.MCP, clientLabel: 'Ноутбук' },
    summary: 'Разнёс покупки по вашей инструкции про Bäckerei.',
    diff: [
      {
        entity: 'transaction',
        id: 't1',
        label: 'REWE 12.11',
        field: 'Категория',
        before: '—',
        after: 'Продукты',
        shared: true,
      },
    ],
    diffRecords: 1,
    riskClass: RiskClass.C1,
    provenance: { readUntrusted: true, sources: ['mail'] },
    can: { approve: true, reject: true },
    createdAt: ts(now),
    expiresAt: ts(inDays(6)),
    ...over,
  } as Init)
}

// A C3 plan: never in a batch.
function c3(over: Over = {}): Decision {
  return create(DecisionSchema, {
    id: '33333333-3333-4333-8333-333333333333',
    kind: 'tax.item_decide',
    status: DecisionStatus.PROPOSED,
    origin: Origin.CHAT,
    author: { isMe: true, surface: Surface.CHAT },
    diff: [{ entity: 'tax_item', id: 'x1', label: 'Handwerker', field: 'Решение', after: 'да' }],
    diffRecords: 1,
    riskClass: RiskClass.C3,
    batchBlock: 'class_c3',
    can: { approve: true, reject: true },
    createdAt: ts(now),
    ...over,
  } as Init)
}

interface Calls {
  approved: string[]
  batches: string[][]
  revertedSessions: string[]
}

function transport(
  decisions: Decision[],
  calls: Calls,
  extra: {
    actions?: Partial<ServiceImpl<typeof ActionsService>>
    home?: Partial<ServiceImpl<typeof HomeService>>
    tasks?: Partial<ServiceImpl<typeof TaskService>>
  } = {},
) {
  return createTestTransport((r) => {
    r.service(ActionsService, {
      listDecisions: () => ({ items: decisions, total: decisions.length }),
      countDecisions: () => ({ total: decisions.length }),
      getDecision: ({ id }) => ({ decision: decisions.find((d) => d.id === id) ?? c1({ id }) }),
      approveDecision: ({ id }) => {
        calls.approved.push(id)
        return {}
      },
      batchApproveDecisions: ({ ids }) => {
        calls.batches.push([...ids])
        return { results: ids.map((id) => ({ id, error: '' })) }
      },
      ...extra.actions,
    })
    r.service(HomeService, {
      getBrief: () => ({
        kpis: [
          { key: KpiKey.SPENDING, value: { amount: '1240.50', currency: 'EUR' } },
          { key: KpiKey.INCOME, value: { amount: '3100.00', currency: 'EUR' } },
          { key: KpiKey.NET_WORTH, value: { amount: '9400.00', currency: 'EUR' }, count: 2 },
        ],
        sources: {
          ok: 3,
          total: 5,
          issues: [
            { source: 'N26', status: 'stale' },
            { source: 'jobs', status: 'failing' },
          ],
        },
        agentActivity: [
          {
            sessionId: 'sess-1',
            surface: HomeSurface.MCP,
            clientLabel: 'Ноутбук',
            state: 'done',
            plans: 3,
            waiting: 1,
            applied: 2,
            mailTaint: true,
          },
        ],
      }),
      listChangesSince: () => ({ items: [] }),
      ...extra.home,
    })
    if (extra.tasks) r.service(TaskService, extra.tasks)
  })
}

const noCalls = (): Calls => ({ approved: [], batches: [], revertedSessions: [] })

describe('Главная «Нужно решить»', () => {
  it('shows the server’s diff first, the agent’s words under it, who made it and from what', async () => {
    const calls = noCalls()
    const { user } = renderApp({ path: '/', transport: transport([c1(), c3()], calls) })
    // The heading counts the queue: the rows the list shows, what the hub tab and the badge count.
    await waitFor(() => expect(screen.getByTestId('page-title')).toHaveTextContent('Нужно решить2'))

    // The title comes from the money manifest's renderer for finance.set_category.
    const card = await screen.findByRole('article', { name: 'Категория транзакций · записей: 1' })
    const diff = within(card).getByRole('table', { name: 'Что изменится' })
    const explain = within(card).getByRole('region', { name: 'Пояснение агента' })
    expect(diff).toHaveTextContent('REWE 12.11')
    expect(diff).toHaveTextContent('Продукты')
    expect(diff).toHaveTextContent('станет видно: Олег')
    // The diff comes before the explanation, which is signed as the agent's.
    expect(diff.compareDocumentPosition(explain) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(explain).toHaveTextContent('Разнёс покупки')
    expect(card).toHaveTextContent('MCP · Ноутбук')
    expect(card).toHaveTextContent('основание: письмо')
    expect(card).toHaveTextContent('C1')
    // Nothing the agent wrote is a link.
    expect(within(explain).queryByRole('link')).toBeNull()

    // C3 is locked out of the batch and says why; its group counts what it leaves out.
    const locked = screen.getByRole('article', { name: /Налоговые позиции/ })
    expect(within(locked).getByRole('img', { name: /C3 — только по одному/ })).toBeInTheDocument()
    expect(within(locked).queryByRole('checkbox')).toBeNull()
    expect(screen.getByText(/исключено: 1/)).toBeInTheDocument()

    await user.click(within(card).getByRole('button', { name: 'Принять' }))
    await waitFor(() => expect(calls.approved).toEqual([c1().id]))
  })

  it('moves with J/K, selects with X and approves the selection with ⌘↵', async () => {
    const calls = noCalls()
    const second = c1({ id: '22222222-2222-4222-8222-222222222222', riskClass: RiskClass.C2 })
    const { user } = renderApp({ path: '/', transport: transport([c1(), second, c3()], calls) })
    await screen.findAllByRole('article')
    await user.keyboard('j')
    await user.keyboard('x')
    const bar = await screen.findByRole('toolbar', { name: 'Действия с выбранным' })
    expect(bar).toHaveTextContent('Выбрано 1')
    // X on the C3 plan selects nothing.
    await user.keyboard('jjx')
    expect(bar).toHaveTextContent('Выбрано 1')
    await user.keyboard('{Meta>}{Enter}{/Meta}')
    await waitFor(() => expect(calls.batches).toEqual([[c1().id]]))
    expect(await screen.findByText('Принято: 1 из 1')).toBeInTheDocument()
  })

  it('moves keyboard focus with J/K and to the next card when an approved one leaves', async () => {
    const calls = noCalls()
    const second = c1({ id: '22222222-2222-4222-8222-222222222222', riskClass: RiskClass.C2 })
    const items = [c1(), second]
    const { user } = renderApp({
      path: '/',
      transport: transport(items, calls, {
        actions: {
          listDecisions: () => {
            const open = items.filter((d) => !calls.approved.includes(d.id))
            return { items: open, total: open.length }
          },
        },
      }),
    })
    const [first] = await screen.findAllByRole('article')
    await user.keyboard('j')
    expect(document.activeElement).toBe(first)
    expect(first).toHaveAttribute('aria-current', 'true')
    await user.keyboard('j')
    const [, next] = screen.getAllByRole('article')
    expect(document.activeElement).toBe(next)
    await user.keyboard('k')
    // Tab goes on from the card under the cursor; approving it keeps the focus in the queue.
    await user.tab()
    const approve = within(first as HTMLElement).getByRole('button', { name: 'Принять' })
    approve.focus()
    await user.keyboard('{Enter}')
    await waitFor(() => expect(screen.getAllByRole('article')).toHaveLength(1))
    await waitFor(() => expect(document.activeElement).toBe(screen.getAllByRole('article')[0]))
  })

  it('selects a group’s C1 and C2 at once, never its C3', async () => {
    const calls = noCalls()
    const second = c1({ id: '22222222-2222-4222-8222-222222222222', riskClass: RiskClass.C2 })
    const { user } = renderApp({ path: '/', transport: transport([c1(), second, c3()], calls) })
    await user.click(await screen.findByRole('button', { name: 'Принять все C1 и C2 (2)' }))
    await waitFor(() => expect(calls.batches).toEqual([[c1().id, second.id]]))
  })

  it('shows the queue as a table in the compact density', async () => {
    const { user } = renderApp({ path: '/', transport: transport([c1(), c3()], noCalls()) })
    await screen.findAllByRole('article')
    await user.click(screen.getByRole('radio', { name: 'Плотно' }))
    const table = await screen.findByRole('table')
    expect(within(table).getByText('Категория транзакций · записей: 1')).toBeInTheDocument()
    expect(screen.queryAllByRole('article')).toHaveLength(0)
  })

  it('shows «Состояние» and what the agents did, with a revert of a whole session and its report', async () => {
    const calls = noCalls()
    const { user } = renderApp({
      path: '/',
      transport: transport([], calls, {
        actions: {
          revertSession: ({ sessionId }) => {
            calls.revertedSessions.push(sessionId)
            return { report: { reverted: 2, skipped: [] } }
          },
        },
      }),
    })
    expect(await screen.findByText('Ничего не ждёт вашего решения.')).toBeInTheDocument()
    const state = await screen.findByRole('region', { name: /Состояние/ })
    expect(await within(state).findByText('Расходы')).toBeInTheDocument()
    // Counted as «Источники» counts them; a source is named as that page names it.
    expect(state).toHaveTextContent('Источники 3 из 5')
    expect(state).toHaveTextContent('Фоновые задачи: ошибка')
    // Accounts without a balance are not summed as 0: the figure says it leaves them out.
    expect(state).toHaveTextContent('не учтено счетов без баланса: 2')
    expect(state).toHaveTextContent('N26: давно не обновлялся')

    const feed = screen.getByRole('region', { name: 'Что сделали агенты' })
    expect(await within(feed).findByText('MCP · Ноутбук')).toBeInTheDocument()
    expect(feed).toHaveTextContent('читал почту')
    expect(feed).toHaveTextContent('планов 3 · ждут 1 · применено 2')
    await user.click(within(feed).getByRole('button', { name: 'Откатить всё' }))
    const dialog = await screen.findByRole('dialog', { name: 'Откатить всё поручение?' })
    await user.click(within(dialog).getByRole('button', { name: 'Откатить всё' }))
    await waitFor(() => expect(calls.revertedSessions).toEqual(['sess-1']))
    expect(await screen.findByRole('dialog', { name: 'Откат выполнен' })).toHaveTextContent(
      'Возвращено: 2',
    )
  })

  it('shows «Сейчас» as the accounts’ balances and today’s expected charge apart', async () => {
    const eur = (amount: string) => ({ amount, currency: 'EUR' })
    const pt = (date: string, amount: string) => ({ date, balance: eur(amount) })
    renderApp({
      path: '/',
      transport: transport([], noCalls(), {
        home: {
          getBrief: () => ({
            forecast: {
              // A receipt of 117 € is not booked yet: the line has it from today on, «now» not.
              now: pt('2026-12-01', '555.79'),
              low: pt('2026-12-03', '400.00'),
              end: pt('2026-12-03', '400.00'),
              days: 3,
              points: [
                pt('2026-12-01', '438.79'),
                pt('2026-12-02', '438.79'),
                pt('2026-12-03', '400.00'),
              ],
              dueIn: eur('0.00'),
              dueOut: eur('-117.00'),
              // The card account's feed drifts: not in the line, and the card says so.
              unreliableAccounts: ['Kreditkarte'],
            },
          }),
        },
      }),
    })
    const state = await screen.findByRole('region', { name: /Состояние/ })
    const due = await within(state).findByTestId('home-forecast-due')
    expect(due).toHaveTextContent(/^ожидается списаний: 117,00\s€$/)
    expect(within(state).getByText('Сейчас').nextElementSibling).toHaveTextContent(/^555,79\s€$/)
    expect(within(state).getByTestId('home-forecast-unreliable')).toHaveTextContent(
      'Без счетов с ненадёжной выпиской: Kreditkarte.',
    )
  })

  it('shows each part of «Состояние» as it comes, not after the slowest', async () => {
    const asked: BriefPart[][] = []
    renderApp({
      path: '/',
      transport: transport([], noCalls(), {
        home: {
          getBrief: ({ parts }) => {
            asked.push([...parts])
            // The forecast never answers here; the month's totals and the sources do.
            if (parts.includes(BriefPart.FORECAST)) return new Promise(() => {})
            return {
              kpis: [
                { key: KpiKey.SPENDING, value: { amount: '1240.50', currency: 'EUR' } },
                { key: KpiKey.NET_WORTH, value: { amount: '9400.00', currency: 'EUR' } },
              ],
              sources: { ok: 5, total: 5, issues: [] },
            }
          },
        },
      }),
    })
    const state = await screen.findByRole('region', { name: /Состояние/ })
    expect(await within(state).findByText('Расходы')).toBeInTheDocument()
    expect(await within(state).findByText('Капитал')).toBeInTheDocument()
    expect(state).toHaveTextContent('Источники 5 из 5')
    // One request per part, and each part shows only its own figures (no second «Расходы»).
    expect(within(state).getAllByText('Расходы')).toHaveLength(1)
    expect(asked.map((p) => p.join(',')).sort()).toEqual(
      expect.arrayContaining([
        String(BriefPart.MONEY),
        String(BriefPart.FORECAST),
        String(BriefPart.NET_WORTH),
        String(BriefPart.SOURCES),
        String(BriefPart.ACTIVITY),
      ]),
    )
  })

  it('labels the diff in the reader’s words: fields, categories, the booking, newest first', async () => {
    server.use(
      http.get('*/api/finance/categories', () =>
        HttpResponse.json([
          { key: 'groceries', name_ru: 'Продукты', name_en: 'Groceries', name_de: 'Lebensmittel' },
          {
            key: 'groceries.supermarket',
            parent: 'groceries',
            name_ru: 'Супермаркет',
            name_en: 'Supermarket',
            name_de: 'Supermarkt',
          },
        ]),
      ),
    )
    const row = (id: string, date: string, amount: string) => ({
      entity: 'transaction',
      id,
      label: `${date} · REWE · ${amount} EUR`,
      ref: {
        id,
        label: `${date} · REWE · ${amount} EUR`,
        name: 'REWE',
        date,
        amount: { amount, currency: 'EUR' },
      },
      field: 'category',
      before: 'groceries.supermarket',
      after: 'groceries',
    })
    const plan = c1({
      kind: 'finance.bulk_edit',
      diff: [row('t1', '2026-09-06', '-12.00'), row('t2', '2026-11-06', '-64.20')],
      diffRecords: 2,
    })
    renderApp({ path: '/', transport: transport([plan], noCalls()) })
    const card = await screen.findByRole('article')
    const diff = within(card).getByRole('table', { name: 'Что изменится' })
    await waitFor(() => expect(diff).toHaveTextContent('Продукты · Супермаркет'))
    expect(diff).toHaveTextContent('Категория')
    expect(diff).not.toHaveTextContent('groceries')
    expect(diff).not.toHaveTextContent('EUR')
    // The newest booking first.
    expect(diff.textContent?.indexOf('REWE · 06.11')).toBeLessThan(
      diff.textContent?.indexOf('REWE · 06.09') ?? -1,
    )
  })

  it('counts the same rows in the heading, the hub tab, the sidebar badge and the list', async () => {
    const day = new Date()
    const due = `${day.getFullYear()}-${String(day.getMonth() + 1).padStart(2, '0')}-${String(day.getDate()).padStart(2, '0')}`
    renderApp({
      path: '/',
      transport: transport([], noCalls(), {
        tasks: {
          listDeadlines: () => ({
            today: due,
            items: [
              {
                key: 'x',
                label: 'Kfz-Steuer',
                due,
                isMine: true,
                visibility: Visibility.PRIVATE,
              },
            ],
          }),
        },
      }),
    })
    // No plan waits, one to-do does: «Нужно решить 1», not 0.
    expect(await screen.findByText('Kfz-Steuer')).toBeInTheDocument()
    await waitFor(() => expect(screen.getByTestId('page-title')).toHaveTextContent('Нужно решить1'))
    expect(screen.getByTestId('hub-count-home')).toHaveTextContent('1')
    const tab = screen.getByRole('link', { name: /Нужно решить/ })
    expect(tab).toHaveTextContent('1')
  })

  it('names a deadline without a label by its kind', async () => {
    const today = new Date()
    const due = `${today.getFullYear()}-${String(today.getMonth() + 1).padStart(2, '0')}-${String(today.getDate()).padStart(2, '0')}`
    renderApp({
      path: '/',
      transport: transport([], noCalls(), {
        tasks: {
          listDeadlines: () => ({
            today: due,
            items: [{ key: 'x', label: '', due, isMine: true, visibility: Visibility.HOUSEHOLD }],
          }),
        },
      }),
    })
    const row = (await screen.findByText(/общая/)).closest('li') as HTMLElement
    expect(row.querySelector('[class*="title"]')).toHaveTextContent('Срок')
  })

  it('opens a tax deadline’s record in the deadline’s year', async () => {
    const day = new Date()
    const due = `${day.getFullYear()}-${String(day.getMonth() + 1).padStart(2, '0')}-${String(day.getDate()).padStart(2, '0')}`
    renderApp({
      path: '/',
      transport: transport([], noCalls(), {
        tasks: {
          listDeadlines: () => ({
            today: due,
            items: [
              {
                key: 'f',
                label: 'Einspruch',
                due,
                year: 2024,
                source: { subjectKind: 'tax_finding', subjectId: 'f1' },
                isMine: true,
                visibility: Visibility.PRIVATE,
              },
            ],
          }),
        },
      }),
    })
    const row = (await screen.findByText('Einspruch')).closest('li') as HTMLElement
    const link = row.querySelector('a') as HTMLAnchorElement
    expect(new URL(link.href).searchParams.get('year')).toBe('2024')
    expect(new URL(link.href).searchParams.get('open')).toBe('tax_finding:f1')
  })

  it('opens a task from its title, not only its «Готово»', async () => {
    const day = new Date()
    const due = `${day.getFullYear()}-${String(day.getMonth() + 1).padStart(2, '0')}-${String(day.getDate()).padStart(2, '0')}`
    renderApp({
      path: '/',
      transport: transport([], noCalls(), {
        tasks: {
          listDeadlines: () => ({
            today: due,
            items: [
              {
                key: 'task:t1',
                label: 'Обзор месяца',
                due,
                task: { id: 't1', title: 'Обзор месяца', status: TaskStatus.OPEN },
                isMine: true,
                visibility: Visibility.PRIVATE,
              },
            ],
          }),
        },
      }),
    })
    const link = await screen.findByRole('link', { name: 'Обзор месяца' })
    expect(new URL((link as HTMLAnchorElement).href).searchParams.get('open')).toBe('task:t1')
  })

  it('lists the latest reverts by who reverted them, not who decided', async () => {
    const asked: unknown[] = []
    renderApp({
      path: '/',
      transport: transport([], noCalls(), {
        home: {
          listChangesSince: (req) => {
            asked.push({ newestFirst: req.newestFirst, events: req.events, pageSize: req.pageSize })
            return {
              items: [
                {
                  decisionId: 'p1',
                  event: ChangeEvent.REVERTED,
                  kind: 'finance.bulk_edit',
                  records: 4,
                  decidedByMe: true,
                  revertedByMe: false,
                  reverted: 3,
                  skipped: 1,
                },
              ],
            }
          },
        },
      }),
    })
    const feed = await screen.findByRole('region', { name: 'Что сделали агенты' })
    expect(await within(feed).findByText(/откачено: /)).toBeInTheDocument()
    expect(within(feed).queryByText(/откачено вами/)).toBeNull()
    expect(asked[0]).toEqual({ newestFirst: true, events: [ChangeEvent.REVERTED], pageSize: 3 })
  })

  it('says when an agent applied a plan, with «Посмотреть» opening it and «Отменить»', async () => {
    const applied = c1({
      status: DecisionStatus.EXECUTED,
      consent: Consent.CONVERSATION,
      decidedByMe: true,
      can: { revert: true },
    })
    const { factory, instances } = fakeEventSourceFactory()
    const { user, router } = renderApp({
      path: '/',
      transport: transport([], noCalls(), {
        actions: { getDecision: () => ({ decision: applied }) },
      }),
      createEventSource: factory,
    })
    await screen.findByText('Ничего не ждёт вашего решения.')
    act(() => {
      instances[0]?.open()
      instances[0]?.emit('notice', {
        kind: 'actions.executed',
        subject_kind: 'proposal',
        subject_id: applied.id,
      })
    })
    expect(await screen.findByText('Агент изменил записи: 1')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Отменить' })).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Посмотреть' }))
    await waitFor(() =>
      expect(new URLSearchParams(router.state.location.search).get('decision')).toBe(applied.id),
    )
    const opened = await screen.findByRole('region', { name: 'Открыто по ссылке' })
    expect(await within(opened).findByRole('article')).toHaveAttribute('data-highlight')
  })

  it('does not toast what the person approved in the app themselves', async () => {
    const mine = c1({
      status: DecisionStatus.EXECUTED,
      consent: Consent.APP,
      decidedByMe: true,
    })
    const { factory, instances } = fakeEventSourceFactory()
    renderApp({
      path: '/',
      transport: transport([], noCalls(), {
        actions: { getDecision: () => ({ decision: mine }) },
      }),
      createEventSource: factory,
    })
    await screen.findByText('Ничего не ждёт вашего решения.')
    act(() => {
      instances[0]?.open()
      instances[0]?.emit('notice', { kind: 'actions.executed', subject_id: mine.id })
    })
    await new Promise((r) => setTimeout(r, 30))
    expect(screen.queryByText('Агент изменил записи: 1')).toBeNull()
  })
})
