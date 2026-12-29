import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import { fromRest } from '../../api/restShape.ts'
import { ActionsService } from '../../gen/lifeholder/actions/v1/actions_pb.ts'
import { SessionSchema } from '../../gen/lifeholder/agent/v1/chat_pb.ts'
import { AppError } from '../../gen/lifeholder/common/v1/errors_pb.ts'
import { cancelIn, confirmIn } from '../../test/confirm.ts'
import { meInEnglish } from '../../test/identity.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport, rpcError } from '../../test/transport.ts'
import { modelLabel } from './ChatPage.tsx'
import { type ChatFixtures, chatRoutes } from './chatTestServer.ts'

setupMswServer()

const S1 = '11111111-1111-4111-8111-111111111111'
const DOC = '0b5c6a3e-1111-4222-8333-944445555666'
const P1 = '22222222-2222-4222-8222-222222222222'
const now = new Date().toISOString()

// Fixtures as the REST API (and the streamed turn) writes them; the RPCs serve them via fromRest.
type ChatSession = Record<string, unknown>
type ChatMessage = Record<string, unknown>

const session: ChatSession = {
  id: S1,
  title: 'Ремонт и §35a',
  created_at: now,
  last_message_at: now,
}

function msg(over: Partial<ChatMessage>): ChatMessage {
  return {
    id: 'm1',
    seq: 1,
    role: 'user',
    content: 'Сколько мы потратили на ремонт?',
    tool_calls: [],
    refs: [],
    proposals: [],
    status: 'complete',
    created_at: now,
    ...over,
  }
}

const answer = msg({
  id: 'm2',
  seq: 2,
  role: 'assistant',
  content: `На ремонт ушло **860,00 €** [[document:${DOC}]].`,
  tool_calls: [{ id: 'c1', name: 'search_records', label: 'Rechnung Handwerker', ok: true }],
  refs: [
    {
      kind: 'document',
      id: DOC,
      title: 'Rechnung RE 2026-311.pdf',
      url: `/documents?doc=${DOC}`,
      visibility: 'household',
    },
  ],
  proposals: [
    {
      id: P1,
      kind: 'agent.web_search',
      summary: 'Веб-поиск: «§35a Höchstbetrag»',
      params: { session_id: S1, query: '§35a Höchstbetrag' },
      status: 'proposed',
    },
  ],
})

function chatTransport(
  items: ChatMessage[],
  info = { available: true, model: 'claude-sonnet-5-5', web_search: true },
  more: Omit<ChatFixtures, 'items' | 'info'> = {},
) {
  return createTestTransport(chatRoutes({ items, info, sessions: [session], ...more }))
}

function sse(events: [string, unknown][], keepOpen = false): HttpResponse<ReadableStream> {
  const enc = new TextEncoder()
  const body = new ReadableStream<Uint8Array>({
    start(c) {
      for (const [name, data] of events)
        c.enqueue(enc.encode(`event: ${name}\ndata: ${JSON.stringify(data)}\n\n`))
      if (!keepOpen) c.close()
    },
  })
  return new HttpResponse(body, { headers: { 'Content-Type': 'text/event-stream' } })
}

describe('ChatPage', () => {
  it('shows conversations, an answer with tool chips, citations, sources and a proposal card', async () => {
    let decided = ''
    const transport = createTestTransport((r) => {
      chatRoutes({
        items: [msg({}), answer],
        info: { available: true, model: 'claude-sonnet-5-5', web_search: true },
        sessions: [session],
      })(r)
      r.service(ActionsService, {
        approveDecision: (req) => {
          decided = `${req.id}/approve`
          return {}
        },
        rejectDecision: (req) => {
          decided = `${req.id}/reject`
          return {}
        },
      })
    })
    const { user } = renderApp({ path: `/chat?session=${S1}`, transport })
    const thread = await screen.findByTestId('chat-thread')
    expect(thread).toHaveTextContent('Ремонт и §35a')
    expect(thread).toHaveTextContent('сегодня · приватный')

    const agent = await screen.findByTestId('chat-msg-agent')
    const tools = within(agent).getByTestId('chat-tools')
    expect(tools).toHaveTextContent('search_records')
    expect(tools).toHaveTextContent('Rechnung Handwerker')
    expect(within(agent).getByTestId('chat-cite')).toHaveAttribute('href', `/documents?doc=${DOC}`)
    expect(within(agent).getByTestId('chat-sources')).toHaveTextContent(
      '1 · Rechnung RE 2026-311.pdf',
    )
    expect(screen.getByTestId('chat-msg-user')).toHaveTextContent('Сколько мы потратили на ремонт?')

    const card = screen.getByTestId('chat-proposal')
    expect(card).toHaveTextContent('нужно подтверждение')
    expect(within(card).getByTestId('chat-proposal-query')).toHaveTextContent('§35a Höchstbetrag')
    await user.click(within(card).getByTestId('chat-approve'))
    await waitFor(() => expect(decided).toBe(`${P1}/approve`))

    // Composer chips from /agent/info.
    const composer = screen.getByTestId('chat-composer')
    expect(composer).toHaveTextContent('Веб-поиск: спрашивать')
    expect(composer).toHaveTextContent('Claude Sonnet 5.5')
    expect(composer).not.toHaveTextContent('claude-sonnet-5-5')
  })

  it('streams a turn: tool chip, text, then the stored answer', async () => {
    const stored: ChatMessage[] = []
    let sent: unknown = null
    server.use(
      http.post('*/api/agent/sessions/:id/messages', async ({ request }) => {
        sent = await request.json()
        expect(request.headers.get('X-Lifeholder-CSRF')).toBe('1')
        stored.push(msg({}), answer)
        return sse([
          ['user_message', msg({})],
          ['tool_call', { id: 'c1', name: 'search_records', label: 'Rechnung', ok: false }],
          ['tool_result', { id: 'c1', name: 'search_records', label: 'Rechnung', ok: true }],
          ['delta', { text: 'На ремонт ушло ' }],
          ['delta', { text: '**860,00 €**' }],
          ['done', answer],
        ])
      }),
    )
    const transport = chatTransport(stored, { available: true, model: 'm', web_search: false })
    const { user } = renderApp({ path: `/chat?session=${S1}`, transport })
    const input = await screen.findByTestId('chat-input')
    expect(await screen.findByTestId('chat-composer')).toHaveTextContent('Веб-поиск: выключен')
    await user.type(input, 'Сколько мы потратили на ремонт?{Enter}')
    await waitFor(() => expect(sent).toEqual({ content: 'Сколько мы потратили на ремонт?' }))
    const agentMsg = await screen.findByTestId('chat-msg-agent')
    expect(agentMsg).toHaveTextContent('На ремонт ушло 860,00 €')
    await waitFor(() => expect(screen.queryByTestId('chat-pending')).toBeNull())
    expect(screen.getAllByTestId('chat-msg-user')).toHaveLength(1)
    expect(screen.getByTestId('chat-send')).toBeDisabled() // empty input again
  })

  it('stop aborts the stream and shows the stored, stopped answer', async () => {
    const stored: ChatMessage[] = []
    server.use(
      http.post('*/api/agent/sessions/:id/messages', () => {
        stored.push(
          msg({}),
          msg({
            id: 'm2',
            seq: 2,
            role: 'assistant',
            content: 'Hello',
            status: 'stopped',
            error_code: 'stopped',
          }),
        )
        return sse([['delta', { text: 'Hello' }]], true)
      }),
    )
    const { user } = renderApp({ path: `/chat?session=${S1}`, transport: chatTransport(stored) })
    await user.type(await screen.findByTestId('chat-input'), 'Длинная история{Enter}')
    expect(await screen.findByTestId('chat-pending')).toHaveTextContent('Hello')
    await user.click(screen.getByTestId('chat-stop'))
    const status = await screen.findByTestId('chat-msg-status')
    expect(status).toHaveTextContent('Остановлено')
    expect(screen.queryByTestId('chat-pending')).toBeNull()
    expect(screen.queryByTestId('chat-send-error')).toBeNull()
  })

  it('explains a busy conversation and a missing model in the UI language', async () => {
    meInEnglish()
    server.use(
      http.post('*/api/agent/sessions/:id/messages', () =>
        HttpResponse.json(
          { type: 'about:blank', title: 'Conflict', status: 409, code: 'chat_busy' },
          { status: 409, headers: { 'Content-Type': 'application/problem+json' } },
        ),
      ),
    )
    const { user } = renderApp({
      path: `/chat?session=${S1}`,
      locale: 'en',
      transport: chatTransport([], { available: true, model: 'm', web_search: false }),
    })
    await user.type(await screen.findByTestId('chat-input'), 'hi{Enter}')
    expect(await screen.findByTestId('chat-send-error')).toHaveTextContent(
      'an answer is still being written in this conversation',
    )
  })

  it('disables the composer without a language model and starts a conversation on first send', async () => {
    renderApp({
      path: '/chat',
      transport: chatTransport([], { available: false, model: 'm', web_search: false }),
    })
    expect(await screen.findByTestId('chat-unavailable')).toHaveTextContent(
      'Языковая модель не настроена',
    )
    expect(screen.getByTestId('chat-input')).toBeDisabled()
    expect(screen.getByTestId('chat-pick')).toBeInTheDocument()
  })

  it('rejects a web search through ActionsService and says when it was decided meanwhile', async () => {
    const asked: string[] = []
    const transport = createTestTransport((r) => {
      chatRoutes({ items: [msg({}), answer], sessions: [session] })(r)
      r.service(ActionsService, {
        rejectDecision: (req) => {
          asked.push(`${req.id}/reject`)
          throw rpcError(AppError.CONFLICT, 'conflict')
        },
      })
    })
    const { user } = renderApp({ path: `/chat?session=${S1}`, transport })
    const card = await screen.findByTestId('chat-proposal')
    expect(card).toHaveAttribute('data-status', 'proposed')
    await user.click(within(card).getByTestId('chat-reject'))
    expect(await within(card).findByRole('alert')).toHaveTextContent(
      'состояние изменилось, обновите страницу',
    )
    expect(asked).toEqual([`${P1}/reject`])
  })

  it('asks the RPC API when the session is gone mid-turn, so its interceptor reloads', async () => {
    let infos = 0
    server.use(
      http.post('*/api/agent/sessions/:id/messages', () => new HttpResponse(null, { status: 401 })),
    )
    const transport = chatTransport([], undefined, {
      impl: {
        getAgentInfo: () => {
          infos++
          if (infos > 1) throw rpcError(AppError.UNAUTHENTICATED, 'unauthenticated')
          return { available: true, model: 'm', webSearch: false }
        },
      },
    })
    const { user } = renderApp({ path: `/chat?session=${S1}`, transport })
    await user.type(await screen.findByTestId('chat-input'), 'hi{Enter}')
    expect(await screen.findByTestId('chat-send-error')).toHaveTextContent('сессия истекла')
    expect(infos).toBe(2)
  })

  it('names models as people write them', () => {
    expect(modelLabel('claude-sonnet-5-5')).toBe('Claude Sonnet 5.5')
    expect(modelLabel('claude-opus-5')).toBe('Claude Opus 5')
    expect(modelLabel('claude-haiku-4-5-20251001')).toBe('Claude Haiku 4.5')
    expect(modelLabel('local-model')).toBe('local-model')
  })

  it('deletes a conversation only after the dialog', async () => {
    let deleted = ''
    const transport = chatTransport([], undefined, {
      impl: {
        deleteSession: (req) => {
          deleted = req.id
          return {}
        },
      },
    })
    const { user } = renderApp({ path: `/chat?session=${S1}`, transport })
    const threads = await screen.findByRole('complementary', { name: 'Диалоги' })
    const del = await within(threads).findByRole('button', { name: 'Удалить диалог' })
    await user.click(del)
    await cancelIn(user, 'Удалить диалог «Ремонт и §35a»?')
    expect(deleted).toBe('')
    await user.click(del)
    await confirmIn(
      user,
      'Удалить диалог «Ремонт и §35a»?',
      'Удалить',
      'Предложенные действия останутся в журнале.',
    )
    await waitFor(() => expect(deleted).toBe(S1))
  })

  it('creates a new conversation', async () => {
    let created = false
    const transport = chatTransport([], undefined, {
      sessions: [],
      impl: {
        createSession: () => {
          created = true
          return { session: fromRest(SessionSchema, { id: S1, title: '', created_at: now }) }
        },
      },
    })
    const { user, router } = renderApp({ path: '/chat', transport })
    // No conversations yet: nothing to pick, the first question starts one.
    await waitFor(() =>
      expect(screen.getByTestId('chat-pick')).toHaveTextContent(
        'Напишите вопрос ниже — диалог начнётся сам.',
      ),
    )
    await user.click(await screen.findByTestId('chat-new'))
    await waitFor(() => expect(created).toBe(true))
    await waitFor(() =>
      expect(new URLSearchParams(router.state.location.search).get('session')).toBe(S1),
    )
  })

  it('takes no question from a link: ?ask= neither fills nor sends anything', async () => {
    let sent = 0
    server.use(
      http.post('*/api/agent/sessions/:id/messages', () => {
        sent++
        return new HttpResponse(null, { status: 500 })
      }),
    )
    renderApp({
      path: '/assistant?ask=%D0%A7%D1%82%D0%BE%20%D0%BD%D0%BE%D0%B2%D0%BE%D0%B3%D0%BE%3F',
      transport: chatTransport([], undefined, { sessions: [] }),
    })
    // A question comes only from «Спросить агента» inside the app (the panel's draft), so a link
    // in a mail cannot put words in the person's mouth.
    const composer = await screen.findByTestId('chat-composer')
    expect(within(composer).getByRole('textbox')).toHaveValue('')
    await new Promise((r) => setTimeout(r, 20))
    expect(sent).toBe(0)
  })
})
