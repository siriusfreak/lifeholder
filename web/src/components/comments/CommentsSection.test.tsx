import type { MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { defineModule } from '../../app/module.ts'
import {
  CloseCommentRequestRequestStatus,
  CommentService,
  type GetSubjectCommentsResponseSchema,
  RequestKind,
  RequestStatus,
  SubjectKind,
  type ThreadSchema,
} from '../../gen/lifeholder/comments/v1/comments_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { meInEnglish, testSpouseId } from '../../test/identity.ts'
import { setupMswServer, testMe } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport } from '../../test/transport.ts'
import { CommentsSection } from './CommentsSection.tsx'
import { splitMentions } from './queries.ts'

setupMswServer()

type View = MessageInitShape<typeof GetSubjectCommentsResponseSchema>
type ThreadInit = MessageInitShape<typeof ThreadSchema>

const TX = '11111111-1111-4111-8111-111111111111'
const ME = testMe.id
const SPOUSE = testSpouseId
const members = [
  { id: ME, name: 'Вера', me: true },
  { id: SPOUSE, name: 'Олег', me: false },
]
const ts = (iso: string) => timestampFromDate(new Date(iso))

function Host() {
  return <CommentsSection kind="transaction" id={TX} />
}

const hostModule = defineModule({
  id: 'host',
  messages: defineMessages({ ru: { nav: 'Хост' }, en: { nav: 'Host' } }),
  navLabelKey: 'nav',
  icon: 'gear',
  hub: 'home',
  scope: 'household',
  order: 1,
  path: '/host',
  routes: [{ path: 'host', Component: Host }],
  eventKinds: {},
})

const thread: ThreadInit = {
  id: 'th1',
  visibility: Visibility.HOUSEHOLD,
  unread: 1,
  mine: false,
  active: true,
  readAt: ts('2026-11-20T10:00:00Z'),
  comments: [
    {
      id: 'c1',
      threadId: 'th1',
      authorId: SPOUSE,
      mine: false,
      body: 'Что это за списание, @Вера?',
      mentions: [ME],
      createdAt: ts('2026-11-21T10:00:00Z'),
    },
  ],
  requests: [
    {
      id: 'r1',
      threadId: 'th1',
      kind: RequestKind.QUESTION,
      askerId: SPOUSE,
      assigneeId: ME,
      status: RequestStatus.OPEN,
      createdAt: ts('2026-11-21T10:00:00Z'),
      forMe: true,
      mine: false,
    },
  ],
}

const sharedView = (over: Omit<View, '$typeName'> = {}): View => ({
  subject: {
    kind: SubjectKind.TRANSACTION,
    id: TX,
    title: 'AMZN',
    url: `/money?tx=${TX}`,
    visibility: Visibility.HOUSEHOLD,
  },
  audience: Visibility.HOUSEHOLD,
  members,
  threads: [thread],
  ...over,
})

const privateSubject = {
  kind: SubjectKind.TRANSACTION,
  id: TX,
  title: 'x',
  visibility: Visibility.PRIVATE,
}

describe('CommentsSection', () => {
  it('shows a shared thread, marks it read and answers with a quick reply', async () => {
    const reads: unknown[] = []
    let posted: unknown
    const transport = createTestTransport((r) =>
      r.service(CommentService, {
        getSubjectComments: (req) => {
          expect(req.subjectKind).toBe(SubjectKind.TRANSACTION)
          expect(req.subjectId).toBe(TX)
          return sharedView()
        },
        readSubjectComments: (req) => {
          reads.push({ kind: req.subjectKind, id: req.subjectId })
          return {}
        },
        postComment: (req) => {
          posted = { kind: req.subjectKind, id: req.subjectId, body: req.body }
          return {
            comment: { id: 'c2', threadId: 'th1', authorId: ME, mine: true, body: req.body },
          }
        },
      }),
    )
    const { user } = renderApp({ modules: [hostModule], path: '/host', transport })
    const panel = await screen.findByTestId('comments')
    expect(await within(panel).findByText('Олег спрашивает вас')).toBeInTheDocument()
    expect(within(panel).getByTestId('comments-audience')).toHaveTextContent('Видно вам обоим.')
    expect(within(panel).getByTestId('comments-unread')).toHaveTextContent('1')
    expect(within(panel).getByText('@Вера').tagName).toBe('MARK')
    // The spouse's comment after the thread was last read is marked unread.
    expect(within(panel).getByTestId('comment')).toHaveClass('unread')
    expect(within(panel).getByTestId('comments-request-question')).toBeInTheDocument()
    await waitFor(() => expect(reads).toEqual([{ kind: SubjectKind.TRANSACTION, id: TX }]))
    await user.click(within(panel).getByRole('button', { name: 'Это моя покупка' }))
    await waitFor(() =>
      expect(posted).toEqual({ kind: SubjectKind.TRANSACTION, id: TX, body: 'Это моя покупка' }),
    )
  })

  it('asks the other member with the typed question', async () => {
    let asked: unknown
    const transport = createTestTransport((r) =>
      r.service(CommentService, {
        getSubjectComments: () => sharedView({ threads: [] }),
        openCommentRequest: (req) => {
          asked = { kind: req.kind, assignee: req.assigneeId, body: req.body }
          return {}
        },
      }),
    )
    const { user } = renderApp({ modules: [hostModule], path: '/host', transport })
    const input = await screen.findByTestId('comments-input')
    expect(screen.getByTestId('comments-ask')).toBeDisabled()
    await user.type(input, 'Что это?')
    await user.click(screen.getByTestId('comments-ask'))
    await waitFor(() =>
      expect(asked).toEqual({ kind: RequestKind.QUESTION, assignee: SPOUSE, body: 'Что это?' }),
    )
  })

  it('asks one of several other members by name (a household of three)', async () => {
    const THIRD = '33333333-3333-4333-8333-333333333333'
    let asked: unknown
    const transport = createTestTransport((r) =>
      r.service(CommentService, {
        getSubjectComments: () =>
          sharedView({
            threads: [],
            members: [...members, { id: THIRD, name: 'Анна Ли', me: false }],
          }),
        openCommentRequest: (req) => {
          asked = { kind: req.kind, assignee: req.assigneeId, body: req.body }
          return {}
        },
      }),
    )
    const { user } = renderApp({ modules: [hostModule], path: '/host', transport })
    const input = await screen.findByTestId('comments-input')
    expect(screen.getByTestId('comments-audience')).toHaveTextContent('Видно всем в семье.')
    // One mention button per other member, named.
    expect(screen.getByRole('button', { name: 'Упомянуть @Олег' })).toHaveTextContent('@Олег')
    expect(screen.getByRole('button', { name: 'Упомянуть @Анна' })).toHaveTextContent('@Анна')
    await user.type(input, 'Чьё это?')
    const ask = screen.getByTestId('comments-ask')
    expect(ask).toHaveTextContent('Спросить…')
    await user.click(ask)
    const to = screen.getByTestId('comments-ask-to')
    expect(
      within(to)
        .getAllByRole('button')
        .map((b) => b.textContent),
    ).toEqual(['Спросить: Олег', 'Спросить: Анна Ли'])
    await user.click(within(to).getByRole('button', { name: 'Спросить: Анна Ли' }))
    await waitFor(() =>
      expect(asked).toEqual({ kind: RequestKind.QUESTION, assignee: THIRD, body: 'Чьё это?' }),
    )
    // The review goes to any member, the caller included.
    await user.click(screen.getByTestId('comments-review'))
    expect(
      within(screen.getByTestId('comments-review-to'))
        .getAllByRole('button')
        .map((b) => b.textContent),
    ).toEqual(['Проверит: Олег', 'Проверит: Анна Ли', 'Проверю сам(а)'])
  })

  it('assigns the review to a member without a note', async () => {
    let asked: unknown
    const transport = createTestTransport((r) =>
      r.service(CommentService, {
        getSubjectComments: () => sharedView({ threads: [] }),
        openCommentRequest: (req) => {
          asked = { kind: req.kind, assignee: req.assigneeId, body: req.body }
          return {}
        },
      }),
    )
    const { user } = renderApp({ modules: [hostModule], path: '/host', transport })
    await user.click(await screen.findByTestId('comments-review'))
    const to = screen.getByTestId('comments-review-to')
    await user.click(within(to).getByRole('button', { name: /Олег/ }))
    await waitFor(() =>
      expect(asked).toEqual({ kind: RequestKind.REVIEW, assignee: SPOUSE, body: undefined }),
    )
  })

  it('closes the request, resolves the thread and deletes an own comment', async () => {
    const calls: string[] = []
    const own: ThreadInit = {
      ...thread,
      unread: 0,
      comments: [{ id: 'c9', threadId: 'th1', authorId: ME, mine: true, body: 'Моё' }],
    }
    const transport = createTestTransport((r) =>
      r.service(CommentService, {
        getSubjectComments: () => sharedView({ threads: [own] }),
        closeCommentRequest: (req) => {
          calls.push(`close ${req.id} ${CloseCommentRequestRequestStatus[req.status]}`)
          return {}
        },
        resolveCommentThread: (req) => {
          calls.push(`resolve ${req.id} ${req.resolved}`)
          return {}
        },
        deleteComment: (req) => {
          calls.push(`delete ${req.id}`)
          return {}
        },
      }),
    )
    const { user } = renderApp({ modules: [hostModule], path: '/host', transport })
    await user.click(await screen.findByTestId('comments-request-done'))
    await user.click(screen.getByTestId('comments-resolve'))
    await user.click(screen.getByTestId('comment-delete'))
    await waitFor(() => expect(calls).toEqual(['close r1 DONE', 'resolve th1 true', 'delete c9']))
  })

  it('offers no question or review on a private record', async () => {
    meInEnglish()
    const transport = createTestTransport((r) =>
      r.service(CommentService, {
        getSubjectComments: () =>
          sharedView({ audience: Visibility.PRIVATE, subject: privateSubject, threads: [] }),
      }),
    )
    renderApp({ modules: [hostModule], path: '/host', locale: 'en', transport })
    expect(await screen.findByTestId('comments-audience')).toHaveTextContent(
      'A private note: the record is not shared, only you see it.',
    )
    expect(screen.queryByTestId('comments-ask')).not.toBeInTheDocument()
    expect(screen.queryByTestId('comments-review')).not.toBeInTheDocument()
  })

  it('keeps a thread of a record made private again read-only', async () => {
    const transport = createTestTransport((r) =>
      r.service(CommentService, {
        getSubjectComments: () =>
          sharedView({
            audience: Visibility.PRIVATE,
            subject: privateSubject,
            threads: [{ ...thread, active: false }],
          }),
        readSubjectComments: () => ({}),
      }),
    )
    renderApp({ modules: [hostModule], path: '/host', transport })
    const ro = await screen.findByTestId('comments-readonly')
    expect(within(ro).getByText(/Запись больше не общая/)).toBeInTheDocument()
    expect(within(ro).queryByTestId('comments-request-done')).not.toBeInTheDocument()
    expect(within(ro).queryByTestId('comments-resolve')).not.toBeInTheDocument()
  })
})

describe('splitMentions', () => {
  it('marks members named with @ and nothing else', () => {
    expect(splitMentions('Hi @Олег, mail@x.de @Олегович', members)).toEqual([
      { text: 'Hi ', mention: false },
      { text: '@Олег', mention: true },
      { text: ', mail@x.de @Олегович', mention: false },
    ])
  })
})
