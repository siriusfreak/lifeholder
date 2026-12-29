import type { EventSourceFactory, EventSourceLike } from '../api/events.ts'

// Controllable stand-in for EventSource (jsdom has none): tests drive open/message/error by hand.
export class FakeEventSource implements EventSourceLike {
  onopen: ((ev: Event) => unknown) | null = null
  onerror: ((ev: Event) => unknown) | null = null
  closed = false
  private listeners = new Map<string, ((ev: MessageEvent) => void)[]>()

  constructor(readonly url: string) {}

  addEventListener(type: string, listener: (ev: MessageEvent) => void) {
    this.listeners.set(type, [...(this.listeners.get(type) ?? []), listener])
  }

  close() {
    this.closed = true
  }

  open() {
    this.onopen?.(new Event('open'))
  }

  // lastEventId is what the server's SSE "id:" line becomes in the browser.
  emit(type: string, data: unknown, lastEventId = '') {
    const ev = new MessageEvent(type, {
      data: typeof data === 'string' ? data : JSON.stringify(data),
      lastEventId,
    })
    for (const l of this.listeners.get(type) ?? []) l(ev)
  }

  fail() {
    this.onerror?.(new Event('error'))
  }
}

export function fakeEventSourceFactory(): {
  factory: EventSourceFactory
  instances: FakeEventSource[]
} {
  const instances: FakeEventSource[] = []
  return {
    instances,
    factory: (url) => {
      const es = new FakeEventSource(url)
      instances.push(es)
      return es
    },
  }
}
