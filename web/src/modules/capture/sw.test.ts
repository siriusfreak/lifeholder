import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { fakeIndexedDB } from './fakeIdb.ts'
import { INBOX_DB, shareInbox } from './inbox.ts'
import { indexedDbOutbox, outboxDbName } from './outbox.ts'

type Handler = (e: unknown) => void

// The worker (src/sw.ts) is loaded into the test window with a fake IndexedDB; its listeners are
// captured and called with fake events.
const handlers = new Map<string, Handler>()
const idb = fakeIndexedDB()

beforeAll(async () => {
  vi.stubGlobal('indexedDB', idb)
  const add = vi.spyOn(window, 'addEventListener').mockImplementation(((
    type: string,
    fn: Handler,
  ) => {
    handlers.set(type, fn)
  }) as typeof window.addEventListener)
  await import('../../sw.ts')
  add.mockRestore()
})

afterEach(() => {
  vi.useRealTimers()
})

function fetchEvent(request: Request) {
  let response: Promise<Response> | Response | undefined
  const waits: Promise<unknown>[] = []
  return {
    event: {
      request,
      respondWith: (r: Promise<Response> | Response) => {
        response = r
      },
      waitUntil: (p: Promise<unknown>) => waits.push(p),
    },
    response: () => response,
    waits,
  }
}

describe('share-target worker', () => {
  it('stores shared files in the inbox and redirects to /capture', async () => {
    const form = new FormData()
    form.append('title', 'Rechnung')
    form.append('files', new File(['%PDF-1.7'], 'rechnung.pdf', { type: 'application/pdf' }))
    const req = new Request(`${window.location.origin}/capture/share`, {
      method: 'POST',
      body: form,
    })
    const f = fetchEvent(req)
    handlers.get('fetch')?.(f.event)
    const res = await f.response()
    expect(res?.status).toBe(303)
    const location = res?.headers.get('Location') ?? ''
    expect(location).toMatch(/^\/capture\?share=/)
    const items = (await shareInbox(idb)?.list()) ?? []
    expect(items).toHaveLength(1)
    expect(items[0]?.title).toBe('Rechnung')
    expect(items[0]?.files[0]?.name).toBe('rechnung.pdf')
    expect(location).toBe(`/capture?share=${items[0]?.id}`)
  })

  it('refuses a share another web site posted', async () => {
    const before = (await shareInbox(idb)?.list())?.length ?? 0
    for (const init of [
      { referrer: 'https://evil.example/page' },
      { headers: { 'Sec-Fetch-Site': 'cross-site' } },
    ]) {
      const form = new FormData()
      form.append('files', new File(['%PDF-1.7'], 'fake-invoice.pdf', { type: 'application/pdf' }))
      const req = new Request(`${window.location.origin}/capture/share`, {
        method: 'POST',
        body: form,
        ...init,
      })
      const f = fetchEvent(req)
      handlers.get('fetch')?.(f.event)
      expect((await f.response())?.headers.get('Location')).toBe('/capture?shared=foreign')
    }
    expect((await shareInbox(idb)?.list())?.length ?? 0).toBe(before)
  })

  it('says when nothing usable was shared', async () => {
    const req = new Request(`${window.location.origin}/capture/share`, {
      method: 'POST',
      body: new FormData(),
    })
    const f = fetchEvent(req)
    handlers.get('fetch')?.(f.event)
    expect((await f.response())?.headers.get('Location')).toBe('/capture?shared=empty')
  })

  it('leaves every other request alone', () => {
    const f = fetchEvent(new Request(`${window.location.origin}/api/settle`))
    handlers.get('fetch')?.(f.event)
    expect(f.response()).toBeUndefined()
    expect(f.waits).toHaveLength(0)
    const other = fetchEvent(
      new Request('https://elsewhere.example/capture/share', { method: 'POST' }),
    )
    handlers.get('fetch')?.(other.event)
    expect(other.response()).toBeUndefined()
  })

  it('clears the inbox, every outbox and the cash queue on sign-out', async () => {
    // A shared photo filed as cash while offline waits in the cash module's queue.
    await new Promise<void>((resolve) => {
      const open = idb.open('lifeholder-cash:user-a', 1)
      open.onupgradeneeded = () => open.result.createObjectStore('queue', { keyPath: 'client_id' })
      open.onsuccess = () => resolve()
    })
    expect(idb.dbs.has('lifeholder-cash:user-a')).toBe(true)
    await indexedDbOutbox('user-a', idb)?.put({
      key: 'cap-1',
      kind: 'document',
      name: 'a.jpg',
      type: 'image/jpeg',
      blob: new Blob(['x']),
      queued_at: 1,
      attempts: 0,
    })
    expect(idb.dbs.has(outboxDbName('user-a'))).toBe(true)
    expect(idb.dbs.has(INBOX_DB)).toBe(true)
    const f = fetchEvent(new Request(`${window.location.origin}/oauth2/logout`))
    handlers.get('fetch')?.(f.event)
    expect(f.response()).toBeUndefined()
    await Promise.all(f.waits)
    expect(idb.dbs.has(outboxDbName('user-a'))).toBe(false)
    expect(idb.dbs.has(INBOX_DB)).toBe(false)
    expect(idb.dbs.has('lifeholder-cash:user-a')).toBe(false)
  })

  it.each(['/auth/logout', '/oauth2/sign_out'])(
    'clears the inbox on sign-out at %s too',
    async (p) => {
      await new Promise<void>((resolve) => {
        const open = idb.open(INBOX_DB, 1)
        open.onupgradeneeded = () => open.result.createObjectStore('items', { keyPath: 'id' })
        open.onsuccess = () => resolve()
      })
      expect(idb.dbs.has(INBOX_DB)).toBe(true)
      const f = fetchEvent(new Request(`${window.location.origin}${p}`))
      handlers.get('fetch')?.(f.event)
      await Promise.all(f.waits)
      expect(idb.dbs.has(INBOX_DB)).toBe(false)
    },
  )

  it('activates at once', () => {
    expect(handlers.has('install')).toBe(true)
    expect(handlers.has('activate')).toBe(true)
  })
})
