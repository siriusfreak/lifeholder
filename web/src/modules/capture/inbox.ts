// The share inbox (§9.59): what the service worker (src/sw.ts) stored from the phone's share sheet,
// read and emptied by /capture. The worker cannot import this file (it is built standalone), so
// the names below are repeated there; inbox.test.ts checks both sides agree.

export const INBOX_DB = 'lifeholder-share-inbox'
export const INBOX_STORE = 'items'
// Per-person upload outbox (one database per signed-in member, like the cash queue).
export const OUTBOX_PREFIX = 'lifeholder-capture:'

export interface SharedFile {
  name: string
  type: string
  blob: Blob
}

export interface SharedItem {
  id: string
  received_at: number
  title: string
  text: string
  url: string
  files: SharedFile[]
}

export function req<T>(r: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    r.onsuccess = () => resolve(r.result)
    r.onerror = () => reject(r.error)
  })
}

// openStore opens (creating on first use) a database with one object store keyed by keyPath.
export function openStore(
  idb: IDBFactory,
  name: string,
  store: string,
  keyPath: string,
): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    const open = idb.open(name, 1)
    open.onupgradeneeded = () => {
      if (!open.result.objectStoreNames.contains(store)) {
        open.result.createObjectStore(store, { keyPath })
      }
    }
    open.onsuccess = () => resolve(open.result)
    open.onerror = () => reject(open.error)
  })
}

export interface Inbox {
  list(): Promise<SharedItem[]>
  remove(id: string): Promise<void>
  clear(): Promise<void>
}

// shareInbox reads the worker's inbox; null without IndexedDB (nothing can have been shared then).
export function shareInbox(idb: IDBFactory | undefined = globalThis.indexedDB): Inbox | null {
  if (!idb) return null
  let db: Promise<IDBDatabase> | null = null
  const run = async <T>(mode: IDBTransactionMode, fn: (s: IDBObjectStore) => IDBRequest<T>) => {
    db ??= openStore(idb, INBOX_DB, INBOX_STORE, 'id').catch((e: unknown) => {
      db = null
      throw e
    })
    const d = await db
    return req(fn(d.transaction(INBOX_STORE, mode).objectStore(INBOX_STORE)))
  }
  return {
    async list() {
      const all = (await run('readonly', (s) => s.getAll())) as SharedItem[]
      return all.sort((a, b) => b.received_at - a.received_at)
    },
    async remove(id) {
      await run('readwrite', (s) => s.delete(id))
    },
    async clear() {
      await run('readwrite', (s) => s.clear())
    },
  }
}
