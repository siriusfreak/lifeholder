import { describe, expect, it, vi } from 'vitest'
import { ApiError } from '../../api/client.ts'
import { normalizeAmount, today } from './api.ts'
import {
  flushQueue,
  indexedDbStore,
  memoryStore,
  newClientId,
  type QueuedEntry,
  queueDbName,
} from './queue.ts'

const item = (over: Partial<QueuedEntry> = {}): QueuedEntry => ({
  client_id: newClientId(),
  body: { wallet_id: 'w1', amount: '12.50', category: 'groceries', date: '2026-11-20' },
  photo_visibility: 'private',
  queued_at: Date.now(),
  attempts: 0,
  ...over,
})

describe('offline queue', () => {
  it('uploads the photo once, then sends the entry with the client id and drops it', async () => {
    const store = memoryStore()
    const a = item({ photo: new Blob(['jpg'], { type: 'image/jpeg' }), photo_name: 'bon.jpg' })
    await store.put(a)
    const uploadPhoto = vi.fn(async () => ({ id: 'doc-1' }))
    const addEntry = vi.fn(async () => ({}))
    const r = await flushQueue(store, { addEntry, uploadPhoto })
    expect(r).toEqual({ sent: 1, rejected: 0, offline: false })
    expect(uploadPhoto).toHaveBeenCalledTimes(1)
    expect(addEntry).toHaveBeenCalledWith(
      {
        ...a.body,
        client_id: a.client_id,
        receipt_document_id: 'doc-1',
      },
      a.client_id,
    )
    expect(uploadPhoto).toHaveBeenCalledWith(expect.any(File), 'private', `${a.client_id}.photo`)
    expect(await store.list()).toEqual([])
  })

  it('retries with the same Idempotency-Keys and waits while the first request still runs', async () => {
    const store = memoryStore()
    const a = item({ photo: new Blob(['jpg']), queued_at: 1 })
    await store.put(a)
    const keys: string[] = []
    // The photo's response was lost: the retry sends the same key, and the server answers 409
    // idempotency_in_progress while the first upload still runs. That is no refusal.
    const uploadPhoto = vi.fn(
      async (_f: File, _v: string, key: string): Promise<{ id: string }> => {
        keys.push(key)
        if (keys.length === 1) throw new TypeError('Failed to fetch')
        if (keys.length === 2) {
          throw new ApiError({
            type: 'about:blank',
            title: 'Conflict',
            status: 409,
            code: 'idempotency_in_progress',
          })
        }
        return { id: 'doc-1' }
      },
    )
    const addEntry = vi.fn(async () => ({}))
    expect((await flushQueue(store, { addEntry, uploadPhoto })).offline).toBe(true)
    const r = await flushQueue(store, { addEntry, uploadPhoto })
    expect(r).toEqual({ sent: 0, rejected: 0, offline: true })
    expect((await store.list())[0]?.error).toBeUndefined()
    expect((await flushQueue(store, { addEntry, uploadPhoto })).sent).toBe(1)
    expect(keys).toEqual([`${a.client_id}.photo`, `${a.client_id}.photo`, `${a.client_id}.photo`])
    expect(addEntry).toHaveBeenCalledTimes(1)
  })

  it('keeps everything when offline and does not upload the photo twice', async () => {
    const store = memoryStore()
    const a = item({ photo: new Blob(['jpg']), queued_at: 1 })
    const b = item({ queued_at: 2 })
    await store.put(b)
    await store.put(a)
    const uploadPhoto = vi.fn(async () => ({ id: 'doc-9' }))
    const addEntry = vi.fn(async (): Promise<unknown> => {
      throw new TypeError('Failed to fetch')
    })
    const r = await flushQueue(store, { addEntry, uploadPhoto })
    expect(r.offline).toBe(true)
    expect(addEntry).toHaveBeenCalledTimes(1) // stops at the first failure
    const left = await store.list()
    expect(left.map((x) => x.client_id)).toEqual([a.client_id, b.client_id])
    expect(left[0]?.receipt_document_id).toBe('doc-9')
    expect(left[0]?.attempts).toBe(1)

    addEntry.mockImplementation(async () => ({}))
    const again = await flushQueue(store, { addEntry, uploadPhoto })
    expect(again.sent).toBe(2)
    expect(uploadPhoto).toHaveBeenCalledTimes(1)
  })

  it('marks a refused entry and goes on with the next one', async () => {
    const store = memoryStore()
    const bad = item({ queued_at: 1 })
    const good = item({ queued_at: 2 })
    await store.put(bad)
    await store.put(good)
    const addEntry = vi.fn(async (body: { client_id?: string }) => {
      if (body.client_id === bad.client_id) {
        throw new ApiError({
          type: 'about:blank',
          title: 'Bad Request',
          status: 400,
          detail: 'category',
        })
      }
      return {}
    })
    const r = await flushQueue(store, { addEntry, uploadPhoto: vi.fn() })
    expect(r).toEqual({ sent: 1, rejected: 1, offline: false })
    const left = await store.list()
    expect(left).toHaveLength(1)
    expect(left[0]?.error).toBe('category')
    // A marked item is not retried.
    await flushQueue(store, { addEntry, uploadPhoto: vi.fn() })
    expect(addEntry).toHaveBeenCalledTimes(2)
  })
})

describe('helpers', () => {
  it('reads amounts typed on a phone', () => {
    expect(normalizeAmount('12,50')).toBe('12.50')
    expect(normalizeAmount(' 3 ')).toBe('3')
    expect(normalizeAmount('0')).toBeNull()
    expect(normalizeAmount('1,234')).toBeNull()
    expect(normalizeAmount('-2')).toBeNull()
    expect(normalizeAmount('abc')).toBeNull()
  })

  it('knows the local day', () => {
    expect(today(new Date(2026, 10, 5, 23, 30))).toBe('2026-11-05')
  })

  it('keeps one IndexedDB database per signed-in person', () => {
    const opened: string[] = []
    const idb = {
      open: (name: string) => {
        opened.push(name)
        return {} as IDBOpenDBRequest
      },
    } as unknown as IDBFactory
    void indexedDbStore('user-a', idb)?.list()
    void indexedDbStore('user-b', idb)?.list()
    expect(opened).toEqual([queueDbName('user-a'), queueDbName('user-b')])
    expect(queueDbName('user-a')).not.toBe(queueDbName('user-b'))
  })
})
