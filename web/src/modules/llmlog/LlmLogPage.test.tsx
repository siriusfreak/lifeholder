import type { MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import type { ServiceImpl } from '@connectrpc/connect'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import {
  type CallSchema,
  KeptReason,
  type ListLlmCallsRequest,
  type ListLlmCallsResponseSchema,
  LlmLogService,
  Outcome,
  RedactionClass,
  type SettingsSchema,
} from '../../gen/lifeholder/llmlog/v1/llmlog_pb.ts'
import { confirmIn } from '../../test/confirm.ts'
import { meInEnglish } from '../../test/identity.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport } from '../../test/transport.ts'
import { modules } from '../registry.ts'
import llmlogModule from './index.ts'
import { RedactionCard } from './RedactionCard.tsx'

setupMswServer()

type CallInit = MessageInitShape<typeof CallSchema>

const C1 = '00000000-0000-0000-0000-0000000000c1'
const C2 = '00000000-0000-0000-0000-0000000000c2'
const C3 = '00000000-0000-0000-0000-0000000000c3'

const call = (id: string, over: Partial<CallInit> = {}): CallInit =>
  ({
    id,
    task: 'mail_classification.v2',
    provider: 'anthropic',
    model: 'claude-haiku-5-5',
    startedAt: timestampFromDate(new Date('2026-11-22T08:00:00Z')),
    durationMs: 1500,
    outcome: Outcome.OK,
    inputTokens: 900n,
    outputTokens: 40n,
    masked: [
      { class: RedactionClass.IBAN, n: 2 },
      { class: RedactionClass.PHONE, n: 1 },
    ],
    ...over,
  }) as CallInit

const summary = {
  days: 30,
  calls: 3,
  models: [
    {
      provider: 'anthropic',
      model: 'claude-haiku-5-5',
      calls: 2,
      inputTokens: 1800n,
      outputTokens: 80n,
    },
  ],
  masked: [{ class: RedactionClass.IBAN, n: 4 }],
  kept: [{ class: RedactionClass.IBAN, n: 1, reason: KeptReason.TASK }],
  attachments: 1,
}

const page1: MessageInitShape<typeof ListLlmCallsResponseSchema> = {
  items: [
    call(C1),
    call(C2, {
      task: 'document_extraction.v3',
      model: 'claude-sonnet-5-5',
      outcome: Outcome.ERROR,
      masked: [],
      kept: [{ class: RedactionClass.IBAN, n: 1, reason: KeptReason.TASK }],
      attachments: 1,
      cacheReadTokens: 300n,
    }),
  ],
  nextCursor: 'next',
  summary,
}

const settings: MessageInitShape<typeof SettingsSchema> = {
  classes: [
    RedactionClass.IBAN,
    RedactionClass.CARD,
    RedactionClass.SOCIAL_SECURITY,
    RedactionClass.TAX_ID,
    RedactionClass.ID_DOCUMENT,
    RedactionClass.PHONE,
  ].map((c) => ({ class: c, masked: true })),
  taskKeeps: [
    { task: 'document_extraction.v3', classes: [RedactionClass.IBAN, RedactionClass.TAX_ID] },
  ],
}

function transport(impl: Partial<ServiceImpl<typeof LlmLogService>>, headers: Headers[] = []) {
  return createTestTransport(
    (r) =>
      r.service(LlmLogService, {
        listLlmCalls: () => page1,
        getRedactionSettings: () => ({ settings }),
        ...impl,
      }),
    [
      (next) => (req) => {
        headers.push(new Headers(req.header))
        return next(req)
      },
    ],
  )
}

describe('LlmLogPage', () => {
  it('lives in «Система»', () => {
    expect(llmlogModule.hub).toBe('system')
    expect(modules.some((m) => m.id === 'llmlog')).toBe(true)
  })

  it('lists the calls with what was hidden, pages on and filters by task', async () => {
    const asked: ListLlmCallsRequest[] = []
    const { user, router } = renderApp({
      modules: [llmlogModule],
      path: '/system/llm-log',
      transport: transport({
        listLlmCalls: (req) => {
          asked.push(req)
          if (req.cursor === 'next') return { items: [call(C3, { task: 'agent.turn' })], summary }
          if (req.task) return { items: [], summary }
          return page1
        },
      }),
    })
    await waitFor(() => expect(screen.getAllByTestId('llmlog-call')).toHaveLength(2))
    const rows = screen.getAllByTestId('llmlog-call')
    expect(rows[0]).toHaveTextContent('Сортировка почты')
    expect(rows[0]).toHaveTextContent('anthropic · claude-haiku-5-5')
    expect(rows[0]).toHaveTextContent('скрыто: IBAN × 2, Телефоны × 1')
    expect(rows[1]).toHaveTextContent('Распознавание документа')
    expect(rows[1]).toHaveTextContent('как есть: IBAN × 1 (нужно задаче)')
    expect(rows[1]).toHaveTextContent('файлов как есть: 1')
    expect(rows[1]).toHaveTextContent('ошибка')
    expect(rows[1]).toHaveAttribute('data-outcome', 'error')
    expect(screen.getByTestId('llmlog-kpi-calls')).toHaveTextContent('3')
    expect(screen.getByTestId('llmlog-kpi-calls')).toHaveTextContent('за 30 дней')
    expect(screen.getByTestId('llmlog-kpi-masked')).toHaveTextContent('4')
    const summaryCard = screen.getByTestId('llmlog-summary')
    expect(summaryCard).toHaveTextContent('Модели за 30 дней')
    expect(within(summaryCard).getByTestId('llmlog-summary-masked')).toHaveTextContent('IBAN · 4')
    expect(screen.getByTestId('llmlog-page')).toHaveTextContent('Этот журнал видите только вы')
    expect(asked[0]).toMatchObject({ cursor: '', limit: 50 })
    expect(asked[0]?.task).toBeUndefined()

    await user.click(screen.getByTestId('llmlog-more'))
    await waitFor(() => expect(screen.getAllByTestId('llmlog-call')).toHaveLength(3))
    expect(asked.some((r) => r.cursor === 'next')).toBe(true)
    expect(screen.queryByTestId('llmlog-more')).not.toBeInTheDocument()

    // The filter is in the URL (?task=), so a link can open the log filtered.
    await user.click(within(screen.getByTestId('llmlog-task-filter')).getByRole('button'))
    await user.click(await screen.findByRole('option', { name: 'Чат с помощником' }))
    expect(await screen.findByTestId('llmlog-empty')).toBeInTheDocument()
    expect(router.state.location.search).toBe('?task=agent.turn')
    expect(asked.some((r) => r.task === 'agent.turn')).toBe(true)
  })

  it('opens one call in a drawer from ?call=', async () => {
    const { user, router } = renderApp({
      modules: [llmlogModule],
      path: `/system/llm-log?call=${C2}`,
      transport: transport({}),
    })
    const drawer = await screen.findByTestId('llmlog-drawer')
    await waitFor(() =>
      expect(
        within(drawer).getByRole('heading', { name: 'Распознавание документа' }),
      ).toBeInTheDocument(),
    )
    expect(drawer).toHaveTextContent('anthropic · claude-sonnet-5-5')
    expect(drawer).toHaveTextContent('Текст запроса и ответа не хранится')
    expect(within(drawer).getByTestId('llmlog-drawer-kept')).toHaveTextContent(
      'IBAN × 1 — нужно задаче',
    )
    // Input counts the cached tokens too: 900 + 300.
    expect(within(drawer).getByTestId('llmlog-drawer-tokens')).toHaveTextContent(/Вход1\s200/)
    await user.click(within(drawer).getByTestId('record-prev'))
    await waitFor(() => expect(router.state.location.search).toBe(`?call=${C1}`))
  })

  it('switches a class off and clears the log', async () => {
    const saved: RedactionClass[][] = []
    let cleared = 0
    const { user } = renderApp({
      modules: [llmlogModule],
      path: '/system/llm-log',
      transport: transport({
        listLlmCalls: () => (cleared ? { ...page1, items: [], nextCursor: undefined } : page1),
        putRedactionSettings: (req) => {
          saved.push(req.disabled)
          return {
            settings: {
              ...settings,
              classes: (settings.classes ?? []).map((c) =>
                c.class === RedactionClass.PHONE ? { ...c, masked: false } : c,
              ),
            },
          }
        },
        clearLlmCalls: () => {
          cleared++
          return {}
        },
      }),
    })
    const toggle = await screen.findByRole('switch', { name: /Телефоны/ })
    await waitFor(() => expect(toggle).toBeEnabled())
    expect(toggle).toBeChecked()
    expect(screen.getByTestId('llm-task-keep')).toHaveTextContent(
      'Всегда как есть для задачи «Распознавание документа»: IBAN, Steuer-ID.',
    )
    await user.click(toggle)
    await waitFor(() => expect(toggle).not.toBeChecked())
    expect(saved).toEqual([[RedactionClass.PHONE]])
    expect(screen.getByTestId('llm-class-phone')).toHaveTextContent('Уходит как есть')

    await user.click(screen.getByRole('button', { name: 'Очистить журнал' }))
    await confirmIn(
      user,
      'Удалить весь журнал запросов?',
      'Удалить',
      'Это касается только ваших записей.',
    )
    await waitFor(() => expect(cleared).toBe(1))
    expect(await screen.findByTestId('llmlog-empty')).toBeInTheDocument()
  })

  it('asks for the caller’s own log only: no owner or scope in the request', async () => {
    const headers: Headers[] = []
    const asked: ListLlmCallsRequest[] = []
    renderApp({
      modules: [llmlogModule],
      path: '/system/llm-log',
      transport: transport(
        {
          listLlmCalls: (req) => {
            asked.push(req)
            return { items: [call(C1)], summary }
          },
        },
        headers,
      ),
    })
    await waitFor(() => expect(screen.getAllByTestId('llmlog-call')).toHaveLength(1))
    // The page shows exactly the rows the server returned for the caller and asks with nothing
    // that could name another member.
    for (const r of asked) {
      const set = Object.keys(r).filter(
        (k) => k !== '$typeName' && r[k as keyof typeof r] !== undefined,
      )
      expect(set.sort()).toEqual(['cursor', 'limit'])
    }
    for (const h of headers) {
      const names = [...h.keys()]
      expect(names.filter((n) => /owner|scope|member|^x-user/i.test(n))).toEqual([])
    }
  })

  it('speaks English', async () => {
    meInEnglish()
    renderApp({
      modules: [llmlogModule],
      path: '/system/llm-log',
      locale: 'en',
      transport: transport({}),
    })
    await waitFor(() => expect(screen.getAllByTestId('llmlog-call')).toHaveLength(2))
    expect(screen.getAllByTestId('llmlog-call')[0]).toHaveTextContent(
      'hidden: IBAN × 2, Phone numbers × 1',
    )
    expect(screen.getByTestId('llm-redaction')).toHaveTextContent('Hide before sending to an LLM')
  })

  it('keeps the RedactionCard export for other pages', () => {
    expect(typeof RedactionCard).toBe('function')
  })
})
