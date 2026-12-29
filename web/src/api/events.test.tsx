import { createClient } from '@connectrpc/connect'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, renderHook } from '@testing-library/react'
import type { ReactNode } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { IdentityService } from '../gen/lifeholder/identity/v1/identity_pb.ts'
import { FakeEventSource, fakeEventSourceFactory } from '../test/fakeEventSource.ts'
import {
  backoffDelay,
  connectLiveEvents,
  createEventResolver,
  matchKind,
  type Timers,
  useLiveEvents,
} from './events.ts'
import { createTransport } from './transport.ts'

const sources = [
  {
    eventKinds: {
      'document.*': [['documents']],
      'shipment.delivered': [['shipments'], ['overview']],
    },
  },
  { eventKinds: { '*': [['overview']] } },
]

function seededClient() {
  const qc = new QueryClient()
  for (const key of [['documents', 'list', 'all'], ['shipments'], ['overview'], ['tax']]) {
    qc.setQueryData(key, 1)
  }
  return qc
}

const invalidated = (qc: QueryClient) =>
  qc
    .getQueryCache()
    .getAll()
    .filter((q) => q.state.isInvalidated)
    .map((q) => q.queryKey[0])
    .sort()

function manualTimers() {
  const pending: { fn: () => void; ms: number }[] = []
  const timers: Timers = {
    setTimeout: (fn, ms) => {
      pending.push({ fn, ms })
      return pending.length - 1
    },
    clearTimeout: () => undefined,
  }
  return { timers, pending }
}

describe('matchKind', () => {
  const cases: [string, string, boolean][] = [
    ['*', 'anything', true],
    ['document.*', 'document.created', true],
    ['document.*', 'documents.created', false],
    ['document.created', 'document.created', true],
    ['document.created', 'document.updated', false],
  ]
  for (const [pattern, kind, want] of cases) {
    it(`${pattern} ~ ${kind} = ${want}`, () => expect(matchKind(pattern, kind)).toBe(want))
  }
})

describe('createEventResolver', () => {
  it('collects query key prefixes from all manifests', () => {
    const resolve = createEventResolver(sources)
    expect(resolve('shipment.delivered')).toEqual([['shipments'], ['overview'], ['overview']])
    expect(resolve('document.created')).toEqual([['documents'], ['overview']])
  })
})

describe('backoffDelay', () => {
  it('doubles up to the cap', () => {
    expect([0, 1, 2, 3, 10].map((n) => backoffDelay(n, 1000, 5000))).toEqual([
      1000, 2000, 4000, 5000, 5000,
    ])
  })
})

describe('connectLiveEvents', () => {
  it('invalidates the queries mapped to an event kind by prefix (server "notice" frames)', () => {
    const qc = seededClient()
    const { factory, instances } = fakeEventSourceFactory()
    const stop = connectLiveEvents({
      queryClient: qc,
      resolve: createEventResolver([{ eventKinds: { 'document.*': [['documents']] } }]),
      createEventSource: factory,
    })
    instances[0]?.open()
    instances[0]?.emit('notice', {
      id: '0190-x',
      kind: 'document.created',
      subject_kind: 'document',
      subject_id: 'x',
    })
    expect(invalidated(qc)).toEqual(['documents'])
    instances[0]?.emit('notice', 'not json')
    instances[0]?.emit('message', { nope: 1 })
    expect(invalidated(qc)).toEqual(['documents'])
    stop()
    expect(instances[0]?.closed).toBe(true)
  })

  it('invalidates everything on reset', () => {
    const qc = seededClient()
    const { factory, instances } = fakeEventSourceFactory()
    connectLiveEvents({ queryClient: qc, resolve: () => [], createEventSource: factory })
    instances[0]?.emit('reset', '{}')
    expect(invalidated(qc)).toEqual(['documents', 'overview', 'shipments', 'tax'])
  })

  it('drops a notice replayed twice (overlap window) by its event id', () => {
    const qc = new QueryClient()
    const { factory, instances } = fakeEventSourceFactory()
    const resolve = vi.fn(() => [['documents']])
    connectLiveEvents({ queryClient: qc, resolve, createEventSource: factory })
    const n = { kind: 'document.created', subject_kind: 'document', subject_id: 'x' }
    instances[0]?.emit('notice', n, '0190-a')
    instances[0]?.emit('notice', n, '0190-a')
    instances[0]?.emit('notice', n, '0190-b')
    instances[0]?.emit('notice', n) // no id: never deduplicated
    expect(resolve).toHaveBeenCalledTimes(3)
  })

  it('reconnects with backoff, checks auth and refetches after a gap', () => {
    const qc = seededClient()
    const { factory, instances } = fakeEventSourceFactory()
    const { timers, pending } = manualTimers()
    const checkAuth = vi.fn(async () => undefined)
    const statuses: string[] = []
    connectLiveEvents({
      queryClient: qc,
      resolve: () => [],
      createEventSource: factory,
      checkAuth,
      timers,
      initialDelayMs: 100,
      maxDelayMs: 1000,
      onStatus: (s) => statuses.push(s),
    })
    instances[0]?.fail()
    expect(instances[0]?.closed).toBe(true)
    expect(checkAuth).toHaveBeenCalledTimes(1)
    expect(pending.map((p) => p.ms)).toEqual([100])

    pending[0]?.fn()
    expect(instances).toHaveLength(2)
    instances[1]?.fail()
    expect(pending.map((p) => p.ms)).toEqual([100, 200])

    pending[1]?.fn()
    expect(invalidated(qc)).toEqual([])
    instances[2]?.open()
    expect(invalidated(qc)).toEqual(['documents', 'overview', 'shipments', 'tax'])

    // A successful open resets the backoff.
    instances[2]?.fail()
    expect(pending.map((p) => p.ms)).toEqual([100, 200, 100])
    expect(statuses).toEqual([
      'connecting',
      'retrying',
      'connecting',
      'retrying',
      'connecting',
      'open',
      'retrying',
    ])
  })

  it('reloads the page when the stream fails because the session expired', async () => {
    const reload = vi.fn()
    const identity = createClient(
      IdentityService,
      createTransport({
        baseUrl: 'http://app.test',
        fetch: async () => new Response(null, { status: 401 }),
        reload,
      }),
    )
    const { factory, instances } = fakeEventSourceFactory()
    const { timers } = manualTimers()
    connectLiveEvents({
      queryClient: new QueryClient(),
      resolve: () => [],
      createEventSource: factory,
      checkAuth: () => identity.getMe({}),
      timers,
    })
    instances[0]?.fail()
    await vi.waitFor(() => expect(reload).toHaveBeenCalledTimes(1))
  })

  it('stops reconnecting after dispose', () => {
    const { factory, instances } = fakeEventSourceFactory()
    const { timers, pending } = manualTimers()
    const stop = connectLiveEvents({
      queryClient: new QueryClient(),
      resolve: () => [],
      createEventSource: factory,
      timers,
    })
    instances[0]?.fail()
    stop()
    pending[0]?.fn()
    expect(instances).toHaveLength(1)
  })
})

describe('useLiveEvents', () => {
  it('connects on mount, maps events from manifests and closes on unmount', () => {
    const qc = seededClient()
    const { factory, instances } = fakeEventSourceFactory()
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    )
    const { result, unmount } = renderHook(
      () => useLiveEvents({ sources, createEventSource: factory }),
      { wrapper },
    )
    expect(result.current).toBe('connecting')
    act(() => instances[0]?.open())
    expect(result.current).toBe('open')
    act(() => instances[0]?.emit('message', { kind: 'shipment.delivered' }))
    expect(invalidated(qc)).toEqual(['overview', 'shipments'])
    unmount()
    expect(instances[0]).toBeInstanceOf(FakeEventSource)
    expect(instances[0]?.closed).toBe(true)
  })

  it('does nothing without an EventSource implementation', () => {
    const qc = new QueryClient()
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    )
    const { result } = renderHook(() => useLiveEvents({ sources }), { wrapper })
    expect(result.current).toBe('connecting')
  })
})
