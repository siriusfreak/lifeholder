import { type QueryClient, type QueryKey, useQueryClient } from '@tanstack/react-query'
import { useEffect, useMemo, useState } from 'react'

// Server push (ARCHITECTURE.md §9.2): the hub sends {kind, subject_kind, subject_id} only, never
// payloads; the UI reacts by invalidating the queries that module manifests map that kind to.

export interface LiveNotice {
  kind: string
  subject_kind?: string
  subject_id?: string
}

// The subset of EventSource we use, so tests can pass a fake.
export interface EventSourceLike {
  onopen: ((ev: Event) => unknown) | null
  onerror: ((ev: Event) => unknown) | null
  addEventListener(type: string, listener: (ev: MessageEvent) => void): void
  close(): void
}
export type EventSourceFactory = (url: string) => EventSourceLike

export const EVENTS_URL = '/api/events/stream'

export interface EventKindSource {
  // event kind or pattern ('document.created', 'document.*', '*') -> query key prefixes
  readonly eventKinds: Readonly<Record<string, readonly QueryKey[]>>
}

export type EventResolver = (kind: string) => QueryKey[]

export function createEventResolver(sources: readonly EventKindSource[]): EventResolver {
  const routes = sources.flatMap((s) => Object.entries(s.eventKinds))
  return (kind) => {
    const out: QueryKey[] = []
    for (const [pattern, keys] of routes) {
      if (matchKind(pattern, kind)) out.push(...keys)
    }
    return out
  }
}

export function matchKind(pattern: string, kind: string): boolean {
  if (pattern === '*') return true
  if (pattern.endsWith('.*')) return kind.startsWith(pattern.slice(0, -1))
  return pattern === kind
}

export type LiveStatus = 'connecting' | 'open' | 'retrying'

export interface Timers {
  setTimeout(fn: () => void, ms: number): unknown
  clearTimeout(handle: unknown): void
}

export interface LiveEventsOptions {
  queryClient: QueryClient
  resolve: EventResolver
  createEventSource: EventSourceFactory
  // Called after a failed connection. EventSource hides the HTTP status, so this does a normal API
  // request; the API client reloads the page when that answers 401 / redirect (expired session).
  checkAuth?: (() => Promise<unknown>) | undefined
  url?: string
  initialDelayMs?: number
  maxDelayMs?: number
  onStatus?: (status: LiveStatus) => void
  // Every notice after its queries were invalidated (a toast, a highlight).
  onNotice?: (notice: LiveNotice) => void
  timers?: Timers
}

const defaultTimers: Timers = {
  setTimeout: (fn, ms) => globalThis.setTimeout(fn, ms),
  clearTimeout: (h) => globalThis.clearTimeout(h as ReturnType<typeof globalThis.setTimeout>),
}

// How many recent event ids the client remembers for de-duplication.
const SEEN_LIMIT = 512

export function backoffDelay(attempt: number, initialMs: number, maxMs: number): number {
  return Math.min(maxMs, initialMs * 2 ** attempt)
}

// Opens the stream and keeps it open with exponential backoff. Returns a disposer.
export function connectLiveEvents(opts: LiveEventsOptions): () => void {
  const {
    queryClient,
    resolve,
    createEventSource,
    checkAuth,
    url = EVENTS_URL,
    initialDelayMs = 1000,
    maxDelayMs = 30_000,
    onStatus,
    onNotice,
    timers = defaultTimers,
  } = opts

  let source: EventSourceLike | null = null
  let timer: unknown = null
  let attempt = 0
  let missedEvents = false
  let stopped = false

  // Replays re-send a short overlap window (events committed out of id order), so the same
  // notice can arrive twice; a bounded memory of recent ids drops the repeats.
  const seen = new Set<string>()
  const onMessage = (ev: MessageEvent) => {
    const id = ev.lastEventId
    if (id) {
      if (seen.has(id)) return
      seen.add(id)
      if (seen.size > SEEN_LIMIT) {
        const oldest = seen.values().next().value
        if (oldest !== undefined) seen.delete(oldest)
      }
    }
    const notice = parseNotice(ev.data)
    if (!notice) return
    for (const queryKey of resolve(notice.kind)) {
      void queryClient.invalidateQueries({ queryKey })
    }
    onNotice?.(notice)
  }

  // The server could not replay from Last-Event-ID (or restarted): everything may be stale.
  const onReset = () => {
    void queryClient.invalidateQueries()
  }

  const connect = () => {
    if (stopped) return
    timer = null
    onStatus?.('connecting')
    const es = createEventSource(url)
    source = es
    es.onopen = () => {
      attempt = 0
      // We recreated the EventSource ourselves, so the browser's Last-Event-ID replay is lost;
      // refetching is cheap for a two-person household and guarantees nothing was missed.
      if (missedEvents) {
        missedEvents = false
        void queryClient.invalidateQueries()
      }
      onStatus?.('open')
    }
    es.onerror = () => {
      es.close()
      if (source === es) source = null
      if (stopped) return
      missedEvents = true
      onStatus?.('retrying')
      if (checkAuth) void checkAuth().catch(() => undefined)
      const delay = backoffDelay(attempt, initialDelayMs, maxDelayMs)
      attempt++
      timer = timers.setTimeout(connect, delay)
    }
    // The hub names its frames "notice" (events.StreamHandler); "message" is kept for frames
    // without an event name.
    es.addEventListener('notice', onMessage)
    es.addEventListener('message', onMessage)
    es.addEventListener('reset', onReset)
  }

  connect()

  return () => {
    stopped = true
    if (timer !== null) timers.clearTimeout(timer)
    source?.close()
    source = null
  }
}

function parseNotice(data: unknown): LiveNotice | null {
  if (typeof data !== 'string') return null
  try {
    const v: unknown = JSON.parse(data)
    if (typeof v === 'object' && v !== null && typeof (v as LiveNotice).kind === 'string') {
      return v as LiveNotice
    }
  } catch {
    // Ignore malformed frames (keep-alive comments never reach here; anything else is a bug server-side).
  }
  return null
}

// Listeners of the shell's one stream: what reacts to a notice beyond refetching (the toast of
// a run an agent applied). Returns the unsubscribe.
const noticeListeners = new Set<(n: LiveNotice) => void>()

export function subscribeNotices(fn: (n: LiveNotice) => void): () => void {
  noticeListeners.add(fn)
  return () => {
    noticeListeners.delete(fn)
  }
}

export function emitNotice(n: LiveNotice): void {
  for (const fn of noticeListeners) fn(n)
}

export const browserEventSource: EventSourceFactory | undefined =
  typeof EventSource === 'undefined' ? undefined : (url) => new EventSource(url)

export interface UseLiveEventsOptions {
  sources: readonly EventKindSource[]
  createEventSource?: EventSourceFactory | undefined
  checkAuth?: (() => Promise<unknown>) | undefined
  url?: string
}

// Keeps one stream open for the lifetime of the shell; status drives the offline notice.
export function useLiveEvents({
  sources,
  createEventSource,
  checkAuth,
  url,
}: UseLiveEventsOptions): LiveStatus {
  const queryClient = useQueryClient()
  const [status, setStatus] = useState<LiveStatus>('connecting')
  const resolve = useMemo(() => createEventResolver(sources), [sources])

  useEffect(() => {
    if (!createEventSource) return undefined
    return connectLiveEvents({
      queryClient,
      resolve,
      createEventSource,
      checkAuth,
      ...(url ? { url } : {}),
      onStatus: setStatus,
      onNotice: emitNotice,
    })
  }, [queryClient, resolve, createEventSource, checkAuth, url])

  return status
}
