import { useQuery } from '@connectrpc/connect-query'
import { CommentService } from '../../gen/lifeholder/comments/v1/comments_pb.ts'

// Sidebar badge of «Обсуждения»: threads with unread comments or an open question or review for the
// viewer (the server counts the caller's own only).
export function useCommentsCount(): number | undefined {
  const q = useQuery(CommentService.method.getCommentsSummary, {})
  return q.data?.threads
}
