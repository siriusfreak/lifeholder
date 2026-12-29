import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { Mode, Risk, Surface } from '../../gen/lifeholder/agent/v1/options_pb.ts'
import {
  type AcceptInstructionRequest,
  AgentInstructionService,
  AgentScheduleService,
  type CreateInstructionRequest,
  type CreateScheduleRequest,
  type RejectInstructionRequest,
  type RevertInstructionRequest,
  ScheduleRunStatus,
} from '../../gen/lifeholder/agent/v1/schedules_pb.ts'
import {
  AgentCallService,
  AgentPolicyService,
  CallStatus,
} from '../../gen/lifeholder/agent/v1/system_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { TokenService } from '../../gen/lifeholder/mcp/v1/mcp_pb.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport } from '../../test/transport.ts'

setupMswServer()

const now = timestampFromDate(new Date('2026-11-28T06:00:00Z'))
const SCHED = 'd0000000-0000-4000-8000-000000000001'
const RUN = 'e0000000-0000-4000-8000-000000000001'
const PLAN = 'a0000000-0000-4000-8000-000000000001'
const CONV = 'b0000000-0000-4000-8000-000000000001'
const INS = 'f0000000-0000-4000-8000-000000000003'

const schedule = {
  id: SCHED,
  name: 'Разобрать входящие',
  prompt: 'Разбери входящие и спланируй категории.',
  rrule: 'FREQ=DAILY;BYHOUR=7;BYMINUTE=0',
  tz: 'Europe/Berlin',
  tokenBudget: 40000,
  maxSteps: 25,
  maxPlans: 20,
  nextRunAt: now,
  lastRun: {
    id: RUN,
    scheduleId: SCHED,
    status: ScheduleRunStatus.WAITING,
    plans: 1,
    planIds: [PLAN],
    startedAt: now,
  },
}

describe('«Система → Агенты → Расписания»', () => {
  it('lists the schedules, shows a run with its plan and creates a weekly one', async () => {
    const created: CreateScheduleRequest[] = []
    const transport = createTestTransport((r) =>
      r.service(AgentScheduleService, {
        listSchedules: () => ({ items: [schedule] }),
        listScheduleRuns: () => ({
          items: [{ ...schedule.lastRun, conversationId: CONV, steps: 18, tokens: 31000 }],
          page: { totalSize: 1 },
        }),
        createSchedule: (req) => {
          created.push(req)
          return { schedule: { ...schedule, id: 'x', name: req.schedule?.name ?? '' } }
        },
      }),
    )
    const { user } = renderApp({ path: '/system/agents/schedules', transport })
    const row = await screen.findByTestId('agents-schedule')
    expect(row).toHaveTextContent('Разобрать входящие')
    expect(row).toHaveTextContent('каждый день 07:00')
    expect(row).toHaveTextContent('ждёт вас')
    await user.click(within(row).getByText('Разобрать входящие'))
    const history = await screen.findByTestId('agents-schedule-history')
    const run = await within(history).findByTestId('agents-schedule-run')
    expect(run).toHaveTextContent('шагов 18')
    expect(within(run).getByTestId('agents-run-plan')).toHaveAttribute('href', `/decide/${PLAN}`)

    await user.click(screen.getByTestId('agents-schedule-new'))
    const form = await screen.findByTestId('agents-schedule-form')
    await user.type(within(form).getByLabelText(/Название/), 'Подписки')
    await user.type(within(form).getByLabelText(/Что сделать/), 'Найди подорожания.')
    await user.click(within(form).getByRole('radio', { name: 'По дням недели' }))
    await user.click(within(form).getByRole('checkbox', { name: 'ср' }))
    await user.click(screen.getByTestId('agents-schedule-form-save'))
    await waitFor(() => expect(created).toHaveLength(1))
    expect(created[0]?.schedule).toMatchObject({
      name: 'Подписки',
      prompt: 'Найди подорожания.',
      rrule: 'FREQ=WEEKLY;BYDAY=MO,WE;BYHOUR=7;BYMINUTE=0',
      tz: 'Europe/Berlin',
      allowMail: false,
    })
  })
})

describe('«Система → Агенты → Инструкции»', () => {
  it('lists, adds a shared one and reverts to an earlier version', async () => {
    const created: CreateInstructionRequest[] = []
    const reverted: RevertInstructionRequest[] = []
    const ins = {
      id: INS,
      no: 3,
      text: 'Кофе и выпечка в Bäckerei — Lebensmittel, не Essen gehen.',
      visibility: Visibility.HOUSEHOLD,
      active: true,
      version: 2,
      mine: true,
      ownerName: 'Анна',
      editedByName: 'Анна',
      editedByMe: true,
      uses: 14,
      updatedAt: now,
    }
    const transport = createTestTransport((r) =>
      r.service(AgentInstructionService, {
        listInstructions: () => ({ items: [ins] }),
        getInstruction: () => ({
          instruction: ins,
          versions: [
            { version: 2, text: ins.text, active: true, byName: 'Анна', byMe: true, at: now },
            {
              version: 1,
              text: 'Bäckerei — Lebensmittel.',
              active: true,
              byName: 'Анна',
              byMe: true,
              at: now,
            },
          ],
          uses: [
            {
              version: 2,
              runId: RUN,
              conversationId: CONV,
              scheduleName: 'Закрыть октябрь',
              at: now,
            },
          ],
        }),
        createInstruction: (req) => {
          created.push(req)
          return { instruction: { ...ins, id: 'n', no: 4, text: req.text, version: 1 } }
        },
        revertInstruction: (req) => {
          reverted.push(req)
          return { instruction: { ...ins, version: 3 } }
        },
      }),
    )
    const { user } = renderApp({ path: '/system/agents/instructions', transport })
    const row = await screen.findByTestId('agents-instruction')
    expect(row).toHaveTextContent('№3')
    expect(row).toHaveTextContent('общая')
    expect(row).toHaveTextContent('14 раз')
    await user.click(within(row).getByText(/Кофе и выпечка/))
    const form = await screen.findByTestId('agents-instruction-form')
    expect(await within(form).findByTestId('agents-instruction-uses')).toHaveTextContent(
      'Закрыть октябрь',
    )
    await user.click(within(form).getByTestId('agents-instruction-revert'))
    await waitFor(() =>
      expect(reverted).toEqual([expect.objectContaining({ id: INS, version: 1 })]),
    )
    await user.click(within(form).getByRole('button', { name: /Отменить|Закрыть/ }))

    await user.click(screen.getByTestId('agents-instruction-new'))
    const add = await screen.findByTestId('agents-instruction-form')
    await user.type(within(add).getByLabelText(/Текст/), 'Lidl — Lebensmittel.')
    await user.click(within(add).getByRole('radio', { name: 'общая' }))
    await user.click(screen.getByTestId('agents-instruction-form-save'))
    await waitFor(() => expect(created).toHaveLength(1))
    expect(created[0]).toMatchObject({
      text: 'Lidl — Lebensmittel.',
      visibility: Visibility.HOUSEHOLD,
      active: true,
    })
  })
})

describe('«Инструкции»: a change by the spouse', () => {
  it('waits as «Изменено супругом(ой)» with the diff until it is accepted or rejected', async () => {
    const accepted: AcceptInstructionRequest[] = []
    const rejected: RejectInstructionRequest[] = []
    const ins = {
      id: INS,
      no: 3,
      text: 'Bäckerei — Essen gehen.',
      visibility: Visibility.HOUSEHOLD,
      active: true,
      version: 2,
      mine: true,
      ownerName: 'Анна',
      editedByName: 'Борис',
      editedByMe: false,
      uses: 0,
      updatedAt: now,
      acceptedVersion: 1,
      acceptedText: 'Bäckerei — Lebensmittel.',
      acceptedActive: true,
      pending: true,
    }
    const transport = createTestTransport((r) =>
      r.service(AgentInstructionService, {
        listInstructions: () => ({ items: [ins] }),
        getInstruction: () => ({ instruction: ins, versions: [], uses: [] }),
        acceptInstruction: (req) => {
          accepted.push(req)
          return { instruction: { ...ins, pending: false, acceptedVersion: 2 } }
        },
        rejectInstruction: (req) => {
          rejected.push(req)
          return { instruction: { ...ins, pending: false } }
        },
      }),
    )
    const { user } = renderApp({ path: '/system/agents/instructions', transport })
    const row = await screen.findByTestId('agents-instruction')
    expect(row).toHaveTextContent('Изменено супругом(ой)')
    await user.click(within(row).getByText(/Essen gehen/))
    const pending = await screen.findByTestId('agents-instruction-pending')
    expect(pending).toHaveTextContent('Изменено супругом(ой) — принять / отклонить')
    expect(pending).toHaveTextContent('Ваши агенты следуют v1')
    const diff = within(pending).getByTestId('agents-instruction-diff')
    expect(diff.querySelector('del')).toHaveTextContent('Lebensmittel.')
    expect(diff.querySelector('ins')).toHaveTextContent('Essen gehen.')
    await user.click(within(pending).getByTestId('agents-instruction-reject'))
    await waitFor(() =>
      expect(rejected).toEqual([expect.objectContaining({ id: INS, version: 2 })]),
    )
    await user.click(within(pending).getByTestId('agents-instruction-accept'))
    await waitFor(() =>
      expect(accepted).toEqual([expect.objectContaining({ id: INS, version: 2 })]),
    )
  })
})

describe('journal and autonomy details', () => {
  it('shows an apply that left plans to the app as «нужно одобрение»', async () => {
    const transport = createTestTransport((r) => {
      r.service(TokenService, {
        listMcpTokens: () => ({
          items: [],
          path: '/mcp',
          tools: [],
          mailTools: [],
          writeTools: [],
        }),
      })
      r.service(AgentCallService, {
        listAgentCalls: () => ({
          items: [
            {
              id: 'c1',
              surface: Surface.MCP,
              tool: 'apply_changes',
              risk: Risk.C1,
              status: CallStatus.NEEDS_APPROVAL,
              clientLabel: 'Claude Code',
              masked: { iban: 2 },
              at: now,
            },
          ],
          page: { totalSize: 1 },
        }),
      })
    })
    renderApp({ path: '/system/agents/calls', transport })
    const row = await screen.findByTestId('agents-call')
    expect(row).toHaveTextContent('нужно одобрение')
    expect(row).not.toHaveTextContent('готово')
  })

  it('lists the kinds on a phone and opens one in a sheet', async () => {
    const transport = createTestTransport((r) => {
      r.service(TokenService, {
        listMcpTokens: () => ({
          items: [],
          path: '/mcp',
          tools: [],
          mailTools: [],
          writeTools: [],
        }),
      })
      r.service(AgentPolicyService, {
        getAutonomy: () => ({
          kinds: [
            {
              actionKind: 'tasks.update',
              risk: Risk.C1,
              applicable: true,
              surfaces: [
                { surface: Surface.MCP, ceiling: Mode.AGENT_APPLY, effective: Mode.AGENT_APPLY },
                { surface: Surface.CHAT, ceiling: Mode.HUMAN_IN_APP, effective: Mode.HUMAN_IN_APP },
              ],
            },
            {
              actionKind: 'finance.merchant_rule',
              risk: Risk.C3,
              surfaces: [
                { surface: Surface.MCP, ceiling: Mode.HUMAN_IN_APP, effective: Mode.HUMAN_IN_APP },
                { surface: Surface.CHAT, ceiling: Mode.HUMAN_IN_APP, effective: Mode.HUMAN_IN_APP },
              ],
            },
          ],
          policies: [],
          changes: [],
        }),
      })
    })
    const { user } = renderApp({ path: '/system/agents/autonomy', transport })
    const list = await screen.findByTestId('agents-autonomy-phone')
    const groups = within(list).getAllByRole('region')
    expect(groups.map((g) => g.getAttribute('aria-label'))).toEqual([
      'Своя запись',
      'Общее, структурное, внешнее',
    ])
    const kind = within(list).getAllByTestId('agents-phone-kind')[0]
    if (!kind) throw new Error('no kind')
    expect(kind).toHaveTextContent('Claude: По согласию · Помощник: В приложении')
    await user.click(kind)
    const sheet = await screen.findByTestId('agents-kind-sheet')
    expect(within(sheet).getAllByTestId('agents-mode')).toHaveLength(2)
  })
})
