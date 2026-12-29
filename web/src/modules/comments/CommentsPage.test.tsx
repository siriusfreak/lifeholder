import type { MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { screen, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import {
  CommentService,
  type GetCommentsInboxResponseSchema,
  RequestKind,
  RequestStatus,
  SubjectKind,
} from '../../gen/lifeholder/comments/v1/comments_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { meInEnglish, testSpouseId } from '../../test/identity.ts'
import { setupMswServer, testMe } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport } from '../../test/transport.ts'
import decisionsModule from '../decisions/index.ts'
import commentsModule from './index.ts'

setupMswServer()

const ME = testMe.id
const SPOUSE = testSpouseId
const at = timestampFromDate(new Date('2026-11-21T10:00:00Z'))

const inbox: MessageInitShape<typeof GetCommentsInboxResponseSchema> = {
  members: [
    { id: ME, name: 'Вера', me: true },
    { id: SPOUSE, name: 'Олег', me: false },
  ],
  items: [
    {
      thread: { id: 't1', visibility: Visibility.HOUSEHOLD, unread: 2, mine: false },
      subject: {
        kind: SubjectKind.TRANSACTION,
        id: 'x1',
        title: 'AMZN Mktp DE',
        url: '/money?tx=x1',
        visibility: Visibility.HOUSEHOLD,
      },
      last: {
        id: 'c1',
        threadId: 't1',
        authorId: SPOUSE,
        mine: false,
        body: 'Что это за списание?',
        createdAt: at,
      },
      count: 2,
      unread: 2,
      mentioned: false,
      forMe: [
        {
          id: 'r1',
          threadId: 't1',
          kind: RequestKind.QUESTION,
          askerId: SPOUSE,
          assigneeId: ME,
          status: RequestStatus.OPEN,
          createdAt: at,
          forMe: true,
          mine: false,
        },
      ],
    },
    {
      thread: { id: 't2', visibility: Visibility.PRIVATE, unread: 0, mine: true },
      subject: {
        kind: SubjectKind.DOCUMENT,
        id: 'd1',
        title: 'Arztrechnung',
        url: '/documents/d1',
        visibility: Visibility.PRIVATE,
      },
      count: 1,
      unread: 0,
      mentioned: false,
    },
  ],
}

describe('CommentsPage', () => {
  it('lists threads with the requests for me and filters them; the badge counts', async () => {
    const transport = createTestTransport((r) =>
      r.service(CommentService, {
        getCommentsInbox: () => inbox,
        getCommentsSummary: () => ({ threads: 1, unread: 2, forMe: 1, mentioned: 0 }),
      }),
    )
    const { user } = renderApp({
      modules: [decisionsModule, commentsModule],
      path: '/comments',
      transport,
    })
    const list = await screen.findByTestId('comments-inbox')
    expect(await within(list).findAllByTestId('comments-inbox-item')).toHaveLength(2)
    expect(within(list).getByTestId('comments-inbox-forme')).toHaveTextContent(
      'Олег спрашивает вас',
    )
    expect(within(list).getByRole('link', { name: 'AMZN Mktp DE' })).toHaveAttribute(
      'href',
      '/money?tx=x1',
    )
    expect(within(list).getAllByTestId('comments-inbox-item')[1]).toHaveTextContent('личное')
    expect(screen.getByTestId('comments-law')).toHaveTextContent('§1357 Abs. 1, 3 BGB')
    // Not «whoever paid»: the transaction is concluded for the family's appropriate needs, not while living apart.
    expect(screen.getByTestId('comments-law')).toHaveTextContent('раздельного проживания')
    expect(screen.getByTestId('comments-law')).not.toHaveTextContent('кто бы ни платил')
    await user.click(screen.getByTestId('comments-filter-forMe'))
    expect(within(list).getAllByTestId('comments-inbox-item')).toHaveLength(1)
    await user.click(screen.getByTestId('comments-filter-mine'))
    expect(screen.getByText('Здесь пусто.')).toBeInTheDocument()
    // The tab counts the threads; Главная's badge counts its queue, which already lists the one
    // addressed to the viewer, so «Обсуждения» does not add to it (1, not 2).
    expect(await screen.findByTestId('hub-tab-comments:comments')).toHaveTextContent('1')
    expect(await screen.findByTestId('hub-count-home')).toHaveTextContent(/^1$/)
  })

  it('speaks English', async () => {
    meInEnglish()
    renderApp({ modules: [commentsModule], path: '/comments', locale: 'en' })
    expect(await screen.findByText(/No discussions yet/)).toBeInTheDocument()
  })
})
