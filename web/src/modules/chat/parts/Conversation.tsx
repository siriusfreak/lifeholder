import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useEffect, useId, useRef } from 'react'
import { Link } from 'react-router'
import { enumName } from '../../../api/restShape.ts'
import { svcKey } from '../../../api/rpcKeys.ts'
import { links } from '../../../app/links.ts'
import { DecisionCard } from '../../../components/decisions/DecisionCard.tsx'
import { ActionsService } from '../../../components/decisions/queries.ts'
import {
  MessageRole,
  MessageStatus,
  ProposalCardStatus,
  ProposalCardStatusSchema,
} from '../../../gen/lifeholder/agent/v1/chat_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { type TFunction, useT } from '../../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../../i18n/messages.ts'
import { ButtonLink } from '../../../ui/kit/Button.tsx'
import { ToolCallRow } from '../../../ui/kit/ToolCallRow.tsx'
import { useDocState } from '../../../ui/viewer/docLink.tsx'
import { messages } from '../i18n.ts'
import { type CitationLookup, Markdown } from '../markdown.tsx'
import { type ChatMessage, ChatService, type ProposalCard, type ToolCall } from '../queries.ts'
import type { Pending } from './turn.ts'

type Key = MessageKey<typeof messages>
type T = TFunction<Key>

const WEB_SEARCH_ACTION = 'agent.web_search'

// The messages key of a proposal's status («ждёт решения»).
const statusKey = (p: ProposalCard) =>
  `proposal.status.${enumName(ProposalCardStatusSchema, p.status) || 'unknown'}` as Key

// The messages of one conversation and the turn streaming into it: tool call rows, the answer
// (markdown without remote images, links checked), its sources, and its plans as decision cards
// (the same card as on Home). In the panel (compact) a plan is a short card that links to the
// decision.
export function Conversation({
  sessionId,
  pending,
  compact,
}: {
  sessionId: string
  pending: Pending | null
  compact?: boolean
}) {
  const t = useT(messages)
  const errorText = useDescribeError(messages)
  const msgs = useQuery(ChatService.method.listMessages, { id: sessionId })
  const end = useRef<HTMLDivElement>(null)
  const live = pending?.sessionId === sessionId ? pending : null
  const count = msgs.data?.items.length ?? 0
  const liveLength = live ? live.text.length + live.tools.length : 0
  // biome-ignore lint/correctness/useExhaustiveDependencies: scroll whenever content grows
  useEffect(() => {
    end.current?.scrollIntoView?.({ block: 'end' })
  }, [count, liveLength])

  if (msgs.isPending) return <p className="muted small">{t('conv.loading')}</p>
  if (msgs.isError)
    return (
      <div className="notice error" role="alert">
        <span className="conv-error-text">
          {t('conv.error', { reason: errorText(msgs.error) })}
        </span>
        <button type="button" className="btn" onClick={() => void msgs.refetch()}>
          {t('conv.retry')}
        </button>
      </div>
    )
  const items = msgs.data.items
  return (
    <div className="stream" data-testid="chat-stream" aria-live="polite">
      {items.length === 0 && !live && <p className="muted">{t('intro')}</p>}
      {items.map((m) => (
        <MessageView key={m.id} t={t} m={m} compact={compact} />
      ))}
      {/* A refetch triggered by the session's own SSE event may already hold the stored
          question or answer; the streamed copy then steps aside. */}
      {live && !items.some((m) => m.id === live.questionId) && (
        <div className="msg me">{live.question}</div>
      )}
      {live && !items.some((m) => m.id === live.answerId) && (
        <>
          <div className="msg bot" data-testid="chat-pending">
            <ToolRows
              tools={live.tools}
              running={live.tools.filter((x) => !live.finished.includes(x.id))}
            />
            {live.text ? (
              <Markdown source={live.text} cite={() => undefined} />
            ) : (
              <span className="spinner" aria-hidden="true" />
            )}
          </div>
          {live.proposals.map((p) => (
            <ProposalView key={p.id} t={t} p={p} compact={compact} />
          ))}
        </>
      )}
      <div ref={end} />
    </div>
  )
}

function MessageView({ t, m, compact }: { t: T; m: ChatMessage; compact?: boolean | undefined }) {
  const docState = useDocState()
  if (m.role === MessageRole.USER) {
    return (
      <div className="msg me" data-testid="chat-msg-user">
        {m.content}
      </div>
    )
  }
  if (m.role === MessageRole.WEB) {
    return (
      <div className="msg web" data-testid="chat-msg-web">
        <div className="muted small">{t('web.title')}</div>
        <Markdown source={m.content} cite={() => undefined} />
      </div>
    )
  }
  const numbered = new Map(
    m.refs.map((r, i) => [`${r.kind}:${r.id}`.toLowerCase(), { r, n: i + 1 }]),
  )
  const cite: CitationLookup = (key) => {
    const hit = numbered.get(key)
    return hit ? { n: hit.n, title: hit.r.title, url: hit.r.url } : undefined
  }
  return (
    <>
      <div className="msg bot" data-testid="chat-msg-agent">
        <ToolRows tools={m.toolCalls} />
        <Markdown source={m.content} cite={cite} />
        {m.status !== MessageStatus.COMPLETE && (
          <p
            className={m.status === MessageStatus.FAILED ? 'notice error small' : 'muted small'}
            data-testid="chat-msg-status"
          >
            {m.status === MessageStatus.STOPPED ? t('message.stopped') : t('message.failed')}
            {m.errorCode && m.errorCode !== 'stopped' && `: ${errorCodeText(t, m.errorCode)}`}
          </p>
        )}
        {m.refs.length > 0 && (
          <nav className="sources" aria-label={t('sources.label')} data-testid="chat-sources">
            {m.refs.map((r, i) => (
              <Link
                key={`${r.kind}:${r.id}`}
                className="chip"
                to={r.url}
                state={r.url.startsWith('/papers/documents/') ? docState : undefined}
                title={r.title}
              >
                {i + 1} · {r.title}
              </Link>
            ))}
          </nav>
        )}
      </div>
      {m.proposals.map((p) => (
        <ProposalView key={p.id} t={t} p={p} compact={compact} />
      ))}
    </>
  )
}

const ERROR_CODES = ['budget_exceeded', 'step_limit', 'llm_error', 'unavailable'] as const

function errorCodeText(t: T, code: string): string {
  const known = (ERROR_CODES as readonly string[]).includes(code)
  return known ? t(`error.${code}` as Key) : code
}

// The tool calls of a turn as rows: name and what it was given; a call still waiting for its
// result runs, one that did not succeed failed.
export function ToolRows({ tools, running = [] }: { tools: ToolCall[]; running?: ToolCall[] }) {
  if (tools.length === 0) return null
  return (
    <div className="tools" data-testid="chat-tools">
      {tools.map((tc) => {
        const busy = running.some((r) => r.id === tc.id)
        return (
          <ToolCallRow
            key={tc.id}
            name={tc.name}
            {...(tc.label ? { detail: tc.label } : {})}
            state={busy ? 'running' : tc.ok ? 'done' : 'failed'}
          />
        )
      })}
    </div>
  )
}

// A plan of the turn: the decision card the queue shows (the server's diff, class, buttons). A
// web search keeps its own card, which shows the exact outgoing query.
function ProposalView({ t, p, compact }: { t: T; p: ProposalCard; compact?: boolean | undefined }) {
  if (p.kind === WEB_SEARCH_ACTION) return <WebSearchProposal t={t} p={p} />
  return <DecisionById t={t} p={p} compact={compact} />
}

function DecisionById({ t, p, compact }: { t: T; p: ProposalCard; compact?: boolean | undefined }) {
  const q = useQuery(ActionsService.method.getDecision, { id: p.id })
  const d = q.data?.decision
  if (!d) {
    return (
      <p
        className="muted small"
        data-testid="chat-proposal"
        data-status={enumName(ProposalCardStatusSchema, p.status)}
      >
        {p.summary ?? p.kind ?? t('proposal.label')} · {t(statusKey(p))}
      </p>
    )
  }
  return (
    <div
      className="chat-decision"
      data-testid="chat-proposal"
      data-status={enumName(ProposalCardStatusSchema, p.status)}
    >
      <DecisionCard decision={d} />
      {compact && (
        <ButtonLink href={links.decision(d.id)} variant="link" size="sm">
          {t('proposal.open')}
        </ButtonLink>
      )}
    </div>
  )
}

// A web search the agent asks for (§9.3): the exact query, decided like every plan through
// ActionsService (the author's approval or rejection; a plan decided meanwhile answers conflict).
function WebSearchProposal({ t, p }: { t: T; p: ProposalCard }) {
  const queryClient = useQueryClient()
  const errorText = useDescribeError(messages)
  const id = useId()
  const refresh = () => queryClient.invalidateQueries({ queryKey: svcKey(ChatService) })
  const approve = useMutation(ActionsService.method.approveDecision, { onSettled: refresh })
  const reject = useMutation(ActionsService.method.rejectDecision, { onSettled: refresh })
  const pending = approve.isPending || reject.isPending
  const failed = approve.error ?? reject.error
  const query = typeof p.params?.query === 'string' ? p.params.query : null
  const waiting = p.status === ProposalCardStatus.PROPOSED
  return (
    <section
      className="confirm"
      aria-labelledby={`${id}-h`}
      data-testid="chat-proposal"
      data-status={enumName(ProposalCardStatusSchema, p.status)}
    >
      <div className="head" id={`${id}-h`}>
        <span className={waiting ? 'chip amber' : 'chip'}>
          {waiting ? t('proposal.needs') : t(statusKey(p))}
        </span>
        {p.summary ?? p.kind ?? t('proposal.label')}
      </div>
      {query !== null && (
        <div className="query" data-testid="chat-proposal-query">
          {query}
        </div>
      )}
      {waiting && <p className="muted small hint">{t('proposal.webHint')}</p>}
      {waiting && (
        <div className="actions">
          <button
            type="button"
            className="btn pri"
            disabled={pending}
            onClick={() => approve.mutate({ id: p.id })}
            data-testid="chat-approve"
          >
            {t('proposal.approve')}
          </button>
          <button
            type="button"
            className="btn"
            disabled={pending}
            onClick={() => reject.mutate({ id: p.id })}
            data-testid="chat-reject"
          >
            {t('proposal.reject')}
          </button>
        </div>
      )}
      {failed && (
        <p className="notice error small" role="alert">
          {errorText(failed)}
        </p>
      )}
    </section>
  )
}
