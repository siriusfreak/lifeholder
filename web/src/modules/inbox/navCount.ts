import { useTransport } from '@connectrpc/connect-query'
import { useQuery } from '@tanstack/react-query'
import { triageCountKey } from './keys.ts'

// The counter of «Почта» and «Входящие»: the caller's own classified mail waiting to be sorted.
// The descriptors load with the first count.
export function useTriageCount(): number | undefined {
  const transport = useTransport()
  return useQuery({
    queryKey: triageCountKey,
    queryFn: async () => (await import('./count.ts')).fetchTriageCount(transport),
  }).data
}
