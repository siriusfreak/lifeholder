import { describe, expect, it, vi } from 'vitest'
import { ApiError } from '../../api/client.ts'
import { fakeIndexedDB } from './fakeIdb.ts'
import {
  flushOutbox,
  indexedDbOutbox,
  memoryOutbox,
  newKey,
  type OutboxItem,
  outboxDbName,
} from './outbox.ts'

const item = (over: Partial<OutboxItem> = {}): OutboxItem => ({
  key: newKey(),
  kind: 'document',
  name: 'scan.jpg',
  type: 'image/jpeg',
  blob: new Blob(['jpg'], { type: 'image/jpeg' }),
  queued_at: Date.now(),
  attempts: 0,
  ...over,
})

describe('capture outbox', () => {
  // The acceptance: three captures made in airplane mode are uploaded exactly once after reconnecting,
  // each with its own Idempotency-Key — also when a response was lost and the retry repeats it.
  it('uploads three offline captures once each after reconnecting', async () => {
    const store = indexedDbOutbox('user-a', fakeIndexedDB())
    if (!store) throw new Error('no store')
    const items = [item({ queued_at: 1 }), item({ queued_at: 2 }), item({ queued_at: 3 })]
    for (const it of items) await store.put(it)
    const server = new Map<string, number>()
    let online = false
    let loseNextResponse = false
    const upload = vi.fn(async (file: File, key: string) => {
      if (!online) throw new TypeError('Failed to fetch')
      // The server applies an Idempotency-Key once and replays it afterwards.
      server.set(key, (server.get(key) ?? 0) + (server.has(key) ? 0 : 1))
      if (loseNextResponse) {
        loseNextResponse = false
        throw new TypeError('Failed to fetch')
      }
      return { name: file.name }
    })
    const offline = await flushOutbox(store, upload)
    expect(offline).toEqual({ sent: 0, rejected: 0, offline: true })
    expect((await store.list()).map((x) => x.key)).toEqual(items.map((x) => x.key))

    online = true
    loseNextResponse = true
    const first = await flushOutbox(store, upload)
    expect(first.offline).toBe(true)
    const second = await flushOutbox(store, upload)
    expect(second).toEqual({ sent: 3, rejected: 0, offline: false })
    expect(await store.list()).toEqual([])
    expect([...server.values()]).toEqual([1, 1, 1])
    expect(new Set(upload.mock.calls.map((c) => c[1])).size).toBe(3)
  })

  it('keeps a refused upload with its reason and goes on', async () => {
    const store = memoryOutbox()
    const bad = item({ queued_at: 1, name: 'virus.exe' })
    const good = item({ queued_at: 2 })
    await store.put(bad)
    await store.put(good)
    const upload = vi.fn(async (file: File) => {
      if (file.name === 'virus.exe') {
        throw new ApiError({
          type: 'about:blank',
          title: 'Unsupported',
          status: 415,
          detail: 'type',
        })
      }
    })
    const r = await flushOutbox(store, upload)
    expect(r).toEqual({ sent: 1, rejected: 1, offline: false })
    const left = await store.list()
    expect(left).toHaveLength(1)
    expect(left[0]?.error).toBeTruthy()
    // A refused item is not retried.
    await flushOutbox(store, upload)
    expect(upload).toHaveBeenCalledTimes(2)
  })

  it('keeps one database per person', () => {
    expect(outboxDbName('a')).not.toBe(outboxDbName('b'))
    expect(indexedDbOutbox('a', undefined)).toBeNull()
  })

  // A retry that meets the first request still running (409 idempotency_in_progress) is not a
  // refusal: the item stays queued, untouched, and is sent on the next flush.
  it('keeps an item whose first upload is still running', async () => {
    const store = memoryOutbox()
    const it = item()
    await store.put(it)
    let running = true
    const upload = vi.fn(async () => {
      if (running)
        throw new ApiError({
          type: 'about:blank',
          title: 'Conflict',
          status: 409,
          code: 'idempotency_in_progress',
        })
      return {}
    })
    expect(await flushOutbox(store, upload)).toEqual({ sent: 0, rejected: 0, offline: true })
    expect(await store.list()).toEqual([it])
    running = false
    expect(await flushOutbox(store, upload)).toEqual({ sent: 1, rejected: 0, offline: false })
    expect(await store.list()).toEqual([])
  })

  // A second tab hit 409 while the first sent and removed the item: it is not brought back.
  it('does not bring back an item another tab sent meanwhile', async () => {
    const store = memoryOutbox()
    const it = item()
    await store.put(it)
    const upload = vi.fn(async () => {
      await store.remove(it.key) // the other tab's success
      throw new ApiError({
        type: 'about:blank',
        title: 'Conflict',
        status: 409,
        code: 'idempotency_in_progress',
      })
    })
    await flushOutbox(store, upload)
    expect(await store.list()).toEqual([])
  })

  it('still refuses another 409 for good', async () => {
    const store = memoryOutbox()
    await store.put(item())
    const upload = vi.fn(async () => {
      throw new ApiError({ type: 'about:blank', title: 'Conflict', status: 409, code: 'duplicate' })
    })
    expect(await flushOutbox(store, upload)).toEqual({ sent: 0, rejected: 1, offline: false })
  })
})
