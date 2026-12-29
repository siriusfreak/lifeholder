import { screen, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { fromRest } from '../../api/restShape.ts'
import {
  ActorKind,
  GetHistoryRunResponseSchema,
  HistoryService,
  RunSummarySchema,
} from '../../gen/lifeholder/history/v1/history_pb.ts'
import { setupMswServer, testMe } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport } from '../../test/transport.ts'

setupMswServer()

const RUN = '44444444-4444-4444-8444-444444444444'

// Fixtures are written as the REST API sends them (restShape.ts) and served by HistoryService.
const runSummary = (over: Record<string, unknown>) => ({
  run_id: RUN,
  actor_id: testMe.id,
  started_at: '2026-11-20T10:00:00Z',
  ended_at: '2026-11-20T10:00:05Z',
  inserts: 0,
  deletes: 0,
  tables: ['transactions'],
  ...over,
})

function history(
  summary: Record<string, unknown>,
  run: Record<string, unknown>,
  onList?: (actor: ActorKind | undefined) => void,
) {
  return createTestTransport((r) =>
    r.service(HistoryService, {
      listHistoryRuns: (req) => {
        onList?.(req.actor)
        return { items: [fromRest(RunSummarySchema, summary)] }
      },
      getHistoryRun: (req) => {
        expect(req.runId).toBe(RUN)
        return fromRest(GetHistoryRunResponseSchema, {
          run: summary,
          items: [],
          truncated: false,
          too_large: false,
          preview: { reverted: 0, skipped: 0, conflicts: [] },
          ...run,
        })
      },
    }),
  )
}

describe('HistoryCard', () => {
  it('lists recent runs in Settings, filters by actor and opens a run', async () => {
    const actors: (ActorKind | undefined)[] = []
    const summary = runSummary({
      actor_kind: 'categorizer',
      label: 'finance.categorize',
      rows: 12,
      updates: 12,
    })
    const transport = history(summary, {}, (a) => actors.push(a))
    const { user } = renderApp({ path: '/settings', transport })
    const card = await screen.findByTestId('history-card')
    const row = await within(card).findByTestId('history-run-row')
    expect(row).toHaveTextContent('Категоризатор')
    expect(row).toHaveTextContent('Записей: 12')
    expect(row).toHaveTextContent('Операция')
    await user.click(within(card).getByTestId('history-filter-agent'))
    expect(actors).toEqual(expect.arrayContaining([undefined, ActorKind.AGENT]))
    const again = await within(card).findByTestId('history-run-row')
    await user.click(within(again).getByTestId('history-run-toggle'))
    const review = await within(again).findByTestId('history-run')
    expect(within(review).getByTestId('history-run-preview')).toHaveTextContent('Возвращать нечего')
    expect(within(review).getByTestId('history-run-revert')).toBeDisabled()
  })

  it('says a run is too large to revert instead of "nothing to restore"', async () => {
    const summary = runSummary({
      actor_kind: 'import',
      label: 'POST /api/finance/statements',
      rows: 9000,
      updates: 9000,
    })
    const transport = history(summary, { truncated: true, too_large: true })
    const { user } = renderApp({ path: '/settings', transport })
    const card = await screen.findByTestId('history-card')
    const row = await within(card).findByTestId('history-run-row')
    await user.click(within(row).getByTestId('history-run-toggle'))
    const review = await within(row).findByTestId('history-run')
    expect(within(review).getByTestId('history-run-too-large')).toHaveTextContent('слишком много')
    expect(within(review).queryByTestId('history-run-preview')).toBeNull()
    expect(within(review).queryByTestId('history-run-revert')).toBeNull()
    expect(within(review).getByTestId('history-run-label')).toHaveTextContent('Деньги · действие')
  })

  it('reads an MCP run as the MCP client, keeps each count with its label', async () => {
    const summary = runSummary({
      actor_kind: 'mcp',
      label: 'mcp:finance.transactions_edit',
      rows: 3,
      updates: 3,
    })
    const transport = history(summary, {})
    const { user } = renderApp({ path: '/settings', transport })
    const card = await screen.findByTestId('history-card')
    const row = await within(card).findByTestId('history-run-row')
    expect(row).toHaveTextContent('MCP-клиент')
    // Each «label: n» is one unbreakable unit.
    const counts = Array.from(row.querySelectorAll('.hist-count')).map((e) => e.textContent)
    expect(counts).toEqual(['Записей: 3', 'изменений: 3', 'создано: 0', 'удалено: 0'])
    await user.click(within(row).getByTestId('history-run-toggle'))
    const label = await within(row).findByTestId('history-run-label')
    expect(label).toHaveTextContent('MCP-клиент · Деньги · изменение')
    expect(label).not.toHaveTextContent('фоновая задача')
    expect(label).not.toHaveTextContent('Другое')
  })
})
