import './comments.css'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { type FormEvent, useEffect, useId, useRef, useState } from 'react'
import { rpcKey, svcKey } from '../../api/rpcKeys.ts'
import {
  CloseCommentRequestRequestStatus,
  type Comment,
  type CommentRequest,
  CommentService,
  type Member,
  RequestKind,
  RequestStatus,
  type Thread,
} from '../../gen/lifeholder/comments/v1/comments_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { type CommentsKey, commentsMessages } from './i18n.ts'
import {
  at,
  type CommentSubject,
  mentionTag,
  nameOf,
  otherMembers,
  SUBJECT_KINDS,
  splitMentions,
} from './queries.ts'

type T = TFunction<CommentsKey>

const QUICK: readonly CommentsKey[] = [
  'quick.mine',
  'quick.notMine',
  'quick.subscription',
  'quick.refund',
]

type CloseStatus = 'done' | 'withdrawn'
const CLOSE: Readonly<Record<CloseStatus, CloseCommentRequestRequestStatus>> = {
  done: CloseCommentRequestRequestStatus.DONE,
  withdrawn: CloseCommentRequestRequestStatus.WITHDRAWN,
}

export interface CommentsSectionProps {
  kind: CommentSubject
  id: string
  // Heading level class of the host view (a drawer section or a side panel).
  headingClassName?: string
}

// CommentsSection is the one line a record's detail view adds for «Что это за списание?» (§9.63): the
// thread, a composer, «спросить» another member and the review assignment on a shared record, @mentions.
// The audience follows the record (shared → both, private → only its owner); the server decides.
export function CommentsSection({
  kind,
  id,
  headingClassName = 'drawer-sec',
}: CommentsSectionProps) {
  const t = useT(commentsMessages)
  const qc = useQueryClient()
  const errorText = useDescribeError(commentsMessages)
  const headingId = useId()
  const subject = { subjectKind: SUBJECT_KINDS[kind], subjectId: id }
  const q = useQuery(CommentService.method.getSubjectComments, subject)
  const unread = q.data?.threads.reduce((n, th) => n + th.unread, 0) ?? 0
  const read = useMutation(CommentService.method.readSubjectComments, {
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: rpcKey(CommentService.method.getCommentsSummary) })
      void qc.invalidateQueries({ queryKey: rpcKey(CommentService.method.getCommentsInbox) })
    },
  })
  const readMutate = read.mutate
  const subjectKind = subject.subjectKind
  // Opening the record reads its comments (the badge drops once the server has it).
  useEffect(() => {
    if (unread > 0) readMutate({ subjectKind, subjectId: id })
  }, [unread, readMutate, subjectKind, id])

  const refresh = () => qc.invalidateQueries({ queryKey: svcKey(CommentService) })

  if (q.isPending) {
    return (
      <section className="cmt" aria-labelledby={headingId} data-testid="comments">
        <h3 id={headingId} className={headingClassName}>
          {t('title')}
        </h3>
        <p className="muted small">{t('loading')}</p>
      </section>
    )
  }
  if (q.isError) {
    // A record the viewer cannot see is 404 like any other failure: say nothing about it.
    return (
      <section className="cmt" aria-labelledby={headingId} data-testid="comments">
        <h3 id={headingId} className={headingClassName}>
          {t('title')}
        </h3>
        <p className="muted small" role="alert">
          {t('error', { reason: errorText(q.error) })}
        </p>
      </section>
    )
  }
  const v = q.data
  const active = v.threads.find((th) => th.active)
  const others = v.threads.filter((th) => !th.active)
  const shared = v.audience === Visibility.HOUSEHOLD
  return (
    <section className="cmt" aria-labelledby={headingId} data-testid="comments">
      <div className="cmt-head">
        <h3 id={headingId} className={headingClassName}>
          {t('title')}
        </h3>
        {unread > 0 && (
          <span className="chip blue" data-testid="comments-unread">
            {t('unread', { n: unread })}
          </span>
        )}
        <span
          className={`chip cmt-audience ${shared ? 'gray' : 'priv'}`}
          data-testid="comments-audience"
        >
          {shared
            ? t(otherMembers(v.members).length > 1 ? 'lead.householdAll' : 'lead.household')
            : t('lead.private')}
        </span>
      </div>
      {active ? (
        <ThreadView t={t} thread={active} members={v.members} onChanged={refresh} />
      ) : (
        <p className="muted small">{t('empty')}</p>
      )}
      <Composer
        t={t}
        kind={kind}
        id={id}
        shared={shared}
        members={v.members}
        forMeQuestion={
          active?.requests.some(
            (r) => r.forMe && r.status === RequestStatus.OPEN && r.kind === RequestKind.QUESTION,
          ) ?? false
        }
        onChanged={refresh}
      />
      {others.map((th) => (
        <div key={th.id} className="cmt-old" data-testid="comments-readonly">
          <p className="muted xsmall">
            {th.visibility === Visibility.HOUSEHOLD ? t('readonly') : t('privateNotes')}
          </p>
          <ThreadView t={t} thread={th} members={v.members} onChanged={refresh} readOnly />
        </div>
      ))}
    </section>
  )
}

function ThreadView({
  t,
  thread,
  members,
  onChanged,
  readOnly = false,
}: {
  t: T
  thread: Thread
  members: readonly Member[]
  onChanged: () => void
  readOnly?: boolean
}) {
  const { fmt } = useLocale()
  const errorText = useDescribeError(commentsMessages)
  const who = (id: string) => nameOf(members, id, t('you'), t('partner'))
  const resolve = useMutation(CommentService.method.resolveCommentThread, { onSettled: onChanged })
  const close = useMutation(CommentService.method.closeCommentRequest, { onSettled: onChanged })
  const open = thread.requests.filter((r) => r.status === RequestStatus.OPEN)
  const readAt = thread.readAt ? at(thread.readAt).getTime() : undefined
  const err = resolve.error ?? close.error
  return (
    <div>
      {open.length > 0 && (
        <ul className="cmt-reqs" data-testid="comments-requests">
          {open.map((r) => (
            <RequestRow
              key={r.id}
              t={t}
              r={r}
              who={who}
              readOnly={readOnly}
              busy={close.isPending}
              onClose={(status) => close.mutate({ id: r.id, status: CLOSE[status] })}
            />
          ))}
        </ul>
      )}
      <ol className="cmt-list" data-testid="comments-list">
        {thread.comments.map((c) => (
          <CommentRow
            key={c.id}
            t={t}
            c={c}
            members={members}
            who={who}
            readOnly={readOnly}
            unread={!c.mine && (readAt === undefined || at(c.createdAt).getTime() > readAt)}
            onChanged={onChanged}
          />
        ))}
      </ol>
      {!readOnly && thread.comments.length > 0 && (
        <div className="cmt-resolve">
          {thread.resolvedAt ? (
            <>
              <span className="muted xsmall" data-testid="comments-resolved">
                {t('resolved', {
                  name: who(thread.resolvedBy ?? ''),
                  date: fmt.date(at(thread.resolvedAt)),
                })}
              </span>
              <button
                type="button"
                className="btn link"
                disabled={resolve.isPending}
                onClick={() => resolve.mutate({ id: thread.id, resolved: false })}
              >
                {t('reopen')}
              </button>
            </>
          ) : (
            <button
              type="button"
              className="btn ghost sm"
              data-testid="comments-resolve"
              disabled={resolve.isPending}
              onClick={() => resolve.mutate({ id: thread.id, resolved: true })}
            >
              ✓ {t('resolve')}
            </button>
          )}
        </div>
      )}
      {err && (
        <p className="notice error small" role="alert">
          {t('failed', { reason: errorText(err) })}
        </p>
      )}
    </div>
  )
}

function RequestRow({
  t,
  r,
  who,
  readOnly,
  busy,
  onClose,
}: {
  t: T
  r: CommentRequest
  who: (id: string) => string
  readOnly: boolean
  busy: boolean
  onClose: (status: CloseStatus) => void
}) {
  const question = r.kind === RequestKind.QUESTION
  const label = r.forMe
    ? t(question ? 'req.forMe.question' : 'req.forMe.review', { asker: who(r.askerId) })
    : t(question ? 'req.question' : 'req.review', { assignee: who(r.assigneeId) })
  return (
    <li
      className={`cmt-req${r.forMe ? ' for-me' : ''}`}
      data-testid={`comments-request-${question ? 'question' : 'review'}`}
    >
      <span className="cmt-req-label">{label}</span>
      <span className="chip amber xsmall">{t('req.open')}</span>
      {!readOnly && (
        <span className="cmt-req-acts">
          {(r.forMe || !question) && (
            <button
              type="button"
              className="btn ghost sm"
              disabled={busy}
              data-testid="comments-request-done"
              onClick={() => onClose('done')}
            >
              {question ? t('req.markDone') : t('req.reviewed')}
            </button>
          )}
          {r.mine && !r.forMe && (
            <button
              type="button"
              className="btn link"
              disabled={busy}
              data-testid="comments-request-withdraw"
              onClick={() => onClose('withdrawn')}
            >
              {t('req.withdraw')}
            </button>
          )}
        </span>
      )}
    </li>
  )
}

function CommentRow({
  t,
  c,
  members,
  who,
  readOnly,
  unread,
  onChanged,
}: {
  t: T
  c: Comment
  members: readonly Member[]
  who: (id: string) => string
  readOnly: boolean
  unread: boolean
  onChanged: () => void
}) {
  const { fmt } = useLocale()
  const errorText = useDescribeError(commentsMessages)
  const [editing, setEditing] = useState(false)
  const [draft, setDraft] = useState(c.body)
  const edit = useMutation(CommentService.method.editComment, {
    onSuccess: () => setEditing(false),
    onSettled: onChanged,
  })
  const remove = useMutation(CommentService.method.deleteComment, { onSettled: onChanged })
  const created = at(c.createdAt)
  return (
    <li
      className={`cmt-item${c.mine ? ' mine' : ''}${unread ? ' unread' : ''}`}
      data-testid="comment"
    >
      <div className="cmt-meta">
        <strong>{who(c.authorId)}</strong>
        <time className="muted xsmall" dateTime={created.toISOString()}>
          {fmt.dateTime(created)}
        </time>
        {c.editedAt && <span className="muted xsmall">· {t('edited')}</span>}
        {c.mine && !readOnly && !editing && (
          <span className="cmt-acts">
            <button type="button" className="btn link" onClick={() => setEditing(true)}>
              {t('edit')}
            </button>
            <button
              type="button"
              className="btn link"
              disabled={remove.isPending}
              data-testid="comment-delete"
              onClick={() => remove.mutate({ id: c.id })}
            >
              {t('delete')}
            </button>
          </span>
        )}
      </div>
      {editing ? (
        <form
          className="cmt-edit"
          onSubmit={(e) => {
            e.preventDefault()
            if (draft.trim()) edit.mutate({ id: c.id, body: draft })
          }}
        >
          <textarea
            aria-label={t('label')}
            value={draft}
            maxLength={2000}
            rows={2}
            onChange={(e) => setDraft(e.target.value)}
          />
          <div className="cmt-row">
            <button type="submit" className="btn pri sm" disabled={edit.isPending || !draft.trim()}>
              {t('save')}
            </button>
            <button type="button" className="btn ghost sm" onClick={() => setEditing(false)}>
              {t('cancel')}
            </button>
          </div>
        </form>
      ) : (
        <p className="cmt-body">
          {splitMentions(c.body, members).map((p, i) =>
            p.mention ? (
              // biome-ignore lint/suspicious/noArrayIndexKey: parts of one immutable text
              <mark key={i} className="cmt-mention">
                {p.text}
              </mark>
            ) : (
              // biome-ignore lint/suspicious/noArrayIndexKey: parts of one immutable text
              <span key={i}>{p.text}</span>
            ),
          )}
        </p>
      )}
      {(edit.error ?? remove.error) && (
        <p className="notice error small" role="alert">
          {t('failed', { reason: errorText(edit.error ?? remove.error) })}
        </p>
      )}
    </li>
  )
}

function Composer({
  t,
  kind,
  id,
  shared,
  members,
  forMeQuestion,
  onChanged,
}: {
  t: T
  kind: CommentSubject
  id: string
  shared: boolean
  members: readonly Member[]
  forMeQuestion: boolean
  onChanged: () => void
}) {
  const errorText = useDescribeError(commentsMessages)
  const [body, setBody] = useState('')
  const [reviewOpen, setReviewOpen] = useState(false)
  const [askOpen, setAskOpen] = useState(false)
  const ref = useRef<HTMLTextAreaElement>(null)
  // Whom a question can go to: every other member on a shared record. With one, the button names
  // them (a household of two); with several, it opens a choice by name.
  const others = shared ? otherMembers(members) : []
  const only = others.length === 1 ? others[0] : undefined
  const me = members.find((m) => m.me)
  const done = () => {
    setBody('')
    setReviewOpen(false)
    setAskOpen(false)
    onChanged()
  }
  const subject = { subjectKind: SUBJECT_KINDS[kind], subjectId: id }
  const posting = useMutation(CommentService.method.postComment, { onSuccess: done })
  const asking = useMutation(CommentService.method.openCommentRequest, { onSuccess: done })
  const post = (text: string) => posting.mutate({ ...subject, body: text })
  const ask = (k: RequestKind, assigneeId: string, note: string) =>
    asking.mutate({ ...subject, kind: k, assigneeId, ...(note ? { body: note } : {}) })
  const busy = posting.isPending || asking.isPending
  const text = body.trim()
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (text) post(text)
  }
  const insert = (s: string) => {
    setBody((b) => (b && !b.endsWith(' ') ? `${b} ${s} ` : `${b}${s} `))
    ref.current?.focus()
  }
  const reviewers = [...others, me].filter((m): m is Member => m !== undefined)
  const mentions = others.filter((m) => mentionTag(m) !== '')
  return (
    <form className="cmt-compose" onSubmit={submit} data-testid="comments-compose">
      {forMeQuestion && (
        <fieldset className="chips cmt-quick" aria-label={t('quick.label')}>
          {QUICK.map((k) => (
            <button
              key={k}
              type="button"
              className="chip gray"
              disabled={busy}
              onClick={() => post(t(k))}
            >
              {t(k)}
            </button>
          ))}
        </fieldset>
      )}
      <textarea
        ref={ref}
        aria-label={t('label')}
        placeholder={t('placeholder')}
        value={body}
        maxLength={2000}
        rows={2}
        data-testid="comments-input"
        onChange={(e) => setBody(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Enter' && (e.metaKey || e.ctrlKey) && text) {
            e.preventDefault()
            post(text)
          }
        }}
      />
      <div className="cmt-row">
        <button
          type="submit"
          className="btn pri sm"
          disabled={busy || !text}
          data-testid="comments-send"
        >
          {t('send')}
        </button>
        {only && (
          <button
            type="button"
            className="btn sm"
            disabled={busy || !text}
            title={t('askHint')}
            data-testid="comments-ask"
            onClick={() => ask(RequestKind.QUESTION, only.id, text)}
          >
            {t('ask', { name: only.name || t('partner') })}
          </button>
        )}
        {others.length > 1 && (
          <button
            type="button"
            className="btn sm"
            disabled={busy || !text}
            title={t('askHint')}
            aria-expanded={askOpen}
            data-testid="comments-ask"
            onClick={() => setAskOpen((o) => !o)}
          >
            {t('askMany')}
          </button>
        )}
        {mentions.map((m) => (
          <button
            key={m.id}
            type="button"
            className="btn ghost sm"
            aria-label={t('mention', { tag: mentionTag(m) })}
            onClick={() => insert(mentionTag(m))}
          >
            {mentions.length > 1 ? mentionTag(m) : '@'}
          </button>
        ))}
        {shared && reviewers.length > 0 && (
          <button
            type="button"
            className="btn ghost sm"
            aria-expanded={reviewOpen}
            data-testid="comments-review"
            onClick={() => setReviewOpen((o) => !o)}
          >
            {t('review')}
          </button>
        )}
      </div>
      {askOpen && others.length > 1 && (
        <fieldset className="cmt-row" aria-label={t('askTo')} data-testid="comments-ask-to">
          {others.map((m) => (
            <button
              key={m.id}
              type="button"
              className="btn sm"
              disabled={busy || !text}
              onClick={() => ask(RequestKind.QUESTION, m.id, text)}
            >
              {t('ask', { name: m.name || t('partner') })}
            </button>
          ))}
        </fieldset>
      )}
      {reviewOpen && (
        <div className="cmt-row" data-testid="comments-review-to">
          {reviewers.map((m) => (
            <button
              key={m.id}
              type="button"
              className="btn sm"
              disabled={busy}
              onClick={() => ask(RequestKind.REVIEW, m.id, text)}
            >
              {m.me ? t('reviewMe') : t('reviewTo', { name: m.name || t('partner') })}
            </button>
          ))}
        </div>
      )}
      {others.length > 0 && <p className="muted xsmall cmt-hint">{t('askHint')}</p>}
      {(posting.error ?? asking.error) && (
        <p className="notice error small" role="alert">
          {t('failed', { reason: errorText(posting.error ?? asking.error) })}
        </p>
      )}
    </form>
  )
}
