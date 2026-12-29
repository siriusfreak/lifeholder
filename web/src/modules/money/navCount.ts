import { useTransport } from '@connectrpc/connect-query'
import { useQuery } from '@tanstack/react-query'
import { useScope } from '../../app/scope.tsx'
import { reviewCountKey } from './keys.ts'

// Sidebar counter of «Деньги» and the «На проверке» tab: everything the queue holds, the number its
// «Все» chip shows (review/queueSources.ts counts both). Never count a loaded page: it is capped.
//
// The shell asks for it on every page, so it runs from the main bundle; the counting code and the
// finance descriptors load with the first count instead, in the chunk the money pages share.
export function useReviewCount(): number | undefined {
  const transport = useTransport()
  const { scope } = useScope()
  const q = useQuery({
    queryKey: reviewCountKey(scope),
    queryFn: async () => (await import('./review/queueCount.ts')).fetchQueueCount(transport, scope),
  })
  return q.data
}
