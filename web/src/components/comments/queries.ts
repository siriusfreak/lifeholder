import { type Timestamp, timestampDate } from '@bufbuild/protobuf/wkt'
import {
  CommentService,
  type InboxItem,
  type Member,
  SubjectKind,
} from '../../gen/lifeholder/comments/v1/comments_pb.ts'

// «Что это за списание?» (ARCHITECTURE.md §9.63) on lifeholder.comments.v1.CommentService: the
// panel, the «Обсуждения» page, the sidebar badge and Home's queue call it with connect-query. The
// server scopes everything to the caller: other members' private records, their unread counts and
// mentions never reach this browser.

export type { InboxItem, Member }
export { CommentService }

// The records a comment can be on, as a host view names them (and the messages keys).
export type CommentSubject = 'transaction' | 'document' | 'subscription'

export const SUBJECT_KINDS: Readonly<Record<CommentSubject, SubjectKind>> = {
  transaction: SubjectKind.TRANSACTION,
  document: SubjectKind.DOCUMENT,
  subscription: SubjectKind.SUBSCRIPTION,
}

// subjectName is the messages key part of a subject kind ('' for an unknown one).
export function subjectName(kind: SubjectKind | undefined): CommentSubject | '' {
  for (const [name, k] of Object.entries(SUBJECT_KINDS))
    if (k === kind) return name as CommentSubject
  return ''
}

// The instant of a timestamp the server always sets; the epoch when it is missing.
export function at(ts: Timestamp | undefined): Date {
  return ts ? timestampDate(ts) : new Date(0)
}

// nameOf resolves a member id to what the thread shows: «Вы» for the viewer, else the name.
export function nameOf(
  members: readonly Member[],
  id: string,
  you: string,
  partner: string,
): string {
  const m = members.find((x) => x.id === id)
  if (!m) return partner
  if (m.me) return you
  return m.name || partner
}

// otherMembers are the household's members other than the viewer, in the thread's order: the people a
// question or a review can go to (ADR 0008 §6).
export function otherMembers(members: readonly Member[]): readonly Member[] {
  return members.filter((m) => !m.me)
}

// The @mention a member is written as: the first word of their name.
export function mentionTag(m: Pick<Member, 'name'>): string {
  const first = m.name.trim().split(/\s+/)[0] ?? ''
  return first ? `@${first}` : ''
}

// Splits a comment into text and @mentions of members, so the view can highlight them.
export function splitMentions(
  body: string,
  members: readonly Pick<Member, 'name'>[],
): { text: string; mention: boolean }[] {
  const tags = members
    .flatMap((m) => {
      const name = m.name.trim()
      const first = name.split(/\s+/)[0] ?? ''
      return [name, first].filter((x) => x !== '').map((x) => `@${x}`)
    })
    .sort((a, b) => b.length - a.length)
  if (tags.length === 0) return [{ text: body, mention: false }]
  const out: { text: string; mention: boolean }[] = []
  const lower = body.toLowerCase()
  let i = 0
  let start = 0
  while (i < body.length) {
    const tag = body[i] === '@' ? tags.find((t) => lower.startsWith(t.toLowerCase(), i)) : undefined
    const next = tag ? body.charAt(i + tag.length) : ''
    if (tag && !/[\p{L}\p{N}]/u.test(next)) {
      if (i > start) out.push({ text: body.slice(start, i), mention: false })
      out.push({ text: body.slice(i, i + tag.length), mention: true })
      i += tag.length
      start = i
      continue
    }
    i++
  }
  if (start < body.length) out.push({ text: body.slice(start), mention: false })
  return out
}
