import './chat.css'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { useSearchParams } from 'react-router'
import { rpcKey } from '../../api/rpcKeys.ts'
import { askDraft, useAssistant } from '../../app/assistant.tsx'
import { HomeService } from '../../components/decisions/queries.ts'
import type { Session as ChatSession } from '../../gen/lifeholder/agent/v1/chat_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { createFormatters } from '../../i18n/format.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Icon } from '../../ui/icons.tsx'
import { question, useConfirm } from '../../ui/kit/Dialog.tsx'
import { messages } from './i18n.ts'
import { AssistantHeader } from './parts/AssistantHeader.tsx'
import { Composer } from './parts/Composer.tsx'
import { Conversation } from './parts/Conversation.tsx'
import { useTurn } from './parts/turn.ts'
import { ChatService } from './queries.ts'

export { modelLabel } from './parts/Composer.tsx'
export { applyFrame, type Pending } from './parts/turn.ts'

type Key = MessageKey<typeof messages>
type T = TFunction<Key>

const SESSION_PARAM = 'session'

// «Помощник → Чат» full screen (agents/agent-hub.html): conversations, the streamed answer with
// its tool calls, citations and plan cards, and the composer with a stop button. Conversations
// are private; the selection lives in the URL. A conversation that read the person's mail says
// so in the list.
export function ChatPage() {
  const t = useT(messages)
  const queryClient = useQueryClient()
  const errorText = useDescribeError(messages)
  const [params, setParams] = useSearchParams()
  const selected = params.get(SESSION_PARAM)
  const assistant = useAssistant()
  const turn = useTurn()
  const [text, setText] = useState('')
  const { confirm, dialog } = useConfirm()

  // «Спросить агента» while the chat is open: the question lands in the composer as a draft.
  const request = assistant.request
  useEffect(() => {
    if (request) setText(askDraft(request.text, request.chips, t('context.label')))
  }, [request, t])

  const info = useQuery(ChatService.method.getAgentInfo, {}, { staleTime: Infinity })
  const sessions = useQuery(ChatService.method.listSessions, {})
  const agentSessions = useQuery(HomeService.method.listSessions, { days: 90, pageSize: 200 })
  const tainted = new Set(
    (agentSessions.data?.items ?? []).filter((x) => x.mailTaint).map((x) => x.conversationId),
  )

  function select(id: string | null) {
    setParams((prev) => {
      const p = new URLSearchParams(prev)
      if (id) p.set(SESSION_PARAM, id)
      else p.delete(SESSION_PARAM)
      return p
    })
  }

  const refreshSessions = () =>
    void queryClient.invalidateQueries({ queryKey: rpcKey(ChatService.method.listSessions) })
  const create = useMutation(ChatService.method.createSession, {
    onSuccess: (r) => {
      if (r.session) select(r.session.id)
      refreshSessions()
    },
  })

  const remove = useMutation(ChatService.method.deleteSession, {
    onSuccess: (_, req) => {
      if (req.id === selected) select(null)
      refreshSessions()
    },
  })

  const list = sessions.data?.items ?? []
  // With no conversations there is nothing to pick (the empty list says so): the first question
  // starts one, unless there is no model to ask.
  const pickHint =
    sessions.isPending || list.length > 0
      ? t('conv.pick')
      : (info.data?.available ?? true)
        ? t('conv.first')
        : null
  return (
    <>
      <AssistantHeader />
      <div className="chatwrap" data-testid="chat">
        <Threads
          t={t}
          sessions={list}
          tainted={tainted}
          loading={sessions.isPending}
          error={sessions.isError ? errorText(sessions.error) : null}
          selected={selected}
          onSelect={select}
          onCreate={() => create.mutate({})}
          creating={create.isPending}
          onDelete={(s) => {
            const title = s.title || t('threads.untitled')
            void confirm({
              ...question(t('threads.deleteConfirm', { title })),
              icon: <Icon name="trash" />,
              onConfirm: () => remove.mutateAsync({ id: s.id }),
            })
          }}
        />
        {dialog}
        <main className="conv" aria-label={t('conv.label')}>
          {selected ? (
            <Conversation sessionId={selected} pending={turn.pending} />
          ) : (
            <div className="stream" data-testid="chat-pick">
              <p className="muted">{t('intro')}</p>
              {pickHint && <p className="muted small">{pickHint}</p>}
            </div>
          )}
          {turn.error !== null && (
            <div className="notice error" role="alert" data-testid="chat-send-error">
              {errorText(turn.error)}
            </div>
          )}
          {remove.isError && (
            <div className="notice error" role="alert">
              {errorText(remove.error)}
            </div>
          )}
          <Composer
            text={text}
            onText={setText}
            available={info.data?.available ?? true}
            webSearch={info.data?.webSearch ?? false}
            model={info.data?.model}
            running={turn.pending !== null}
            onSend={(c) => void turn.send(selected, c, select)}
            onStop={turn.stop}
          />
        </main>
      </div>
    </>
  )
}

function dayLabel(t: T, d: Date | undefined, fmt: (d: Date) => string): string {
  if (!d) return ''
  const today = new Date()
  const yesterday = new Date(today)
  yesterday.setDate(today.getDate() - 1)
  if (d.toDateString() === today.toDateString()) return t('threads.today')
  if (d.toDateString() === yesterday.toDateString()) return t('threads.yesterday')
  return fmt(d)
}

function Threads({
  t,
  sessions,
  tainted,
  loading,
  error,
  selected,
  onSelect,
  onCreate,
  creating,
  onDelete,
}: {
  t: T
  sessions: ChatSession[]
  tainted: ReadonlySet<string>
  loading: boolean
  error: string | null
  selected: string | null
  onSelect: (id: string) => void
  onCreate: () => void
  creating: boolean
  onDelete: (s: ChatSession) => void
}) {
  const { locale } = useLocale()
  const fmt = createFormatters(locale)
  return (
    <aside className="threads" aria-label={t('threads.label')} data-testid="chat-threads">
      <button
        type="button"
        className="btn pri"
        onClick={onCreate}
        disabled={creating}
        data-testid="chat-new"
      >
        {t('threads.new')}
      </button>
      {loading ? (
        <p className="muted small">{t('threads.loading')}</p>
      ) : error ? (
        <p className="notice error small" role="alert">
          {t('threads.error', { reason: error })}
        </p>
      ) : sessions.length === 0 ? (
        <p className="muted small" data-testid="chat-threads-empty">
          {t('threads.empty')}
        </p>
      ) : (
        <ul>
          {sessions.map((s) => {
            const on = s.id === selected
            const last = s.lastMessageAt ?? s.createdAt
            const day = dayLabel(t, last && timestampDate(last), fmt.date)
            const mail = tainted.has(s.id)
            const sub = [day, on ? t('threads.private') : '', mail ? t('threads.readMail') : '']
              .filter(Boolean)
              .join(' · ')
            return (
              <li key={s.id} className={on ? 'th on' : 'th'}>
                <button
                  type="button"
                  className="open"
                  aria-current={on ? 'true' : undefined}
                  onClick={() => onSelect(s.id)}
                  data-testid="chat-thread"
                >
                  <span>
                    {mail && <Icon name="lock" size={12} />} {s.title || t('threads.untitled')}
                  </span>
                  <small>{sub}</small>
                </button>
                {on && (
                  <button
                    type="button"
                    className="btn ghost icon"
                    aria-label={t('threads.delete')}
                    title={t('threads.delete')}
                    onClick={() => onDelete(s)}
                    data-testid="chat-delete"
                  >
                    ×
                  </button>
                )}
              </li>
            )
          })}
        </ul>
      )}
    </aside>
  )
}
