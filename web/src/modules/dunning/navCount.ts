import { useTransport } from '@connectrpc/connect-query'
import { useQuery } from '@tanstack/react-query'
import { dunningCountKey } from './keys.ts'

// The tab's counter: open court letters. The descriptors load with the first count.
export function useCourtCount(): number | undefined {
  const transport = useTransport()
  const q = useQuery({
    queryKey: dunningCountKey,
    queryFn: async () => (await import('./count.ts')).fetchCourtCount(transport),
  })
  return q.data
}
