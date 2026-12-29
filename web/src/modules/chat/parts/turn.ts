import { createClient } from '@connectrpc/connect'
import { useTransport } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useCallback, useEffect, useRef, useState } from 'react'
import { rpcKey } from '../../../api/rpcKeys.ts'
import {
  ChatService,
  type ProposalCard,
  sendTurn,
  type ToolCall,
  type TurnFrame,
} from '../queries.ts'

// What the running turn has streamed so far; replaced by the stored messages when it ends.
export interface Pending {
  sessionId: string
  question: string
  questionId?: string // set by user_message: the stored question
  answerId?: string // set by done: the stored answer
  text: string
  tools: ToolCall[]
  finished: string[] // ids of tool calls whose result arrived
  proposals: ProposalCard[]
}

// applyFrame folds one streamed frame into the pending turn.
export function applyFrame(p: Pending, f: TurnFrame): Pending {
  switch (f.type) {
    case 'delta':
      return { ...p, text: p.text + f.text }
    case 'tool_call':
      return { ...p, tools: [...p.tools, f.tool] }
    case 'tool_result':
      return {
        ...p,
        tools: p.tools.map((x) => (x.id === f.tool.id ? f.tool : x)),
        finished: [...p.finished, f.tool.id],
      }
    case 'proposal':
      return { ...p, proposals: [...p.proposals, f.proposal] }
    case 'user_message':
      return { ...p, questionId: f.message.id }
    case 'done':
      return { ...p, answerId: f.message.id }
  }
}

// One turn at a time, for the full-screen chat and the panel alike: send starts a conversation
// when there is none (onSession names it), streams the answer into pending and then shows the
// stored messages; stop aborts, and the server keeps what arrived as a stopped answer.
export function useTurn() {
  const transport = useTransport()
  const queryClient = useQueryClient()
  const [pending, setPending] = useState<Pending | null>(null)
  const [error, setError] = useState<unknown>(null)
  const abort = useRef<AbortController | null>(null)
  useEffect(() => () => abort.current?.abort(), [])

  const send = useCallback(
    async (session: string | null, content: string, onSession: (id: string) => void) => {
      setError(null)
      let id = session
      try {
        if (!id) {
          const created = await createClient(ChatService, transport).createSession({})
          if (!created.session) throw new Error('no session')
          id = created.session.id
          onSession(id)
        }
      } catch (err) {
        setError(err)
        return
      }
      const sessionId = id
      const controller = new AbortController()
      abort.current = controller
      setPending({ sessionId, question: content, text: '', tools: [], finished: [], proposals: [] })
      const onFrame = (f: TurnFrame) => setPending((p) => (p ? applyFrame(p, f) : p))
      try {
        await sendTurn(transport, sessionId, content, onFrame, controller.signal)
      } catch (err) {
        if (!controller.signal.aborted) setError(err)
      } finally {
        abort.current = null
        await Promise.all([
          queryClient.invalidateQueries({
            queryKey: rpcKey(ChatService.method.listMessages, { id: sessionId }),
          }),
          queryClient.invalidateQueries({ queryKey: rpcKey(ChatService.method.listSessions) }),
        ])
        setPending(null)
      }
    },
    [transport, queryClient],
  )
  const stop = useCallback(() => abort.current?.abort(), [])
  return { pending, error, send, stop }
}
