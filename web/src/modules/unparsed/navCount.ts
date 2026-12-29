import { useTransport } from '@connectrpc/connect-query'
import { useQuery } from '@tanstack/react-query'
import { unparsedCountKey } from './keys.ts'

// The counter of «Не распознано». The descriptors load with the first count.
export function useUnparsedCount(): number | undefined {
  const transport = useTransport()
  return useQuery({
    queryKey: unparsedCountKey,
    queryFn: async () => (await import('./count.ts')).fetchUnparsedCount(transport),
  }).data
}
