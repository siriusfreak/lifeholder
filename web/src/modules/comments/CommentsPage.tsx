import '../../components/comments/comments.css'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useQuery } from '@connectrpc/connect-query'
import { useState } from 'react'
import { Link } from 'react-router'
import {
  CommentService,
  type InboxItem,
  nameOf,
  subjectName,
} from '../../components/comments/index.ts'
import { RequestKind } from '../../gen/lifeholder/comments/v1/comments_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { PageHeader } from '../../ui/PageHeader.tsx'
import { messages } from './i18n.ts'

type Filter = 'all' | 'forMe' | 'unread' | 'mine'
const FILTERS: readonly Filter[] = ['all', 'forMe', 'unread', 'mine']

function matches(it: InboxItem, f: Filter): boolean {
  switch (f) {
    case 'forMe':
      return it.forMe.length > 0 || it.mentioned
    case 'unread':
      return it.unread > 0
    case 'mine':
      return it.byMe.length > 0
  }
  return true
}

// «Обсуждения» (§9.63): every visible thread with activity, unread first; each opens its record,
// where the comments panel answers. The other member's private records never appear (the server
// leaves them out).
export function CommentsPage() {
  const t = useT(messages)
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const [filter, setFilter] = useState<Filter>('all')
  const q = useQuery(CommentService.method.getCommentsInbox, {})
  const items = q.data?.items ?? []
  const members = q.data?.members ?? []
  const who = (id: string) => nameOf(members, id, t('you'), t('partner'))
  const shown = items.filter((it) => matches(it, filter))
  return (
    <div className="comments-page" data-testid="comments-page">
      <PageHeader title={t('page.title')} />
      <p className="muted small cmt-page-lead">{t('page.lead')}</p>
      <p className="muted xsmall cmt-page-lead" data-testid="comments-law">
        {t('page.law')}
      </p>
      <fieldset className="chips" aria-label={t('filter.label')}>
        {FILTERS.map((f) => (
          <button
            key={f}
            type="button"
            className={`chip ${filter === f ? 'blue' : 'gray'}`}
            aria-pressed={filter === f}
            data-testid={`comments-filter-${f}`}
            onClick={() => setFilter(f)}
          >
            {t(`filter.${f}`)}
            {f !== 'all' && ` · ${items.filter((it) => matches(it, f)).length}`}
          </button>
        ))}
      </fieldset>
      {q.isPending && <p className="muted">{t('loading')}</p>}
      {q.isError && (
        <div className="notice error" role="alert">
          {t('error', { reason: errorText(q.error) })}
        </div>
      )}
      {q.isSuccess && items.length === 0 && <p className="muted">{t('empty')}</p>}
      {q.isSuccess && items.length > 0 && shown.length === 0 && (
        <p className="muted">{t('emptyFilter')}</p>
      )}
      <ul className="cmt-list" data-testid="comments-inbox">
        {shown.map((it) => {
          const kind = subjectName(it.subject?.kind)
          return (
            <li
              key={it.thread?.id}
              className={`cmt-item${it.unread > 0 ? ' unread' : ''}`}
              data-testid="comments-inbox-item"
            >
              <div className="cmt-meta">
                {kind && <span className="muted xsmall">{t(`kind.${kind}`)}</span>}
                <Link
                  to={it.subject?.url ?? ''}
                  className="cmt-subject"
                  data-testid="comments-inbox-link"
                >
                  <strong>{it.subject?.title || t('open')}</strong>
                </Link>
                {it.thread?.visibility === Visibility.PRIVATE && (
                  <span className="chip priv xsmall">{t('private')}</span>
                )}
                {it.unread > 0 && (
                  <span className="chip blue xsmall">{t('unread', { n: it.unread })}</span>
                )}
                {it.mentioned && <span className="chip blue xsmall">{t('mentioned')}</span>}
                {it.thread?.resolvedAt && <span className="chip gray xsmall">{t('resolved')}</span>}
              </div>
              {it.forMe.map((r) => (
                <p key={r.id} className="cmt-req for-me" data-testid="comments-inbox-forme">
                  {t(r.kind === RequestKind.QUESTION ? 'forMe.question' : 'forMe.review', {
                    asker: who(r.askerId),
                  })}
                </p>
              ))}
              {it.byMe.map((r) => (
                <p key={r.id} className="muted xsmall cmt-byme">
                  {t(r.kind === RequestKind.QUESTION ? 'byMe.question' : 'byMe.review', {
                    assignee: who(r.assigneeId),
                  })}
                </p>
              ))}
              {it.last && (
                <p className="cmt-body">
                  <strong>{who(it.last.authorId)}:</strong> {it.last.body}
                  <span className="muted xsmall">
                    {' '}
                    · {it.last.createdAt && `${fmt.dateTime(timestampDate(it.last.createdAt))} · `}
                    {t('count', { n: it.count })}
                  </span>
                </p>
              )}
            </li>
          )
        })}
      </ul>
    </div>
  )
}
