import type { MessageInitShape } from '@bufbuild/protobuf'
import { ConnectError } from '@connectrpc/connect'
import { ApiError } from '../../api/client.ts'
import { errorDetail, isErrorReason, isFinalError } from '../../api/rpcErrors.ts'
import type { CreateCashEntryRequestSchema } from '../../gen/lifeholder/cash/v1/cash_pb.ts'

// The offline queue of the quick form (§9.48): an entry is written here first and sent from here,
// so a tap at the Späti without signal is never lost. Each item carries the client id the server
// deduplicates by (POST /cash/entries is idempotent), so a retry after a lost response books once.
// The receipt photo travels as a Blob and is uploaded (documents) before the entry is sent.

// An entry as the queue stores it (IndexedDB) and sends it: the field names of the REST API it was
// written for (§9.48). Entries queued before an update keep this shape, so it stays fixed;
// toCreateRequest turns it into CashService.CreateCashEntry's request.
export interface EntryInput {
  client_id?: string
  wallet_id: string
  date?: string
  amount: string
  inflow?: boolean
  category: string
  note?: string
  receipt_document_id?: string
  receipt_mail_id?: string
}

export type QueueBody = Omit<EntryInput, 'client_id' | 'receipt_document_id'>

// toCreateRequest is a stored entry as CashService.CreateCashEntry takes it; key is its offline id
// (client_id), with which a retry whose first answer was lost gets the stored entry back.
export function toCreateRequest(
  body: EntryInput,
  key: string,
): MessageInitShape<typeof CreateCashEntryRequestSchema> {
  return {
    clientId: key,
    walletId: body.wallet_id,
    date: body.date,
    amount: body.amount,
    inflow: body.inflow ?? false,
    category: body.category,
    note: body.note,
    receiptDocumentId: body.receipt_document_id,
    receiptMailId: body.receipt_mail_id,
  }
}

export interface QueuedEntry {
  client_id: string
  body: QueueBody
  photo?: Blob | undefined
  photo_name?: string | undefined
  photo_visibility: 'private' | 'household'
  // Set once the photo is uploaded, so a retry does not upload it again.
  receipt_document_id?: string | undefined
  queued_at: number
  attempts: number
  // A permanent rejection (the server said no): kept for the person to see and drop.
  error?: string | undefined
}

export interface QueueStore {
  list(): Promise<QueuedEntry[]>
  put(item: QueuedEntry): Promise<void>
  remove(clientId: string): Promise<void>
}

export function memoryStore(): QueueStore {
  const items = new Map<string, QueuedEntry>()
  return {
    async list() {
      return [...items.values()].sort((a, b) => a.queued_at - b.queued_at)
    },
    async put(item) {
      items.set(item.client_id, item)
    },
    async remove(id) {
      items.delete(id)
    },
  }
}

const STORE = 'queue'

// queueDbName is the IndexedDB database of one signed-in person: on a shared device the spouse's
// session never lists, sends or shows the owner's waiting entries (note, category, photo).
export function queueDbName(userId: string): string {
  return `lifeholder-cash:${userId}`
}

function req<T>(r: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    r.onsuccess = () => resolve(r.result)
    r.onerror = () => reject(r.error)
  })
}

// indexedDbStore keeps the person's queue across reloads and app restarts; null when IndexedDB is
// missing (private mode in some browsers, tests): the caller falls back to memoryStore.
export function indexedDbStore(
  userId: string,
  idb: IDBFactory | undefined = globalThis.indexedDB,
): QueueStore | null {
  if (!idb) return null
  let opened: Promise<IDBDatabase> | null = null
  const db = () => {
    opened ??= new Promise<IDBDatabase>((resolve, reject) => {
      const open = idb.open(queueDbName(userId), 1)
      open.onupgradeneeded = () => {
        if (!open.result.objectStoreNames.contains(STORE)) {
          open.result.createObjectStore(STORE, { keyPath: 'client_id' })
        }
      }
      open.onsuccess = () => resolve(open.result)
      open.onerror = () => {
        opened = null
        reject(open.error)
      }
    })
    return opened
  }
  const run = async <T>(mode: IDBTransactionMode, fn: (s: IDBObjectStore) => IDBRequest<T>) => {
    const d = await db()
    return req(fn(d.transaction(STORE, mode).objectStore(STORE)))
  }
  return {
    async list() {
      const all = (await run('readonly', (s) => s.getAll())) as QueuedEntry[]
      return all.sort((a, b) => a.queued_at - b.queued_at)
    },
    async put(item) {
      await run('readwrite', (s) => s.put(item))
    },
    async remove(id) {
      await run('readwrite', (s) => s.delete(id))
    },
  }
}

export function newClientId(): string {
  const c = globalThis.crypto
  if (c && typeof c.randomUUID === 'function') return c.randomUUID()
  return `q-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`
}

// Both requests carry an Idempotency-Key derived from the item (§9.59): a retry after a lost
// response gets the first response back, so the photo is stored once and the entry booked once.
export interface FlushDeps {
  addEntry(body: EntryInput, key: string): Promise<unknown>
  uploadPhoto(file: File, visibility: 'private' | 'household', key: string): Promise<{ id: string }>
}

// The queue's Idempotency-Keys: the entry's is its client_id, the photo's is derived from it.
export function entryKey(clientId: string): string {
  return clientId
}
export function photoKey(clientId: string): string {
  return `${clientId}.photo`
}

export interface FlushResult {
  sent: number
  // Items the server refused for good (kept with their error).
  rejected: number
  // The network or the server is unreachable: the rest waits for the next try.
  offline: boolean
}

// inProgress: the first request with this Idempotency-Key is still running on the server (a lost
// response, a second tab flushing the same queue): try later.
function inProgress(err: unknown): boolean {
  return isErrorReason(err, 'idempotency_in_progress')
}

// permanent reports a refusal that a retry cannot fix (bad input, wallet gone, not allowed).
// The entry is an RPC (CashService.CreateCashEntry), the photo an upload (plain HTTP): both kinds
// of error count.
function permanent(err: unknown): boolean {
  if (inProgress(err)) return false
  if (err instanceof ApiError) return [400, 403, 404, 409, 413, 422].includes(err.status)
  return err instanceof ConnectError && isFinalError(err) && !errorDetail(err)?.retryable
}

function message(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

// flushQueue sends the queued entries oldest first. It stops at the first transient failure
// (offline, 5xx, a lost session) and leaves the rest for later; a permanent refusal marks that item.
export async function flushQueue(store: QueueStore, deps: FlushDeps): Promise<FlushResult> {
  const res: FlushResult = { sent: 0, rejected: 0, offline: false }
  for (const queued of await store.list()) {
    if (queued.error) continue
    let item = queued
    try {
      if (item.photo && !item.receipt_document_id) {
        const file = new File([item.photo], item.photo_name ?? 'beleg.jpg', {
          type: item.photo.type || 'image/jpeg',
        })
        item = {
          ...item,
          receipt_document_id: (
            await deps.uploadPhoto(file, item.photo_visibility, photoKey(item.client_id))
          ).id,
        }
        await store.put(item)
      }
      const body: EntryInput = { ...item.body, client_id: item.client_id }
      if (item.receipt_document_id) body.receipt_document_id = item.receipt_document_id
      await deps.addEntry(body, entryKey(item.client_id))
      await store.remove(item.client_id)
      res.sent++
    } catch (err) {
      if (permanent(err)) {
        await store.put({ ...item, attempts: item.attempts + 1, error: message(err) })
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
