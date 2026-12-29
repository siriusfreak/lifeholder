import { ApiError } from '../../api/client.ts'
import { OUTBOX_PREFIX, openStore, req } from './inbox.ts'

// The capture outbox (§9.59): a file the person filed as a document is written here first and
// uploaded from here with an Idempotency-Key, so a photo taken in the U-Bahn is sent once the phone
// is online again and a retry after a lost response never stores it twice. Items leave the outbox
// as soon as the server took them; a refusal stays with its reason until the person drops it.

export type CaptureKind = 'document' | 'receipt'

export interface OutboxItem {
  // The Idempotency-Key of the upload.
  key: string
  kind: CaptureKind
  name: string
  type: string
  blob: Blob
  queued_at: number
  attempts: number
  error?: string | undefined
}

export interface OutboxStore {
  list(): Promise<OutboxItem[]>
  put(item: OutboxItem): Promise<void>
  remove(key: string): Promise<void>
}

export function memoryOutbox(): OutboxStore {
  const items = new Map<string, OutboxItem>()
  return {
    async list() {
      return [...items.values()].sort((a, b) => a.queued_at - b.queued_at)
    },
    async put(item) {
      items.set(item.key, item)
    },
    async remove(key) {
      items.delete(key)
    },
  }
}

const STORE = 'outbox'

export function outboxDbName(userId: string): string {
  return `${OUTBOX_PREFIX}${userId}`
}

// indexedDbOutbox is the person's outbox across reloads; null without IndexedDB.
export function indexedDbOutbox(
  userId: string,
  idb: IDBFactory | undefined = globalThis.indexedDB,
): OutboxStore | null {
  if (!idb) return null
  let db: Promise<IDBDatabase> | null = null
  const run = async <T>(mode: IDBTransactionMode, fn: (s: IDBObjectStore) => IDBRequest<T>) => {
    db ??= openStore(idb, outboxDbName(userId), STORE, 'key').catch((e: unknown) => {
      db = null
      throw e
    })
    const d = await db
    return req(fn(d.transaction(STORE, mode).objectStore(STORE)))
  }
  return {
    async list() {
      const all = (await run('readonly', (s) => s.getAll())) as OutboxItem[]
      return all.sort((a, b) => a.queued_at - b.queued_at)
    },
    async put(item) {
      await run('readwrite', (s) => s.put(item))
    },
    async remove(key) {
      await run('readwrite', (s) => s.delete(key))
    },
  }
}

export function newKey(): string {
  const c = globalThis.crypto
  if (c && typeof c.randomUUID === 'function') return `cap-${c.randomUUID()}`
  return `cap-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`
}

export interface FlushResult {
  sent: number
  rejected: number
  offline: boolean
}

// Upload sends one file as the caller's private document with the item's Idempotency-Key.
export type Upload = (file: File, key: string) => Promise<unknown>

// inProgress: the first request with this key is still running on the server (a lost response, a
// second tab flushing the same outbox, or a claim left by a restart the server expires): try later.
function inProgress(err: unknown): boolean {
  return (
    err instanceof ApiError && err.status === 409 && err.problem.code === 'idempotency_in_progress'
  )
}

function permanent(err: unknown): boolean {
  return (
    err instanceof ApiError &&
    !inProgress(err) &&
    [400, 403, 404, 409, 413, 415, 422].includes(err.status)
  )
}

// flushOutbox uploads oldest first; it stops at the first transient failure (offline, 5xx, a lost
// session) and leaves the rest for later; a permanent refusal marks that item and goes on.
export async function flushOutbox(store: OutboxStore, upload: Upload): Promise<FlushResult> {
  const res: FlushResult = { sent: 0, rejected: 0, offline: false }
  for (const item of await store.list()) {
    if (item.error) continue
    try {
      const file = new File([item.blob], item.name, { type: item.type || item.blob.type })
      await upload(file, item.key)
      await store.remove(item.key)
      res.sent++
    } catch (err) {
      if (inProgress(err)) {
        // Not written back: another tab may have just sent and removed this very item.
        res.offline = true
        break
      }
      if (permanent(err)) {
        await store.put({
          ...item,
          attempts: item.attempts + 1,
          error: err instanceof Error ? err.message : String(err),
        })
        res.rejected++
        continue
      }
      await store.put({ ...item, attempts: item.attempts + 1 })
      res.offline = true
      break
    }
  }
  return res
}
