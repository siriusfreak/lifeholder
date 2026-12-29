import type { ConnectRouter, ServiceImpl } from '@connectrpc/connect'
import { fromRest } from '../../api/restShape.ts'
import {
  ChatService,
  GetAgentInfoResponseSchema,
  MessageSchema,
  SessionSchema,
} from '../../gen/lifeholder/agent/v1/chat_pb.ts'

// The chat's RPCs for the tests of the full screen and the panel. Fixtures are written as the REST
// API sends them (restShape.ts): the streamed turn (plain HTTP, MSW) sends the same JSON.

export interface ChatFixtures {
  // The conversation's messages, read on every listMessages (push to it to «store» a turn).
  items?: unknown[]
  sessions?: unknown[]
  info?: { available: boolean; model: string; web_search: boolean }
  impl?: Partial<ServiceImpl<typeof ChatService>>
}

export function chatRoutes(fx: ChatFixtures = {}): (router: ConnectRouter) => void {
  const info = fx.info ?? { available: true, model: 'claude-sonnet-5-5', web_search: false }
  const sessions = () => (fx.sessions ?? []).map((s) => fromRest(SessionSchema, s))
  return (router) =>
    router.service(ChatService, {
      getAgentInfo: () => fromRest(GetAgentInfoResponseSchema, info),
      listSessions: () => ({ items: sessions() }),
      listMessages: (req) => {
        const session = sessions().find((s) => s.id === req.id)
        return {
          ...(session ? { session } : {}),
          items: (fx.items ?? []).map((m) => fromRest(MessageSchema, m)),
        }
      },
      ...fx.impl,
    })
}
