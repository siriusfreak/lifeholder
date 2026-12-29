import { QueryClient } from '@tanstack/react-query'
import { isFinalError } from '../api/rpcErrors.ts'

// Freshness comes from SSE invalidation, so focus refetching is off and data stays fresh for a while.
// Client errors (4xx, and their Connect codes) are final; only network/5xx failures and errors the
// catalogue marks retryable are retried.
export function createQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: 30_000,
        refetchOnWindowFocus: false,
        retry: (failureCount, error) => !isFinalError(error) && failureCount < 2,
      },
      mutations: { retry: false },
    },
  })
}
