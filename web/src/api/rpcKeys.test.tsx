import { create } from '@bufbuild/protobuf'
import { TransportProvider, useQuery } from '@connectrpc/connect-query'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { EchoResponseSchema, EchoService } from '../test/echoService.ts'
import { fakeEventSourceFactory } from '../test/fakeEventSource.ts'
import { createTestTransport } from '../test/transport.ts'
import { connectLiveEvents, createEventResolver } from './events.ts'
import { rpcKey, serviceKey, svcKey } from './rpcKeys.ts'

const { getEcho } = EchoService.method

// A server whose answers count how often each method and item were asked for.
function countingServer() {
  const asked = new Map<string, number>()
  const transport = createTestTransport((router) =>
    router.service(EchoService, {
      getEcho: (req) => {
        const n = (asked.get(req.itemId) ?? 0) + 1
        asked.set(req.itemId, n)
        return create(EchoResponseSchema, { displayName: req.itemId, count: n })
      },
      setEcho: () => ({}),
    }),
  )
  return { transport, asked }
}

function Echo({ item }: { item: string }) {
  const q = useQuery(getEcho, { itemId: item })
  return <p>{q.data ? `${q.data.displayName}:${q.data.count}` : 'loading'}</p>
}

function renderEchoes(transport: ReturnType<typeof createTestTransport>) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={queryClient}>
      <TransportProvider transport={transport}>
        <Echo item="a" />
        <Echo item="b" />
      </TransportProvider>
    </QueryClientProvider>,
  )
  return queryClient
}

describe('svcKey and rpcKey', () => {
  it('are prefixes of the keys connect-query gives its queries', () => {
    expect(svcKey(EchoService)).toEqual([
      'connect-query',
      { serviceName: 'lh.test.v1.EchoService' },
    ])
    expect(serviceKey(EchoService.typeName)).toEqual(svcKey(EchoService))
    expect(rpcKey(getEcho)).toEqual([
      'connect-query',
      { serviceName: 'lh.test.v1.EchoService', methodName: 'GetEcho' },
    ])
    // Default values are left out of message keys, so a partial input stays a prefix.
    expect(rpcKey(getEcho, { itemId: 'a', pageSize: 0 })).toEqual([
      'connect-query',
      { serviceName: 'lh.test.v1.EchoService', methodName: 'GetEcho', input: { itemId: 'a' } },
    ])
  })

  it('route SSE notices to every query of the service', async () => {
    const { transport, asked } = countingServer()
    const queryClient = renderEchoes(transport)
    expect(await screen.findByText('a:1')).toBeInTheDocument()
    expect(await screen.findByText('b:1')).toBeInTheDocument()

    const { factory, instances } = fakeEventSourceFactory()
    const resolve = createEventResolver([
      { eventKinds: { 'echo.*': [['echo'], svcKey(EchoService)] } },
    ])
    const stop = connectLiveEvents({ queryClient, resolve, createEventSource: factory })
    instances[0]?.open()
    instances[0]?.emit('notice', { kind: 'echo.changed' })

    expect(await screen.findByText('a:2')).toBeInTheDocument()
    expect(await screen.findByText('b:2')).toBeInTheDocument()
    stop()
    expect(asked.get('a')).toBe(2)
  })

  it('narrow invalidation to one input', async () => {
    const { transport, asked } = countingServer()
    const queryClient = renderEchoes(transport)
    expect(await screen.findByText('a:1')).toBeInTheDocument()
    expect(await screen.findByText('b:1')).toBeInTheDocument()

    await queryClient.invalidateQueries({ queryKey: rpcKey(getEcho, { itemId: 'b' }) })
    expect(await screen.findByText('b:2')).toBeInTheDocument()
    await waitFor(() => expect(asked.get('b')).toBe(2))
    expect(asked.get('a')).toBe(1)
    expect(screen.getByText('a:1')).toBeInTheDocument()
  })
})
