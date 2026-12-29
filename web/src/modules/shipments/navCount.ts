import { useTransport } from '@connectrpc/connect-query'
import { useQuery } from '@tanstack/react-query'
import { overdueReturnsKey } from './keys.ts'

// The tab's counter: returns whose money is overdue. The descriptors load with the first count.
export function useOverdueReturns(): number | undefined {
  const transport = useTransport()
  const q = useQuery({
    queryKey: overdueReturnsKey,
    queryFn: async () => (await import('./count.ts')).fetchOverdueReturns(transport),
  })
  return q.data
}
