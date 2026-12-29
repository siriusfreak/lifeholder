import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import {
  ActionsService,
  Surface as ActionsSurface,
  DecisionSchema,
  DecisionStatus,
  Origin,
  RiskClass,
} from '../../gen/lifeholder/actions/v1/actions_pb.ts'
import { Mode, Risk, Surface } from '../../gen/lifeholder/agent/v1/options_pb.ts'
import {
  AgentCallService,
  type AgentPolicySchema,
  AgentPolicyService,
  CallStatus,
  type KindAutonomySchema,
  type SetAgentPolicyRequest,
} from '../../gen/lifeholder/agent/v1/system_pb.ts'
import {
  McpTokenKind,
  McpTokenMode,
  TokenService,
  type UpdateMcpTokenRequest,
} from '../../gen/lifeholder/mcp/v1/mcp_pb.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport } from '../../test/transport.ts'

setupMswServer()

const now = timestampFromDate(new Date('2026-12-02T08:12:00Z'))
const TOKEN = '00000000-0000-4000-8000-0000000000aa'
const PLAN = 'a0000000-0000-4000-8000-000000000001'
const CALL = 'c0000000-0000-4000-8000-000000000001'

type Kind = MessageInitShape<typeof KindAutonomySchema>
type Pol = MessageInitShape<typeof AgentPolicySchema>

const surfaces = (mcp: Mode, ceiling: Mode, chat = Mode.HUMAN_IN_APP) => [
  { surface: Surface.MCP, ceiling, effective: mcp },
  { surface: Surface.CHAT, ceiling: Mode.HUMAN_IN_APP, effective: chat },
]

const KINDS: Kind[] = [
  {
    actionKind: 'tasks.update',
    risk: Risk.C1,
    defaultMode: Mode.AGENT_APPLY,
    applicable: true,
    surfaces: surfaces(Mode.AGENT_APPLY, Mode.AGENT_APPLY),
  },
  {
    actionKind: 'finance.merchant_rule',
    risk: Risk.C3,
    defaultMode: Mode.HUMAN_IN_APP,
    surfaces: surfaces(Mode.HUMAN_IN_APP, Mode.HUMAN_IN_APP),
  },
  {
    actionKind: 'gmail.label',
    risk: Risk.X,
    defaultMode: Mode.HUMAN_IN_APP,
    mail: true,
    surfaces: surfaces(Mode.HUMAN_IN_APP, Mode.HUMAN_IN_APP),
  },
]

const tokenService = (updates: UpdateMcpTokenRequest[] = []) =>
  ({
    listMcpTokens: () => ({
      items: [
        {
          id: TOKEN,
          kind: McpTokenKind.PERSONAL,
          name: 'Ноутбук Анны',
          hint: 'abcd',
          allowWrite: true,
          scopes: ['records:read', 'records:plan', 'records:apply', 'jobs:run'],
          mask: ['iban'],
          mode: McpTokenMode.INTERACTIVE,
          createdAt: now,
        },
      ],
      path: '/mcp',
      tools: [],
      mailTools: [],
      writeTools: [],
    }),
    updateMcpToken: (req: UpdateMcpTokenRequest) => {
      updates.push(req)
      return {
        mcpToken: {
          id: req.id,
          name: 'Ноутбук Анны',
          scopes: req.scopes,
          mode: req.mode ?? McpTokenMode.UNSPECIFIED,
        },
      }
    },
  }) as const

describe('«Система → Агенты → Автономия»', () => {
  it('shows the matrix by class and sets, forbids and resets a kind per surface', async () => {
    const sets: SetAgentPolicyRequest[] = []
    let policies: Pol[] = []
    const transport = createTestTransport((r) => {
      r.service(TokenService, tokenService())
      r.service(AgentPolicyService, {
        getAutonomy: (req) => {
          const tasks: Kind = {
            actionKind: 'tasks.update',
            risk: Risk.C1,
            defaultMode: Mode.AGENT_APPLY,
            applicable: true,
            surfaces: surfaces(Mode.HUMAN_IN_APP, Mode.AGENT_APPLY),
          }
          const kinds = req.tokenId ? [tasks, ...KINDS.slice(1)] : KINDS
          return {
            kinds,
            policies,
            changes: [
              {
                id: 'p1',
                actionKind: 'tasks.update',
                surface: Surface.MCP,
                before: Mode.UNSPECIFIED,
                after: Mode.HUMAN_IN_APP,
                at: now,
              },
            ],
          }
        },
        setAgentPolicy: (req) => {
          sets.push(req)
          policies =
            req.mode === Mode.UNSPECIFIED
              ? []
              : [
                  {
                    id: 'x',
                    actionKind: req.actionKind,
                    surface: req.surface,
                    mode: req.mode ?? McpTokenMode.UNSPECIFIED,
                  },
                ]
          return {}
        },
      })
    })
    const { user } = renderApp({ path: '/system/agents/autonomy', transport })
    const matrix = await screen.findByRole('table', { name: 'Автономия агентов' })
    const row = within(matrix)
      .getAllByTestId('agents-kind')
      .find((x) => x.dataset.kind === 'tasks.update')
    if (!row) throw new Error('no tasks.update row')
    expect(row).toHaveTextContent('Отложить или закрыть задачу')
    expect(row.querySelector('[data-surface="mcp"]')).toHaveAttribute(
      'data-effective',
      'AGENT_APPLY',
    )
    // A C3 kind offers no «По согласию»; mail is marked.
    const mail = within(matrix)
      .getAllByTestId('agents-kind')
      .find((x) => x.dataset.kind === 'gmail.label')
    expect(mail).toHaveTextContent('почта')
    expect(screen.getByTestId('agents-can')).toHaveTextContent(
      'После вашего «да» в разговоре Claude применяет: Отложить или закрыть задачу.',
    )
    expect(screen.getByTestId('agents-policy-changes')).toHaveTextContent(
      'по умолчанию → В приложении',
    )

    await user.click(
      within(row).getByRole('button', { name: /Отложить или закрыть задачу: Claude/ }),
    )
    await user.click(await screen.findByRole('option', { name: 'Запрещено' }))
    await waitFor(() => expect(sets).toHaveLength(1))
    expect(sets[0]).toMatchObject({
      actionKind: 'tasks.update',
      surface: Surface.MCP,
      mode: Mode.FORBIDDEN,
    })
    await user.click(
      within(row).getByRole('button', { name: /Отложить или закрыть задачу: Claude/ }),
    )
    await user.click(await screen.findByRole('option', { name: 'По умолчанию' }))
    await waitFor(() => expect(sets.at(-1)?.mode).toBe(Mode.UNSPECIFIED))

    // For one token: the autonomous rights show in the effective level.
    await user.click(screen.getByRole('radio', { name: 'Ноутбук Анны' }))
    await waitFor(() =>
      expect(
        screen
          .getAllByTestId('agents-kind')
          .find((x) => x.dataset.kind === 'tasks.update')
          ?.querySelector('[data-surface="mcp"]'),
      ).toHaveAttribute('data-effective', 'HUMAN_IN_APP'),
    )
  })
})

describe('«Система → Агенты → Журнал вызовов»', () => {
  it('lists calls, filters them and opens one with its arguments and plans', async () => {
    const asked: unknown[] = []
    const transport = createTestTransport((r) => {
      r.service(TokenService, tokenService())
      r.service(AgentCallService, {
        listAgentCalls: (req) => {
          asked.push({ surface: req.surface, status: req.status })
          return {
            items: [
              {
                id: CALL,
                surface: Surface.MCP,
                tokenId: TOKEN,
                clientLabel: 'Ноутбук Анны',
                tool: 'apply_changes',
                risk: Risk.C1,
                args: { proposal_ids: [PLAN], note: '‹text, 12 chars›' },
                status: CallStatus.ERROR,
                errorCode: 'needs_approval',
                durationMs: 42,
                planIds: [PLAN],
                resultBytes: 310,
                at: now,
              },
            ],
            page: { totalSize: 1 },
          }
        },
      })
      r.service(ActionsService, {
        getDecision: () => ({
          decision: create(DecisionSchema, {
            id: PLAN,
            kind: 'tasks.update',
            status: DecisionStatus.PROPOSED,
            origin: Origin.MCP,
            riskClass: RiskClass.C2,
            author: { isMe: true, surface: ActionsSurface.MCP, clientLabel: 'Ноутбук Анны' },
            diff: [],
            diffRecords: 2,
            createdAt: now,
          }),
        }),
      })
    })
    const { user } = renderApp({ path: '/system/agents/calls', transport })
    const list = await screen.findByTestId('agents-calls')
    const row = await within(list).findByTestId('agents-call')
    expect(row).toHaveTextContent('apply_changes')
    expect(row).toHaveTextContent('нужно ваше решение в приложении')
    expect(row).not.toHaveTextContent('needs_approval')
    await user.click(screen.getByRole('radio', { name: 'Ошибки' }))
    await waitFor(() =>
      expect(asked.at(-1)).toEqual({ surface: undefined, status: CallStatus.ERROR }),
    )

    const again = await within(await screen.findByTestId('agents-calls')).findByTestId(
      'agents-call',
    )
    await user.click(within(again).getByRole('button', { name: /apply_changes/ }))
    const drawer = await screen.findByTestId('agents-call-drawer')
    expect(within(drawer).getByTestId('agents-call-args')).toHaveTextContent('‹text, 12 chars›')
    expect(drawer).toHaveTextContent('42 мс')
    await user.click(within(drawer).getByRole('tab', { name: /Планы и изменения/ }))
    const plan = await within(drawer).findByTestId('agents-call-plan')
    expect(within(plan).getByRole('link', { name: 'Открыть решение' })).toHaveAttribute(
      'href',
      `/decide/${PLAN}`,
    )
  })
})

describe('call and run error codes', () => {
  it('are all in words, in both languages, and an unknown one is not shown bare', async () => {
    const { CALL_CODES, codeText, systemMessages } = await import('./systemI18n.ts')
    for (const locale of ['ru', 'en'] as const) {
      const dict = systemMessages[locale] as Record<string, string>
      const t = (k: string, v?: Record<string, string | number>) =>
        (dict[k] ?? k).replace(/\{(\w+)\}/g, (_, n) => String(v?.[n] ?? ''))
      for (const code of CALL_CODES) {
        const text = codeText(t, code)
        expect(dict[`code.${code}`], `${locale} ${code}`).toBeTruthy()
        expect(text).not.toContain('_')
      }
      expect(codeText(t, 'brand_new')).toMatch(/\(brand_new\)$/)
    }
  })

  it('never renders a raw code in the journal list', async () => {
    const codes = ['failed', 'forbidden_scope', 'rate_limited', 'budget_exceeded', 'stale_plan']
    const transport = createTestTransport((r) => {
      r.service(TokenService, tokenService())
      r.service(AgentCallService, {
        listAgentCalls: () => ({
          items: codes.map((code, i) => ({
            id: `c0000000-0000-4000-8000-00000000000${i}`,
            surface: Surface.MCP,
            tool: 'plan_task_update',
            risk: Risk.P,
            status: CallStatus.ERROR,
            errorCode: code,
            at: now,
          })),
          page: { totalSize: codes.length },
        }),
      })
    })
    renderApp({ path: '/system/agents/calls', transport })
    const list = await screen.findByTestId('agents-calls')
    await waitFor(() =>
      expect(within(list).getAllByTestId('agents-call')).toHaveLength(codes.length),
    )
    for (const code of codes) expect(list).not.toHaveTextContent(code)
    expect(list).toHaveTextContent('нет права у токена')
    expect(list).toHaveTextContent('слишком часто, лимит вызовов')
  })
})

describe('«Система → Агенты → Подключения»', () => {
  it('shows a token’s scopes and mode and changes them in its drawer', async () => {
    const updates: UpdateMcpTokenRequest[] = []
    const transport = createTestTransport((r) => {
      r.service(TokenService, tokenService(updates))
      r.service(AgentCallService, {
        listAgentCalls: () => ({
          items: [
            {
              id: CALL,
              surface: Surface.MCP,
              tokenId: TOKEN,
              clientLabel: 'Ноутбук Анны',
              tool: 'query_transactions',
              risk: Risk.R,
              status: CallStatus.OK,
              at: now,
            },
          ],
          page: { totalSize: 7 },
        }),
      })
    })
    const { user } = renderApp({ path: '/system/agents', transport })
    const tok = await screen.findByTestId('settings-mcp-token')
    expect(within(tok).getByTestId('settings-mcp-access')).toHaveTextContent('интерактивный')
    expect(within(tok).getByTestId('settings-mcp-access')).toHaveTextContent('records:apply')
    expect(await within(tok).findByTestId('settings-mcp-last-call')).toHaveTextContent(
      'query_transactions',
    )
    expect(await screen.findByTestId('agents-recent-calls')).toHaveTextContent('query_transactions')
    const tabs = within(screen.getByRole('navigation', { name: 'Разделы агентов' }))
      .getAllByRole('link')
      .map((l) => l.textContent)
    expect(tabs).toEqual([
      'Автономия',
      'Подключения',
      'Инструкции',
      'Расписания',
      'Журнал вызовов',
      'Что видели модели',
    ])

    await user.click(within(tok).getByTestId('settings-mcp-edit'))
    const form = await screen.findByTestId('settings-mcp-access-form')
    await user.click(within(form).getByRole('radio', { name: 'Автономный' }))
    await user.click(within(form).getByTestId('settings-mcp-scope-records-plan'))
    await user.click(within(form).getByTestId('settings-mcp-mask-member_name'))
    await user.click(screen.getByTestId('settings-mcp-access-form-save'))
    await waitFor(() => expect(updates).toHaveLength(1))
    // Without «Готовить планы» applying goes too: a token applies only its own plans.
    expect(updates[0]).toMatchObject({
      id: TOKEN,
      mode: McpTokenMode.AUTONOMOUS,
      scopes: ['records:read', 'jobs:run'],
      masking: { classes: ['iban', 'member_name'] },
    })
  })
})

describe('/decide/:id', () => {
  it('opens the one decision with its card, and says so when it is not there', async () => {
    const transport = createTestTransport((r) =>
      r.service(ActionsService, {
        getDecision: ({ id }) => {
          if (id !== PLAN) throw new Error('not found')
          return {
            decision: create(DecisionSchema, {
              id: PLAN,
              kind: 'tasks.update',
              status: DecisionStatus.PROPOSED,
              origin: Origin.MCP,
              riskClass: RiskClass.C2,
              summary: 'the agent’s words',
              author: { isMe: true, surface: ActionsSurface.MCP, clientLabel: 'Ноутбук Анны' },
              diff: [{ entity: 'task', id: 't1', label: 'Müll', field: 'status', after: 'done' }],
              diffRecords: 1,
              can: { approve: true, reject: true },
              createdAt: now,
            }),
          }
        },
      }),
    )
    renderApp({ path: `/decide/${PLAN}`, transport })
    const page = await screen.findByTestId('decide-page')
    expect(await within(page).findByText('Müll')).toBeInTheDocument()
    expect(within(page).getByRole('button', { name: 'Принять' })).toBeEnabled()
    expect(within(page).getByRole('link', { name: 'Все решения' })).toHaveAttribute('href', '/')
  })

  it('shows a rule an MCP client proposed: who proposed it and the rule itself', async () => {
    const transport = createTestTransport((r) =>
      r.service(ActionsService, {
        getDecision: () => ({
          decision: create(DecisionSchema, {
            id: PLAN,
            kind: 'pipeline.create_rule',
            status: DecisionStatus.PROPOSED,
            origin: Origin.MCP,
            riskClass: RiskClass.C3,
            author: { isMe: true, surface: ActionsSurface.MCP, clientLabel: 'Ноутбук Анны' },
            diff: [
              {
                entity: 'rule',
                label: 'Amazon → label',
                field: 'name',
                after: 'Amazon → label',
                freeText: true,
              },
              {
                entity: 'rule',
                label: 'Amazon → label',
                field: 'trigger',
                after: 'shipment.status_changed',
              },
              {
                entity: 'rule',
                label: 'Amazon → label',
                field: 'step_1',
                after: 'task.create {"title":"x"}',
                freeText: true,
              },
            ],
            diffRecords: 1,
            can: { approve: true, reject: true },
            createdAt: now,
          }),
        }),
      }),
    )
    renderApp({ path: `/decide/${PLAN}`, transport })
    const page = await screen.findByTestId('decide-page')
    expect(await within(page).findByText('Новое правило автоматизации')).toBeInTheDocument()
    expect(page).toHaveTextContent('Ноутбук Анны')
    expect(page).not.toHaveTextContent('Помощник · чат')
    expect(page).toHaveTextContent('Когда (событие)')
    expect(page).toHaveTextContent('shipment.status_changed')
    expect(page).toHaveTextContent('Шаг 1')
    expect(page).not.toHaveTextContent('Сервер не построил изменения')
  })

  it('refuses an id that is not a plan id without asking the server', async () => {
    renderApp({ path: '/decide/not-an-id', transport: createTestTransport() })
    expect(await screen.findByTestId('decide-gone')).toBeInTheDocument()
  })
})
