// «Что это за списание?» (ARCHITECTURE.md §9.63): the comments panel a record's detail view hooks in
// with one line, and the CommentService helpers the comments page, the sidebar badge and Home's
// queue share.

export { CommentsSection, type CommentsSectionProps } from './CommentsSection.tsx'
export { commentsMessages } from './i18n.ts'
export {
  CommentService,
  type CommentSubject,
  type InboxItem,
  type Member,
  nameOf,
  splitMentions,
  subjectName,
} from './queries.ts'
