import { createClient, type Transport } from '@connectrpc/connect'
import { postForEvents } from '../../api/plainHttp.ts'
import { fromRest } from '../../api/restShape.ts'
import {
  type Message as ChatMessage,
  ChatService,
  MessageSchema,
  type ProposalCard,
  ProposalCardSchema,
  type ToolCall,
  ToolCallSchema,
} from '../../gen/lifeholder/agent/v1/chat_pb.ts'
import { readEventStream } from './sse.ts'

// «Помощник» on lifeholder.agent.v1.ChatService (the model, the caller's conversations and their
// messages; the conversations are the caller's own, the server never lists the spouse's). A turn
// still streams over plain HTTP: POST /api/agent/sessions/{id}/messages answers server-sent events
// (ARCH-V2 §2.5; a streaming Chat RPC replaces it later), whose frames are the REST JSON of the
// same messages and are read into the proto types here.

export type { ChatMessage, ProposalCard, ToolCall }
export { ChatService }

// Frames of a streaming turn, named like the server's SSE events.
export type TurnFrame =
  | { type: 'user_message'; message: ChatMessage }
  | { type: 'delta'; text: string }
  | { type: 'tool_call'; tool: ToolCall }
  | { type: 'tool_result'; tool: ToolCall }
  | { type: 'proposal'; proposal: ProposalCard }
  | { type: 'done'; message: ChatMessage }

// toFrame reads one SSE event; null for an unknown event or data it cannot read.
export function toFrame(event: string, data: string): TurnFrame | null {
  try {
    const v: unknown = JSON.parse(data)
    switch (event) {
      case 'user_message':
      case 'done':
        return { type: event, message: fromRest(MessageSchema, v) }
      case 'delta':
        return { type: 'delta', text: (v as { text: string }).text }
      case 'tool_call':
      case 'tool_result':
        return { type: event, tool: fromRest(ToolCallSchema, v) }
      case 'proposal':
        return { type: 'proposal', proposal: fromRest(ProposalCardSchema, v) }
    }
  } catch {
    return null
  }
  return null
}

// sendTurn streams one turn; it resolves when the server closes the stream and rejects on HTTP
// errors. Aborting signal is the stop button: the server keeps what arrived as a stopped answer.
// A session gone mid-chat is reported by an RPC (getAgentInfo) on transport, whose session
// interceptor reloads the page into the login, like every other call of the app.
export async function sendTurn(
  transport: Transport,
  id: string,
  content: string,
  onFrame: (f: TurnFrame) => void,
  signal: AbortSignal,
): Promise<void> {
  const body = await postForEvents(
    `/agent/sessions/${encodeURIComponent(id)}/messages`,
    { content },
    {
      signal,
      onUnauthorized: async () => {
        await createClient(ChatService, transport)
          .getAgentInfo({})
          .catch(() => undefined)
      },
    },
  )
  await readEventStream(
    body,
    (e) => {
      const f = toFrame(e.event, e.data)
      if (f) onFrame(f)
    },
    signal,
  )
}
