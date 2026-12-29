import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import {
  ActionsService,
  Consent,
  type Decision,
  DecisionSchema,
  DecisionStatus,
  type ListDecisionsRequest,
  Origin,
  RiskClass,
  Surface,
} from '../../gen/lifeholder/actions/v1/actions_pb.ts'
import { HomeService, Surface as HomeSurface } from '../../gen/lifeholder/home/v1/home_pb.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport } from '../../test/transport.ts'

setupMswServer()

type Init = MessageInitShape<typeof DecisionSchema>
// Overrides of a fixture's fields (plain objects for nested messages).
type Over = Record<string, unknown>

const now = timestampFromDate(new Date())

function decided(over: Over): Decision {
  return create(DecisionSchema, {
    kind: 'finance.set_category',
    status: DecisionStatus.EXECUTED,
    author: { isMe: true, surface: Surface.MCP, clientLabel: 'Ноутбук' },
    diff: [{ entity: 'transaction', id: 't1', label: 'REWE', field: 'Категория', after: 'Еда' }],
    diffRecords: 1,
    riskClass: RiskClass.C1,
    consent: Consent.CONVERSATION,
    decidedByMe: true,
    createdAt: now,
    executedAt: now,
    ...over,
  } as Init)
}

const byAgent = decided({
  id: 'a0000000-0000-4000-8000-000000000001',
  origin: Origin.MCP,
  provenance: { readUntrusted: true, sources: ['mail'] },
  can: { revert: true },
})
const byRule = decided({
  id: 'a0000000-0000-4000-8000-000000000002',
  kind: 'pipeline.create_rule',
  origin: Origin.RULE,
  author: { isMe: true, surface: Surface.RULE },
})

describe('«Помощник → Журнал»', () => {
  it('filters by who acted and reverts a change with the report of what it set back', async () => {
    const requests: ListDecisionsRequest[] = []
    const reverted: string[] = []
    const transport = createTestTransport((r) =>
      r.service(ActionsService, {
        listDecisions: (req) => {
          requests.push(req)
          const origins = req.origins
          const items = [byAgent, byRule].filter(
            (d) => origins.length === 0 || origins.includes(d.origin),
          )
          return { items }
        },
        revertDecision: ({ id }) => {
          reverted.push(id)
          return {
            report: { reverted: 1, skipped: [{ ref: 'transaction:t2', reason: 'changed_since' }] },
          }
        },
      }),
    )
    const { user } = renderApp({ path: '/assistant/journal', transport })
    const today = await screen.findByRole('region', { name: 'Сегодня' })
    expect(within(today).getByText('Категория транзакций · записей: 1')).toBeInTheDocument()
    expect(within(today).getByText('Новое правило автоматизации')).toBeInTheDocument()
    expect(today).toHaveTextContent('утверждено вами · в разговоре')
    expect(today).toHaveTextContent('основание: письмо')

    await user.click(screen.getByRole('radio', { name: 'Правило' }))
    await waitFor(() => expect(screen.queryByText('Категория транзакций · записей: 1')).toBeNull())
    expect(requests.at(-1)?.origins).toEqual([Origin.RULE])
    await user.click(screen.getByRole('radio', { name: 'Агент' }))
    const row = (await screen.findByText('Категория транзакций · записей: 1')).closest('li')
    if (!row) throw new Error('no row')
    expect(requests.at(-1)?.origins).toEqual([
      Origin.CHAT,
      Origin.AGENT,
      Origin.MCP,
      Origin.SCHEDULE,
    ])

    await user.click(within(row).getByRole('button', { name: 'Откатить' }))
    const dialog = await screen.findByRole('dialog', { name: 'Откатить изменение?' })
    await user.click(within(dialog).getByRole('button', { name: 'Откатить' }))
    await waitFor(() => expect(reverted).toEqual([byAgent.id]))
    const report = await screen.findByRole('dialog', { name: 'Откат выполнен' })
    expect(report).toHaveTextContent('Возвращено: 1')
    expect(report).toHaveTextContent('Пропущено: 1')
  })
})

describe('«Помощник → Поручения»', () => {
  it('lists the week’s sessions and sends «Решить» to Home filtered by the session', async () => {
    const transport = createTestTransport((r) =>
      r.service(HomeService, {
        listSessions: () => ({
          items: [
            {
              sessionId: 's0000000-0000-4000-8000-000000000001',
              surface: HomeSurface.SCHEDULE,
              clientLabel: 'Закрыть месяц',
              state: 'waiting_for_human',
              plans: 4,
              waiting: 2,
              applied: 1,
              startedAt: now,
              lastActivityAt: now,
            },
          ],
        }),
      }),
    )
    renderApp({ path: '/assistant/sessions', transport })
    expect(await screen.findByText('Расписание · Закрыть месяц')).toBeInTheDocument()
    // The hub's tabs: Чат · Поручения · Журнал.
    const tabs = within(screen.getByTestId('hub-tabs'))
      .getAllByRole('link')
      .map((l) => l.textContent?.replace(/[^\p{L}]/gu, ''))
    expect(tabs).toEqual(['Чат', 'Поручения', 'Журнал'])
    expect(screen.getByRole('link', { name: 'Решить' })).toHaveAttribute(
      'href',
      '/?session=s0000000-0000-4000-8000-000000000001',
    )
  })
})
