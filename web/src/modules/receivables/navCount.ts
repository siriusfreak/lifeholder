import { useTransport } from '@connectrpc/connect-query'
import { useQuery } from '@tanstack/react-query'
import { useScope } from '../../app/scope.tsx'
import { receivablesCountKey } from './keys.ts'

// The tab's counter: proposals and overdue debts. The descriptors load with the first count, in
// the chunk of the page.
export function useAttentionCount(): number | undefined {
  const transport = useTransport()
  const { scope } = useScope()
  const q = useQuery({
    queryKey: receivablesCountKey(scope),
    queryFn: async () => (await import('./count.ts')).fetchAttentionCount(transport, scope),
  })
  return q.data
}
