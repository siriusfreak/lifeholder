import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import {
  FieldPathElementSchema,
  FieldPathSchema,
  ViolationSchema,
  ViolationsSchema,
} from '@bufbuild/protovalidate/gen/buf/validate/validate_pb.js'
import { Code, ConnectError, type ServiceImpl } from '@connectrpc/connect'
import { act, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import {
  ActionsService,
  type Decision,
  Origin as DecisionOrigin,
  DecisionSchema,
  DecisionStatus,
  RiskClass,
  Surface,
} from '../../gen/lifeholder/actions/v1/actions_pb.ts'
import { AppError, ErrorDetailSchema } from '../../gen/lifeholder/common/v1/errors_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  FieldType,
  Origin,
  PipelineService,
  type Rule,
  RuleSchema,
  type Run,
  RunSchema,
  RunStatus,
} from '../../gen/lifeholder/pipelines/v1/pipelines_pb.ts'
import { cancelIn, confirmIn } from '../../test/confirm.ts'
import { fakeEventSourceFactory } from '../../test/fakeEventSource.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport, rpcError } from '../../test/transport.ts'
import { pluralForm } from './parts.tsx'

setupMswServer()

const ME = '00000000-0000-0000-0000-000000000001'
const PARTNER = '00000000-0000-0000-0000-000000000002'
const R1 = '00000000-0000-4000-8000-0000000000a1'
const R2 = '00000000-0000-4000-8000-0000000000a2'
const R3 = '00000000-0000-4000-8000-0000000000a3'
const R9 = '00000000-0000-4000-8000-0000000000a9'
const P1 = '00000000-0000-4000-8000-0000000000b1'
const P2 = '00000000-0000-4000-8000-0000000000b2'

const at = timestampFromDate(new Date('2026-11-18T10:00:00Z'))

function rule(over: Record<string, unknown> = {}): Rule {
  return create(RuleSchema, {
    id: R1,
    ownerId: ME,
    isMine: true,
    visibility: Visibility.PRIVATE,
    name: 'Amazon-чеки → метка lh/receipt',
    triggerKind: 'email.classified',
    condition: 'email.from endsWith "@amazon.de"',
    steps: [{ action: 'gmail.label', params: { label: 'lh/receipt' }, auto: false }],
    enabled: false,
    trial: true,
    origin: Origin.AGENT,
    runCount: 0,
    createdAt: at,
    updatedAt: at,
    ...over,
  } as MessageInitShape<typeof RuleSchema>)
}

const rules: Rule[] = [
  rule(),
  rule({
    id: R2,
    name: 'Посылка в пункте выдачи → задача',
    triggerKind: 'shipment.status_changed',
    condition: 'shipment.status == "ready_for_pickup"',
    steps: [{ action: 'task.create', params: { title: 'Забрать посылку' }, auto: true }],
    enabled: true,
    trial: false,
    origin: Origin.SYSTEM,
    runCount: 5,
  }),
  rule({
    id: R3,
    ownerId: PARTNER,
    isMine: false,
    visibility: Visibility.HOUSEHOLD,
    name: 'Счёт ремесленника → налоги §35a',
    triggerKind: 'document.extracted',
    enabled: true,
    trial: false,
    origin: Origin.USER,
    runCount: 14,
  }),
]

const catalog = {
  triggers: [
    {
      kind: 'shipment.status_changed',
      subjectKind: 'shipment',
      description: 'status',
      fields: [
        { name: 'event.kind', type: FieldType.STRING },
        { name: 'shipment.status', type: FieldType.STRING },
      ],
    },
  ],
  actions: [
    { kind: 'gmail.label', paramsSchema: {}, autoApprove: false, external: true },
    { kind: 'task.create', paramsSchema: {}, autoApprove: true, external: false },
  ],
  functions: ['day(time) string'],
}

const run: Run = create(RunSchema, {
  id: '00000000-0000-4000-8000-0000000000c1',
  ruleId: R2,
  ruleName: 'Посылка в пункте выдачи → задача',
  isMine: true,
  visibility: Visibility.PRIVATE,
  eventId: 'e1',
  eventKind: 'shipment.status_changed',
  subject: { subjectKind: 'shipment', subjectId: 's1' },
  status: RunStatus.MATCHED,
  steps: [{ action: 'task.create', proposalId: 'p9', auto: true, status: 'executed' }],
  createdAt: timestampFromDate(new Date('2026-11-18T09:15:00Z')),
})

// A rule's plan to approve: what a rule proposed, the server's diff of it.
function proposal(over: Record<string, unknown> = {}): Decision {
  return create(DecisionSchema, {
    id: P1,
    kind: 'pipeline.create_rule',
    status: DecisionStatus.PROPOSED,
    origin: DecisionOrigin.RULE,
    author: { isMe: true, surface: Surface.RULE },
    diff: [{ entity: 'pipeline_rule', label: 'Pickup', field: 'name', after: 'Pickup' }],
    diffRecords: 1,
    riskClass: RiskClass.C1,
    can: { approve: true, reject: true },
    createdAt: at,
    ...over,
  } as MessageInitShape<typeof DecisionSchema>)
}

interface Calls {
  listRules: number
  updated: unknown[]
  deleted: string[]
  created: unknown[]
  dryRuns: unknown[]
  drafts: unknown[]
  approved: string[]
  rejected: { id: string; note: string }[]
}

function backend(
  over: {
    rules?: Rule[]
    proposals?: Decision[]
    pipelines?: Partial<ServiceImpl<typeof PipelineService>>
  } = {},
) {
  const calls: Calls = {
    listRules: 0,
    updated: [],
    deleted: [],
    created: [],
    dryRuns: [],
    drafts: [],
    approved: [],
    rejected: [],
  }
  const list = over.rules ?? rules
  const decisions = over.proposals ?? [proposal()]
  const transport = createTestTransport((r) => {
    r.service(PipelineService, {
      listRules: () => {
        calls.listRules++
        return { items: list }
      },
      updateRule: (req) => {
        calls.updated.push({ ...req, $typeName: undefined })
        const base = list.find((x) => x.id === req.id) ?? rule()
        return { rule: { ...base, ...(req.enabled === undefined ? {} : { enabled: req.enabled }) } }
      },
      deleteRule: (req) => {
        calls.deleted.push(req.id)
        return {}
      },
      createRule: (req) => {
        calls.created.push(req)
        return { rule: rule({ id: R9, name: req.name }) }
      },
      dryRunRule: (req) => {
        calls.dryRuns.push({ id: req.id, limit: req.limit })
        return { dryRunResult: { evaluated: 200, matched: 17, failed: 0, samples: [] } }
      },
      dryRunDraft: (req) => {
        calls.drafts.push(req)
        return { dryRunResult: { evaluated: 0 } }
      },
      listRuns: () => ({ items: [run] }),
      getCatalog: () => catalog,
      ...over.pipelines,
    })
    r.service(ActionsService, {
      listDecisions: () => ({ items: decisions, total: decisions.length }),
      countDecisions: () => ({ total: decisions.filter((d) => d.author?.isMe).length }),
      approveDecision: (req) => {
        calls.approved.push(req.id)
        return { decision: { ...proposal(), status: DecisionStatus.APPROVED } }
      },
      rejectDecision: (req) => {
        calls.rejected.push({ id: req.id, note: req.note })
        return { decision: { ...proposal(), status: DecisionStatus.REJECTED } }
      },
    })
  })
  return { calls, transport }
}

// The refusal of a rule that does not type-check: the checker's words on the field it names.
function invalidRule(field: string, message: string): ConnectError {
  return new ConnectError('invalid_rule', Code.InvalidArgument, undefined, [
    {
      desc: ErrorDetailSchema,
      value: create(ErrorDetailSchema, { code: AppError.INVALID, reason: 'invalid_rule' }),
    },
    {
      desc: ViolationsSchema,
      value: create(ViolationsSchema, {
        violations: [
          create(ViolationSchema, {
            field: create(FieldPathSchema, {
              elements: field
                .split('.')
                .map((f) => create(FieldPathElementSchema, { fieldName: f })),
            }),
            ruleId: 'invalid_rule',
            message,
          }),
        ],
      }),
    },
  ])
}

describe('pluralForm', () => {
  it('counts in Russian plural forms', () => {
    expect([1, 2, 5, 21, 23, 571].map((n) => pluralForm('ru', n))).toEqual([
      'one',
      'few',
      'many',
      'one',
      'few',
      'one',
    ])
  })
})

describe('PipelinesPage', () => {
  it('lists rules by group with their switches and chips, and counts proposals waiting for me', async () => {
    const { transport } = backend({
      proposals: [proposal(), proposal({ id: P2, author: { isMe: false } })],
    })
    renderApp({ path: '/system/automation', transport })
    const list = await screen.findByTestId('rules-list')
    const rows = await within(list).findAllByTestId('rule-row')
    expect(rows).toHaveLength(3)
    expect(list).toHaveTextContent('Предложены агентом — проверьте')
    expect(list).toHaveTextContent('Системные')
    expect(rows[0]).toHaveTextContent('пробный прогон')
    expect(rows[0]).toHaveTextContent('email.classified · предложено агентом')
    expect(rows[0]).toHaveTextContent('только моё')
    expect(rows[1]).toHaveTextContent('партнёра')
    expect(rows[1]).toHaveTextContent('14 раз')
    expect(rows[2]).toHaveTextContent('5 раз')
    expect(rows[2]).toHaveTextContent('системное')
    const switches = within(list).getAllByRole('switch')
    expect(switches[0]).not.toBeChecked()
    expect(switches[2]).toBeChecked()
    // The partner's rule cannot be switched by me.
    expect(switches[1]).toBeDisabled()
    expect(
      within(list).getByRole('switch', { name: 'Включено: Amazon-чеки → метка lh/receipt' }),
    ).toBeEnabled()
    await waitFor(() =>
      expect(screen.getByTestId('pipelines-tab-proposals')).toHaveTextContent('1'),
    )
    expect(screen.getByRole('navigation', { name: 'Разделы автоматизации' })).toBeInTheDocument()
  })

  it('switches a rule on', async () => {
    const { calls, transport } = backend()
    const { user } = renderApp({ path: '/system/automation', transport })
    const list = await screen.findByTestId('rules-list')
    await user.click(
      await within(list).findByRole('switch', { name: 'Включено: Amazon-чеки → метка lh/receipt' }),
    )
    await waitFor(() =>
      expect(calls.updated).toEqual([expect.objectContaining({ id: R1, enabled: true })]),
    )
  })

  it('shows a rule as Когда / Если / Тогда, dry-runs it without changes and lists its runs', async () => {
    const { calls, transport } = backend()
    const { user } = renderApp({ path: `/system/automation?rule=${R1}`, transport })
    const detail = await screen.findByTestId('rule-detail')
    expect(detail).toHaveTextContent('Когда')
    expect(detail).toHaveTextContent('email.classified')
    expect(within(detail).getByTestId('rule-condition')).toHaveTextContent(
      'email.from endsWith "@amazon.de"',
    )
    const [step] = within(detail).getAllByTestId('rule-step')
    await waitFor(() => expect(step).toHaveTextContent('меняет внешний сервис · с подтверждением'))
    expect(step).toHaveTextContent('Ярлык в Gmail · lh/receipt')
    expect(detail).toHaveTextContent('Правило предложил агент')
    await user.click(within(detail).getByTestId('rule-dry-run'))
    expect(await within(detail).findByTestId('dry-run-result')).toHaveTextContent(
      'Сработало бы 17 раз из 200 · ничего не изменено',
    )
    expect(calls.dryRuns).toEqual([{ id: R1, limit: 200 }])
    // Recent runs of the rule with what became of the proposals.
    await user.click(within(detail).getByRole('tab', { name: /Запуски/ }))
    const runs = await within(detail).findByTestId('rule-runs')
    expect(await within(runs).findByTestId('run-row')).toHaveTextContent(
      'Создать задачу · выполнено',
    )
  })

  it('deletes a rule only after the dialog', async () => {
    const { calls, transport } = backend()
    const { user, router } = renderApp({ path: `/system/automation?rule=${R1}`, transport })
    const detail = await screen.findByTestId('rule-detail')
    const del = within(detail).getByRole('button', { name: 'Удалить' })
    await user.click(del)
    await cancelIn(user, 'Удалить правило «Amazon-чеки → метка lh/receipt»?')
    expect(calls.deleted).toEqual([])
    await user.click(del)
    await confirmIn(
      user,
      'Удалить правило «Amazon-чеки → метка lh/receipt»?',
      'Удалить',
      'Журнал его запусков тоже удалится.',
    )
    await waitFor(() => expect(calls.deleted).toEqual([R1]))
    await waitFor(() => expect(router.state.location.search).toBe(''))
  })

  it('offers only the switch for built-in rules', async () => {
    const { calls, transport } = backend()
    const { user } = renderApp({ path: `/system/automation?rule=${R2}`, transport })
    const detail = await screen.findByTestId('rule-detail')
    expect(detail).toHaveTextContent('Системное правило')
    const toggle = within(detail).getByRole('switch', { name: /Правило включено/ })
    expect(toggle).toBeChecked()
    expect(within(detail).queryByTestId('rule-edit')).not.toBeInTheDocument()
    expect(within(detail).queryByTestId('rule-delete')).not.toBeInTheDocument()
    await user.click(toggle)
    await waitFor(() =>
      expect(calls.updated).toEqual([expect.objectContaining({ id: R2, enabled: false })]),
    )
  })

  it('shows the partner’s shared rule only to look at', async () => {
    const { transport } = backend()
    renderApp({ path: `/system/automation?rule=${R3}`, transport })
    const partner = await screen.findByTestId('rule-detail')
    expect(partner).toHaveTextContent('Правило партнёра')
    expect(within(partner).queryByRole('switch')).not.toBeInTheDocument()
    expect(within(partner).queryByTestId('rule-edit')).not.toBeInTheDocument()
  })

  it('creates a rule and shows the server’s condition error on the condition field', async () => {
    let attempt = 0
    let posted: unknown = null
    const { transport } = backend({
      pipelines: {
        createRule: (req) => {
          posted = req
          attempt++
          if (attempt === 1) throw invalidRule('condition', '1:10: unknown field weight')
          return { rule: rule({ id: R9, name: req.name }) }
        },
        dryRunDraft: () => ({ dryRunResult: { evaluated: 0 } }),
      },
    })
    const { user, router } = renderApp({ path: '/system/automation', transport })
    await screen.findAllByTestId('rule-row')
    await user.click(screen.getByTestId('rule-new'))
    const editor = await screen.findByTestId('rule-editor')
    expect(editor).toHaveTextContent('Новое правило сохраняется выключенным')
    await user.type(within(editor).getByRole('textbox', { name: 'Название' }), 'Pickup')
    await user.click(within(editor).getByRole('button', { name: /Событие/ }))
    await user.click(
      await screen.findByRole('option', {
        name: 'Посылка: статус изменился (shipment.status_changed)',
      }),
    )
    await waitFor(() => expect(editor).toHaveTextContent('shipment.status: string'))
    const condition = within(editor).getByRole('textbox', { name: /Условие/ })
    await user.type(condition, 'shipment.weight > 1')
    const [step] = within(editor).getAllByTestId('editor-step')
    if (!step) throw new Error('no step')
    await user.click(within(step).getByRole('button', { name: /Действие/ }))
    await user.click(await screen.findByRole('option', { name: 'Создать задачу (task.create)' }))
    const params = within(step).getByRole('textbox', { name: 'Параметры (JSON)' })
    await user.clear(params)
    await user.type(params, '{{"title":"Забрать"}')
    await user.click(within(step).getByRole('checkbox', { name: 'Выполнять без подтверждения' }))
    await user.click(screen.getByTestId('rule-editor-save'))
    await waitFor(() => expect(condition).toHaveAccessibleDescription(/1:10: unknown field weight/))
    expect(condition).toBeInvalid()
    expect(posted).toEqual(
      expect.objectContaining({
        name: 'Pickup',
        triggerKind: 'shipment.status_changed',
        condition: 'shipment.weight > 1',
        steps: [
          expect.objectContaining({
            action: 'task.create',
            params: { title: 'Забрать' },
            auto: true,
          }),
        ],
        visibility: Visibility.PRIVATE,
        enabled: false,
      }),
    )
    await user.click(screen.getByTestId('rule-editor-save'))
    await waitFor(() =>
      expect(new URLSearchParams(router.state.location.search).get('rule')).toBe(R9),
    )
    expect(attempt).toBe(2)
  })

  it('sends the form as the request and rejects params that are not a JSON object', async () => {
    const { calls, transport } = backend()
    const { user } = renderApp({ path: '/system/automation?rule=new', transport })
    const editor = await screen.findByTestId('rule-editor')
    await user.type(within(editor).getByRole('textbox', { name: 'Название' }), 'Pickup')
    await user.click(within(editor).getByRole('button', { name: /Событие/ }))
    await user.click(
      await screen.findByRole('option', {
        name: 'Посылка: статус изменился (shipment.status_changed)',
      }),
    )
    const [step] = within(editor).getAllByTestId('editor-step')
    if (!step) throw new Error('no step')
    const params = within(step).getByRole('textbox', { name: 'Параметры (JSON)' })
    await user.clear(params)
    await user.type(params, '[[1]')
    await user.click(screen.getByTestId('editor-check'))
    await waitFor(() =>
      expect(params).toHaveAccessibleDescription(/Параметры должны быть JSON-объектом/),
    )
    expect(calls.drafts).toEqual([])

    await user.clear(params)
    await user.type(params, '{{"title":"Забрать"}')
    await user.click(screen.getByTestId('editor-check'))
    expect(await within(editor).findByTestId('dry-run-result')).toHaveTextContent(
      'Событий этого типа пока не было.',
    )
    expect(calls.drafts).toEqual([
      expect.objectContaining({
        limit: 200,
        rule: expect.objectContaining({
          name: 'Pickup',
          triggerKind: 'shipment.status_changed',
          condition: '',
          visibility: Visibility.PRIVATE,
          steps: [
            expect.objectContaining({ action: '', params: { title: 'Забрать' }, auto: false }),
          ],
        }),
      }),
    ])
  })

  it('edits a rule: the form starts from it and saves every field', async () => {
    const { calls, transport } = backend()
    const { user, router } = renderApp({ path: `/system/automation?rule=${R1}`, transport })
    const detail = await screen.findByTestId('rule-detail')
    await user.click(within(detail).getByTestId('rule-edit'))
    const editor = await screen.findByTestId('rule-editor')
    expect(editor).toHaveTextContent('Изменить правило')
    const name = within(editor).getByRole('textbox', { name: 'Название' })
    expect(name).toHaveValue('Amazon-чеки → метка lh/receipt')
    await user.clear(name)
    await user.type(name, 'Amazon')
    await user.click(screen.getByTestId('rule-editor-save'))
    await waitFor(() =>
      expect(calls.updated).toEqual([
        expect.objectContaining({
          id: R1,
          name: 'Amazon',
          triggerKind: 'email.classified',
          condition: 'email.from endsWith "@amazon.de"',
          visibility: Visibility.PRIVATE,
          steps: [
            expect.objectContaining({ action: 'gmail.label', params: { label: 'lh/receipt' } }),
          ],
        }),
      ]),
    )
    await waitFor(() => expect(router.state.location.search).toBe(`?rule=${R1}`))
  })

  it('approves a proposed action and rejects one with a reason', async () => {
    const { calls, transport } = backend({
      proposals: [proposal(), proposal({ id: P2, author: { isMe: true } })],
    })
    const { user } = renderApp({ path: '/system/automation/proposals', transport })
    const section = await screen.findByTestId('proposals')
    const cards = await within(section).findAllByRole('article')
    expect(cards).toHaveLength(2)
    expect(cards[0]).toHaveTextContent('Новое правило автоматизации')
    await user.click(within(cards[0] as HTMLElement).getByRole('button', { name: 'Принять' }))
    await waitFor(() => expect(calls.approved).toEqual([P1]))
    await user.click(within(cards[1] as HTMLElement).getByRole('button', { name: 'Отклонить…' }))
    const dialog = await screen.findByRole('dialog', { name: /Отклонить план/ })
    await user.type(within(dialog).getByRole('textbox'), 'не нужно')
    await user.click(within(dialog).getByRole('button', { name: 'Отклонить' }))
    await waitFor(() => expect(calls.rejected).toEqual([{ id: P2, note: 'не нужно' }]))
  })

  it('shows empty states', async () => {
    const { transport } = backend({ rules: [], proposals: [] })
    const { user } = renderApp({ path: '/system/automation/proposals', transport })
    expect(await screen.findByTestId('empty')).toHaveTextContent(
      'Нет действий, ждущих подтверждения.',
    )
    expect(screen.getByTestId('pipelines-tab-proposals')).not.toHaveTextContent(/\d/)
    await user.click(screen.getByTestId('pipelines-tab-rules'))
    await waitFor(() => expect(screen.getByTestId('empty')).toHaveTextContent('Правил пока нет'))
  })

  it('shows the run log by day and an error with retry', async () => {
    const { transport } = backend()
    const { user, router } = renderApp({ path: '/system/automation/runs', transport })
    const row = await screen.findByTestId('run-row')
    expect(row).toHaveTextContent('ок')
    expect(row).toHaveTextContent('Посылка в пункте выдачи → задача')
    expect(row).toHaveTextContent('Посылка: статус изменился')
    expect(row).toHaveTextContent('Создать задачу · выполнено')
    // A run opens its rule.
    await user.click(within(row).getByRole('button', { name: /Посылка в пункте выдачи/ }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/system/automation'))
    expect(new URLSearchParams(router.state.location.search).get('rule')).toBe(R2)

    const failing = backend({
      pipelines: {
        listRuns: () => {
          throw rpcError(AppError.INTERNAL, 'internal', { code: Code.Internal })
        },
      },
    })
    renderApp({ path: '/system/automation/runs', transport: failing.transport })
    expect(await screen.findByRole('alert')).toHaveTextContent('ошибка сервера')
    expect(screen.getByRole('button', { name: 'Повторить' })).toBeInTheDocument()
  })

  it('refetches rules when a pipeline event arrives', async () => {
    const { calls, transport } = backend()
    const { factory, instances } = fakeEventSourceFactory()
    renderApp({ path: '/system/automation', transport, createEventSource: factory })
    await screen.findAllByTestId('rule-row')
    const before = calls.listRules
    act(() => {
      instances[0]?.open()
      instances[0]?.emit(
        'notice',
        { kind: 'pipeline.rule_changed', subject_kind: 'pipeline_rule' },
        '1',
      )
    })
    await waitFor(() => expect(calls.listRules).toBeGreaterThan(before))
  })

  it('keeps the old addresses', async () => {
    const { transport } = backend()
    const { router } = renderApp({ path: '/pipelines/runs', transport })
    await screen.findByTestId('run-row')
    expect(router.state.location.pathname).toBe('/system/automation/runs')
  })

  it('speaks English', async () => {
    const { transport } = backend()
    renderApp({ path: '/system/automation', transport, locale: 'en' })
    const rows = await screen.findAllByTestId('rule-row')
    expect(rows[0]).toHaveTextContent('trial run')
    expect(screen.getByTestId('pipelines-tab-runs')).toHaveTextContent('Run log')
    expect(screen.getByTestId('page-title')).toHaveTextContent('Automation')
  })
})
