import { useTransport } from '@connectrpc/connect-query'
import { useQuery } from '@tanstack/react-query'
import { useScope } from '../../app/scope.tsx'
import { subsCountKey } from './keys.ts'

// Sidebar counter: subscriptions the detector found that wait for confirmation. The shell asks
// for it on every page, so it runs from the main bundle; the generated descriptors load with the
// first count, in the chunk of the subscriptions pages.
export function useSuggestedCount(): number | undefined {
  const transport = useTransport()
  const { scope } = useScope()
  const q = useQuery({
    queryKey: subsCountKey(scope),
    queryFn: async () => (await import('./count.ts')).fetchSuggestedCount(transport, scope),
  })
  return q.data
}
