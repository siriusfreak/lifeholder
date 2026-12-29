import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import type { ServiceImpl } from '@connectrpc/connect'
import { screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  type CaseDetailSchema,
  type CaseSchema,
  CasesService,
  ItemKind,
  Kind,
  Status,
} from '../../gen/lifeholder/cases/v1/cases_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  HouseholdSchema,
  MemberSchema,
  Role,
} from '../../gen/lifeholder/identity/v1/identity_pb.ts'
import {
  Assignee,
  AssignTo,
  Category,
  type DeadlineSchema,
  Recurrence,
  Rotation,
  TaskOrigin,
  TaskPriority,
  type TaskSchema,
  TaskService,
  TaskStatus,
} from '../../gen/lifeholder/tasks/v1/tasks_pb.ts'
import { confirmIn } from '../../test/confirm.ts'
import { setTestMe, testMe, testSpouseId } from '../../test/identity.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport } from '../../test/transport.ts'
import tasksModule from './index.ts'
import { buildRows, groupOf, matches, rowTitle } from './rows.ts'

setupMswServer()

type TaskInit = MessageInitShape<typeof TaskSchema>
type DeadlineInit = MessageInitShape<typeof DeadlineSchema>
type CaseInit = MessageInitShape<typeof CaseSchema>
type DetailInit = MessageInitShape<typeof CaseDetailSchema>

const TODAY = '2026-11-28'
const T1 = '00000000-0000-4000-8000-0000000000a1'
const T2 = '00000000-0000-4000-8000-0000000000a2'
const T3 = '00000000-0000-4000-8000-0000000000a3'
const T4 = '00000000-0000-4000-8000-0000000000a4'
const T5 = '00000000-0000-4000-8000-0000000000a5'
const C1 = '00000000-0000-4000-8000-0000000000c1'
const C2 = '00000000-0000-4000-8000-0000000000c2'
const SUB = '00000000-0000-4000-8000-0000000000b1'

const task = (over: Partial<TaskInit>): TaskInit =>
  ({
    id: T1,
    ownerId: '00000000-0000-0000-0000-000000000001',
    isMine: true,
    visibility: Visibility.PRIVATE,
    title: 'Задача',
    notes: '',
    status: TaskStatus.OPEN,
    origin: TaskOrigin.USER,
    priority: TaskPriority.NORMAL,
    recurrence: Recurrence.NONE,
    category: Category.OTHER,
    ...over,
  }) as TaskInit

const asDeadline = (x: TaskInit): DeadlineInit => ({
  key: `task:${x.id}`,
  category: x.category ?? Category.OTHER,
  kind: 'task',
  label: x.title ?? '',
  ...(x.due ? { due: x.due } : {}),
  visibility: x.visibility ?? Visibility.PRIVATE,
  isMine: x.isMine ?? true,
  task: x,
})

const vodafone = task({
  id: T1,
  title: 'Оплатить Vodafone за ноябрь',
  due: '2026-11-20',
  category: Category.INVOICE,
  notes: 'Rechnung 11/2026, Kundennummer 123.',
})
const buergeramt = task({
  id: T2,
  title: 'Записаться в Bürgeramt',
  due: TODAY,
  isMine: false,
  visibility: Visibility.HOUSEHOLD,
  ownerId: '00000000-0000-0000-0000-000000000002',
})
const smoke = task({
  id: T3,
  title: 'Проверить дымовые извещатели',
  due: '2027-03-01',
  visibility: Visibility.HOUSEHOLD,
  recurrence: Recurrence.YEARLY,
  assignee: Assignee.PARTNER,
})
const scan = task({ id: T4, title: 'Отсканировать старые договоры' })
const widerspruch = task({
  id: T5,
  title: 'Отправить Widerspruch',
  due: '2026-12-15',
  visibility: Visibility.HOUSEHOLD,
  source: { subjectKind: 'case', subjectId: C1 },
  origin: TaskOrigin.ACTION,
})
const fitx: DeadlineInit = {
  key: `subscription:${SUB}:cancel_by`,
  category: Category.SUBSCRIPTION,
  kind: 'cancel_by',
  label: 'FitX',
  due: '2026-12-02',
  source: { subjectKind: 'subscription', subjectId: SUB },
  visibility: Visibility.HOUSEHOLD,
  isMine: true,
}

const nk: CaseInit = {
  id: C1,
  isMine: true,
  visibility: Visibility.HOUSEHOLD,
  title: 'Nebenkosten 2025: возражение',
  kind: Kind.DISPUTE,
  status: Status.OPEN,
  reference: 'NK-2025-17',
  notes: '',
  openedOn: '2026-11-28',
  items: 3,
}
const old: CaseInit = {
  ...nk,
  id: C2,
  title: 'Umzug 2024',
  kind: Kind.MOVE,
  status: Status.CLOSED,
  closedOn: '2024-12-01',
  reference: '',
  items: 1,
}
const nkDetail: DetailInit = {
  ...nk,
  timeline: [
    {
      id: '00000000-0000-4000-8000-0000000000e1',
      kind: ItemKind.DOCUMENT,
      subjectId: '00000000-0000-4000-8000-0000000000d1',
      isMine: true,
      visibility: Visibility.HOUSEHOLD,
      title: 'NK-Abrechnung_2025.pdf',
      url: '/documents/00000000-0000-4000-8000-0000000000d1',
      occurredOn: '2026-11-28',
    },
    {
      id: '00000000-0000-4000-8000-0000000000e2',
      kind: ItemKind.NOTE,
      isMine: true,
      visibility: Visibility.HOUSEHOLD,
      note: 'Площадь в расчёте 68 м², в договоре 64 м².',
      occurredOn: '2026-11-28',
    },
    {
      id: '00000000-0000-4000-8000-0000000000e3',
      kind: ItemKind.TASK,
      subjectId: '00000000-0000-4000-8000-0000000000f3',
      isMine: true,
      visibility: Visibility.HOUSEHOLD,
      // The server writes the task's day for agents, as ISO.
      title: 'Kaution zurueckfordern · 2026-12-15',
      url: '/tasks?task=00000000-0000-4000-8000-0000000000f3',
      occurredOn: '2026-11-28',
    },
  ],
}

interface Calls {
  update: unknown[]
  create: unknown[]
  remove: unknown[]
  addItem: unknown[]
  setTemplate: unknown[]
}

function render(
  path: string,
  tasks: Partial<ServiceImpl<typeof TaskService>> = {},
  cases: Partial<ServiceImpl<typeof CasesService>> = {},
) {
  const calls: Calls = { update: [], create: [], remove: [], addItem: [], setTemplate: [] }
  const transport = createTestTransport((router) => {
    router.service(TaskService, {
      listDeadlines: () => ({
        today: TODAY,
        items: [asDeadline(vodafone), asDeadline(buergeramt), fitx, asDeadline(widerspruch)],
      }),
      listTasks: () => ({ items: [vodafone, smoke, scan, widerspruch] }),
      getTask: (req) => ({
        task: ([vodafone, smoke, scan].find((x) => x.id === req.id) ?? smoke) as never,
      }),
      updateTask: (req) => {
        calls.update.push(req)
        return { task: vodafone }
      },
      createTask: (req) => {
        calls.create.push(req)
        return { task: { ...scan, id: T4, title: req.title } }
      },
      deleteTask: (req) => {
        calls.remove.push(req)
        return {}
      },
      getActivity: (req) => ({
        month: req.month,
        members: [
          { isMe: true, name: 'Вера', done: 3, assigned: 1 },
          { isMe: false, name: 'Олег', done: 1, assigned: 0 },
        ],
        items: [],
      }),
      listTemplates: () => ({
        items: [
          {
            key: 'smoke_alarms',
            shared: true,
            enabled: false,
            enabledByMe: false,
            recurrence: Recurrence.YEARLY,
            needsCertDate: false,
          },
        ],
      }),
      setTemplate: (req) => {
        calls.setTemplate.push(req)
        return { template: { key: req.key, shared: true, enabled: true } }
      },
      ...tasks,
    })
    router.service(CasesService, {
      listCases: () => ({ items: [nk, old] }),
      getCase: () => ({ case: nkDetail }),
      caseSteps: () => ({
        items: [
          {
            key: 'widerspruch',
            title: 'Widerspruch einlegen',
            notes: '',
            law: '§ 556 BGB',
            url: 'https://www.gesetze-im-internet.de/bgb/__556.html',
          },
        ],
      }),
      listCaseSuggestions: () => ({ items: [] }),
      casesForSubject: () => ({ items: [] }),
      addCaseItem: (req) => {
        calls.addItem.push(req)
        return { case: nkDetail }
      },
      ...cases,
    })
  })
  return { ...renderApp({ modules: [tasksModule], path, transport }), calls }
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date(`${TODAY}T10:00:00`))
})
afterEach(() => vi.useRealTimers())

const rowOf = async (name: string | RegExp) => {
  const title = await screen.findByRole('button', { name })
  const row = title.closest('[data-testid="work-row"]')
  if (!(row instanceof HTMLElement)) throw new Error('no row')
  return row
}

describe('«Дела и сроки»', () => {
  it('lists tasks, deadlines and cases by due date, nearest first', async () => {
    render('/papers/tasks')
    const list = await screen.findByTestId('tasks-list')
    await within(list).findByText('Оплатить Vodafone за ноябрь')
    const text = list.textContent ?? ''
    // Overdue, today, this week, then the months, then «когда будет время».
    const order = [
      'Просрочено',
      'Сегодня',
      'На этой неделе',
      'Декабрь 2026',
      'Март 2027',
      'Когда будет время',
    ]
    let at = -1
    for (const h of order) {
      const i = text.indexOf(h)
      expect(i, h).toBeGreaterThan(at)
      at = i
    }
    // A deadline that is not a task yet, the case with its nearest task's date, a chore far ahead.
    expect(within(list).getByText('Kündigung: FitX')).toBeInTheDocument()
    expect(within(list).getByText('Nebenkosten 2025: возражение')).toBeInTheDocument()
    expect(within(list).getByText('Проверить дымовые извещатели')).toBeInTheDocument()
    // A closed case stays out until asked for.
    expect(within(list).queryByText('Umzug 2024')).toBeNull()
  })

  it('ticks a task off and snoozes another from its row', async () => {
    const { user, calls } = render('/papers/tasks')
    const row = await rowOf(/Оплатить Vodafone/)
    await user.click(within(row).getByRole('button', { name: 'Готово' }))
    await waitFor(() => expect(calls.update).toHaveLength(1))
    expect(calls.update[0]).toMatchObject({ id: T1, status: TaskStatus.DONE })
    const other = await rowOf(/Записаться в Bürgeramt/)
    await user.click(within(other).getByRole('button', { name: 'Отложить' }))
    await waitFor(() => expect(calls.update).toHaveLength(2))
    expect(calls.update[1]).toMatchObject({ id: T2, snoozedUntil: '2026-12-05' })
  })

  it('follows the header scope and the filters', async () => {
    const { user, router } = render('/papers/tasks?scope=mine')
    const list = await screen.findByTestId('tasks-list')
    await within(list).findByText('Оплатить Vodafone за ноябрь')
    // The spouse's shared task is not «Мои».
    expect(within(list).queryByText('Записаться в Bürgeramt')).toBeNull()
    await user.click(
      within(screen.getByRole('radiogroup', { name: 'Что показать' })).getByRole('radio', {
        name: /Дела/,
      }),
    )
    await waitFor(() => expect(router.state.location.search).toContain('kind=cases'))
    expect(within(list).queryByText('Оплатить Vodafone за ноябрь')).toBeNull()
    // The cases filter shows the closed ones too.
    expect(await within(list).findByText('Umzug 2024')).toBeInTheDocument()
    await user.click(
      within(screen.getByRole('radiogroup', { name: 'Что показать' })).getByRole('radio', {
        name: /Все/,
      }),
    )
    await user.type(screen.getByTestId('tasks-search'), 'дымов{Enter}')
    await waitFor(() => expect(router.state.location.search).toContain('q='))
    expect(within(list).getByText('Проверить дымовые извещатели')).toBeInTheDocument()
    expect(within(list).queryByText('Оплатить Vodafone за ноябрь')).toBeNull()
  })

  it('opens a task in the drawer, edits it and deletes it', async () => {
    const { user, calls, router } = render('/papers/tasks')
    await user.click(await screen.findByRole('button', { name: /Оплатить Vodafone/ }))
    const drawer = await screen.findByTestId('task-drawer')
    expect(router.state.location.search).toContain(`open=task%3A${T1}`)
    expect(within(drawer).getByTestId('task-notes')).toHaveTextContent('Kundennummer 123')
    await user.click(within(drawer).getByTestId('task-edit'))
    const form = await screen.findByTestId('task-form')
    const title = within(form).getByRole('textbox', { name: /Что сделать/ })
    await user.clear(title)
    await user.type(title, 'Оплатить Vodafone (ноябрь)')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls.update).toHaveLength(1))
    // Only what changed goes out.
    expect(calls.update[0]).toMatchObject({ id: T1, title: 'Оплатить Vodafone (ноябрь)' })
    expect((calls.update[0] as { due?: string }).due).toBeUndefined()
    await user.click(within(drawer).getByTestId('task-delete'))
    await confirmIn(user, /Удалить задачу/, 'Удалить')
    await waitFor(() => expect(calls.remove).toEqual([expect.objectContaining({ id: T1 })]))
  })

  it('adds a task from «＋ Задача»', async () => {
    const { user, calls } = render('/papers/tasks')
    await user.click(await screen.findByTestId('task-new'))
    const form = await screen.findByTestId('task-form')
    await user.type(within(form).getByRole('textbox', { name: /Что сделать/ }), 'Продлить ВНЖ')
    await user.click(within(form).getByRole('button', { name: 'Добавить' }))
    await waitFor(() => expect(calls.create).toHaveLength(1))
    expect(calls.create[0]).toMatchObject({
      title: 'Продлить ВНЖ',
      visibility: Visibility.PRIVATE,
      recurrence: Recurrence.NONE,
    })
  })

  it('opens a case from its old address with its steps, timeline and documents', async () => {
    const { user, router, calls } = render(`/papers/tasks?case=${C1}`)
    const drawer = await screen.findByTestId('case-drawer')
    await waitFor(() => expect(router.state.location.search).toContain(`open=case%3A${C1}`))
    expect(router.state.location.search).not.toContain('case=0')
    expect(
      within(drawer).getByRole('heading', { name: 'Nebenkosten 2025: возражение' }),
    ).toBeInTheDocument()
    // Its open task and the topic's step.
    expect(await within(drawer).findByText('Отправить Widerspruch')).toBeInTheDocument()
    expect(await within(drawer).findByText('Widerspruch einlegen')).toBeInTheDocument()
    await user.click(within(drawer).getByRole('tab', { name: /Хронология/ }))
    expect(await within(drawer).findByText(/68 м²/)).toBeInTheDocument()
    expect(within(drawer).getByText('Kaution zurueckfordern · 15.12.2026')).toBeInTheDocument()
    await user.type(
      within(drawer).getByRole('textbox', { name: 'Заметка' }),
      'Позвонили в Hausverwaltung',
    )
    await user.click(within(drawer).getByRole('button', { name: 'Добавить заметку' }))
    await waitFor(() => expect(calls.addItem).toHaveLength(1))
    expect(calls.addItem[0]).toMatchObject({
      id: C1,
      kind: ItemKind.NOTE,
      note: 'Позвонили в Hausverwaltung',
    })
    await user.click(within(drawer).getByRole('tab', { name: /Документы/ }))
    expect(
      await within(drawer).findByRole('link', { name: 'NK-Abrechnung_2025.pdf' }),
    ).toHaveAttribute('href', '/papers/documents/00000000-0000-4000-8000-0000000000d1')
  })

  it('opens a deadline that is not a task where it is handled', async () => {
    const { user, router } = render('/papers/tasks')
    const row = await rowOf(/Kündigung: FitX/)
    await user.click(within(row).getByRole('button', { name: 'Открыть' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/obligations/subscriptions'))
    expect(router.state.location.search).toContain(`open=subscription%3A${SUB}`)
  })

  it('switches a template on in «⚙ Настроить» and shows who did what', async () => {
    const { user, calls } = render('/papers/tasks?configure=templates')
    const cfg = await screen.findByTestId('tasks-configure')
    const tpl = await within(cfg).findByTestId('tpl-smoke_alarms')
    await user.click(within(tpl).getByRole('button', { name: 'Включить' }))
    await waitFor(() =>
      expect(calls.setTemplate).toEqual([
        expect.objectContaining({ key: 'smoke_alarms', enabled: true }),
      ]),
    )
  })

  it('shows who did what this month', async () => {
    const { user } = render('/papers/tasks')
    await user.click(await screen.findByTestId('tasks-activity'))
    const drawer = await screen.findByTestId('activity')
    const members = await within(drawer).findAllByTestId('activity-member')
    expect(members[0]).toHaveTextContent('сделано: 3')
    expect(members[1]).toHaveTextContent('Олег')
  })
})

describe('rows', () => {
  const t = ((k: string, v?: Record<string, unknown>) =>
    v ? `${k}:${JSON.stringify(v)}` : k) as never
  it('merges deadlines, the remaining tasks and cases once each', () => {
    const mk = <T,>(x: T) => x as never
    const rows = buildRows(
      [mk(asDeadline(vodafone)), mk(fitx), mk(asDeadline(widerspruch))],
      [mk(vodafone), mk(scan), mk(widerspruch)],
      [mk(nk), mk(old)],
    )
    expect(rows.map((r) => r.id)).toEqual([
      `task:${T1}`,
      `deadline:subscription:${SUB}:cancel_by`,
      `task:${T5}`,
      `task:${T4}`,
      `case:${C1}`,
      `case:${C2}`,
    ])
    // The case is due when its nearest task is; a closed one is not due.
    expect(rows[4]?.due).toBe('2026-12-15')
    expect(rows[5]?.due).toBeUndefined()
    const now = new Date(`${TODAY}T10:00:00`)
    expect(rows.map((r) => groupOf(r, TODAY, now))).toEqual([
      'overdue',
      'week',
      'm:2026-12',
      'undated',
      'm:2026-12',
      'closed',
    ])
    const f = {
      scope: 'all' as const,
      kind: 'all' as const,
      q: '',
      who: undefined,
      agent: true,
      closed: false,
    }
    expect(rows.filter((r) => matches(r, f, rowTitle(t, r))).map((r) => r.id)).toEqual([
      `task:${T5}`,
    ])
  })
})

// Tasks by member id (ADR 0008 §4): a household of three, the chore names its member by id.
describe('members', () => {
  const OLEG = testSpouseId
  const NIKA = '00000000-0000-0000-0000-000000000003'
  beforeEach(() => {
    const household = testMe.household
    if (!household) throw new Error('no household')
    // A message, not an init: setTestMe keeps a Me as it is given.
    setTestMe({
      household: create(HouseholdSchema, {
        ...household,
        members: [
          ...household.members,
          create(MemberSchema, {
            id: NIKA,
            email: 'nika@example.test',
            displayName: 'Ника',
            role: Role.MEMBER,
            isMe: false,
          }),
        ],
      }),
    })
  })
  const chore = task({
    ...smoke,
    assignee: Assignee.OTHER,
    assigneeMemberId: OLEG,
    rotation: Rotation.ROUND_ROBIN,
    rotationMemberIds: [OLEG, NIKA],
  })
  const only = {
    listDeadlines: () => ({ today: TODAY, items: [] }),
    listTasks: () => ({ items: [chore] }),
    getTask: () => ({ task: chore }),
  }

  it('shows who does a chore by name and assigns it to any member', async () => {
    const { user, calls } = render('/papers/tasks', only)
    const row = await rowOf(/Проверить дымовые/)
    await waitFor(() => expect(within(row).getByTestId('assignee-chip')).toHaveTextContent('Олег'))
    await user.click(within(row).getByRole('button', { name: /Проверить дымовые/ }))
    const drawer = await screen.findByTestId('task-drawer')
    expect(within(drawer).getByTestId('task-who')).toHaveTextContent(
      'Олег · по очереди: Олег → Ника',
    )
    await user.click(within(drawer).getByRole('button', { name: 'Ещё' }))
    expect(screen.queryByRole('menuitem', { name: 'Назначить: Олег' })).toBeNull()
    await user.click(await screen.findByRole('menuitem', { name: 'Назначить: Ника' }))
    await waitFor(() => expect(calls.update).toHaveLength(1))
    expect(calls.update[0]).toMatchObject({ assignee: AssignTo.MEMBER, assignToMemberId: NIKA })
  })

  it('makes a shared task for a member picked by name', async () => {
    const { user, calls } = render('/papers/tasks', only)
    await user.click(await screen.findByTestId('task-new'))
    const form = await screen.findByTestId('task-form')
    await user.type(within(form).getByRole('textbox', { name: /Что сделать/ }), 'Полить цветы')
    await user.click(within(form).getByRole('switch', { name: /Общая/ }))
    await user.click(within(form).getByRole('button', { name: /Кто делает/ }))
    // Every member by name; «по очереди» only for a repeating task.
    expect(screen.getByRole('option', { name: 'Олег' })).toBeInTheDocument()
    expect(screen.queryByRole('option', { name: /По очереди/ })).toBeNull()
    await user.click(screen.getByRole('option', { name: 'Ника' }))
    await user.click(within(form).getByRole('button', { name: 'Добавить' }))
    await waitFor(() => expect(calls.create).toHaveLength(1))
    expect(calls.create[0]).toMatchObject({
      title: 'Полить цветы',
      visibility: Visibility.HOUSEHOLD,
      assignee: Assignee.OTHER,
      assignToMemberId: NIKA,
    })
  })

  it('names who did what by member id', async () => {
    const { user } = render('/papers/tasks', {
      ...only,
      getActivity: (req) => ({
        month: req.month,
        members: [
          { isMe: true, name: 'Вера', done: 0, assigned: 0, memberId: testMe.id },
          { isMe: false, name: 'Олег', done: 0, assigned: 0, memberId: OLEG },
          { isMe: false, name: 'Ника', done: 1, assigned: 0, memberId: NIKA },
        ],
        items: [
          {
            taskId: T3,
            title: 'Проверить дымовые извещатели',
            completedAt: timestampFromDate(new Date(`${TODAY}T09:00:00Z`)),
            byMe: false,
            byMemberId: NIKA,
          },
        ],
      }),
    })
    await user.click(await screen.findByTestId('tasks-activity'))
    const item = await within(await screen.findByTestId('activity')).findByTestId('activity-item')
    expect(item).toHaveTextContent('Ника')
    expect(item).not.toHaveTextContent('Олег')
  })
})

// A household of one (ADR 0008 §4): a shared chore is the only member's; nobody to hand it over to.
describe('a household of one', () => {
  const mine = task({
    ...smoke,
    assignee: Assignee.ME,
    assigneeMemberId: testMe.id,
    rotation: Rotation.ROUND_ROBIN,
  })
  const only = {
    listDeadlines: () => ({ today: TODAY, items: [] }),
    listTasks: () => ({ items: [mine] }),
    getTask: () => ({ task: mine }),
  }

  it('offers no hand-over and no other member', async () => {
    const household = testMe.household
    if (!household) throw new Error('no household')
    setTestMe({
      household: create(HouseholdSchema, {
        ...household,
        members: household.members.filter((m) => m.isMe),
      }),
    })
    const { user } = render('/papers/tasks', only)
    const row = await rowOf(/Проверить дымовые/)
    await user.click(within(row).getByRole('button', { name: /Проверить дымовые/ }))
    const drawer = await screen.findByTestId('task-drawer')
    await user.click(within(drawer).getByRole('button', { name: 'Ещё' }))
    expect(await screen.findByRole('menuitem', { name: 'Не чередовать' })).toBeInTheDocument()
    expect(screen.queryByRole('menuitem', { name: 'Отдать другому' })).toBeNull()
    expect(screen.queryByRole('menuitem', { name: /^Назначить:/ })).toBeNull()
  })

  it('keeps the hand-over for two members', async () => {
    const { user } = render('/papers/tasks', only)
    const row = await rowOf(/Проверить дымовые/)
    await user.click(within(row).getByRole('button', { name: /Проверить дымовые/ }))
    const drawer = await screen.findByTestId('task-drawer')
    await user.click(within(drawer).getByRole('button', { name: 'Ещё' }))
    expect(await screen.findByRole('menuitem', { name: 'Отдать другому' })).toBeInTheDocument()
    expect(screen.getByRole('menuitem', { name: 'Назначить: Олег' })).toBeInTheDocument()
  })
})
