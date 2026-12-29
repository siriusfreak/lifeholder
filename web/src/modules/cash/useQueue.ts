import { useQueryClient } from '@tanstack/react-query'
import { useCallback, useEffect, useRef, useState } from 'react'
import { useRpcClient } from '../../api/rpcClient.ts'
import { useMe } from '../../app/me.ts'
import { CashService } from '../../gen/lifeholder/cash/v1/cash_pb.ts'
import { useUploadDocument } from '../documents/upload.ts'
import { invalidateCash } from './keys.ts'
import {
  flushQueue,
  indexedDbStore,
  memoryStore,
  type QueuedEntry,
  type QueueStore,
  toCreateRequest,
} from './queue.ts'

const stores = new Map<string, QueueStore>()
let override: ((userId: string) => QueueStore) | null = null

// queueStore is the signed-in person's offline queue: IndexedDB when the browser has it, else
// memory (the entry then survives only while the page is open). Each person has their own, so a
// shared device never sends one member's waiting entries in the other's session.
export function queueStore(userId: string): QueueStore {
  let s = stores.get(userId)
  if (!s) {
    s = override ? override(userId) : (indexedDbStore(userId) ?? memoryStore())
    stores.set(userId, s)
  }
  return s
}

// setQueueStore replaces the stores (tests): one store for everyone, or one per person.
export function setQueueStore(s: QueueStore | ((userId: string) => QueueStore) | null): void {
  stores.clear()
  override = s === null ? null : typeof s === 'function' ? s : () => s
}

const RETRY_MS = 30_000

export type EnqueueResult =
  | { state: 'sent' }
  | { state: 'queued' }
  | { state: 'rejected'; error: string }

export interface CashQueue {
  items: QueuedEntry[]
  offline: boolean
  // enqueue stores the entry and tries to send everything: sent, waiting, or refused (error).
  enqueue(item: QueuedEntry): Promise<EnqueueResult>
  flush(): Promise<void>
  drop(clientId: string): Promise<void>
}

// useCashQueue sends the queue on mount, whenever the browser comes back online and every 30 s
// while something waits; a sent entry refreshes the page's data.
export function useCashQueue(): CashQueue {
  const client = useRpcClient(CashService)
  const uploadDoc = useUploadDocument()
  const queryClient = useQueryClient()
  const userId = useMe().data?.id
  const [items, setItems] = useState<QueuedEntry[]>([])
  const [offline, setOffline] = useState(false)
  const busy = useRef<Promise<void> | null>(null)

  const refresh = useCallback(async () => {
    setItems(userId ? await queueStore(userId).list() : [])
  }, [userId])

  const flush = useCallback(async () => {
    if (!userId) return
    if (busy.current) return busy.current
    const run = (async () => {
      try {
        const r = await flushQueue(queueStore(userId), {
          addEntry: (body, key) => client.createCashEntry(toCreateRequest(body, key)),
          uploadPhoto: (file, visibility, key) => uploadDoc(file, visibility, { key }),
        })
        setOffline(r.offline)
        if (r.sent > 0 || r.rejected > 0) {
          await invalidateCash(queryClient)
        }
      } finally {
        busy.current = null
        await refresh()
      }
    })()
    busy.current = run
    return run
  }, [client, uploadDoc, queryClient, refresh, userId])

  const enqueue = useCallback(
    async (item: QueuedEntry) => {
      // A send already running listed the queue before this item: let it finish, then send again.
      if (!userId) throw new Error('session not loaded')
      if (busy.current) await busy.current
      const store = queueStore(userId)
      await store.put(item)
      await flush()
      const left = (await store.list()).find((x) => x.client_id === item.client_id)
      if (!left) return { state: 'sent' } as const
      if (left.error) return { state: 'rejected', error: left.error } as const
      return { state: 'queued' } as const
    },
    [flush, userId],
  )

  const drop = useCallback(
    async (clientId: string) => {
      if (userId) await queueStore(userId).remove(clientId)
      await refresh()
    },
    [refresh, userId],
  )

  useEffect(() => {
    void flush()
    const onOnline = () => void flush()
    window.addEventListener('online', onOnline)
    return () => window.removeEventListener('online', onOnline)
  }, [flush])

  const waiting = items.some((x) => !x.error)
  useEffect(() => {
    if (!waiting) return
    const h = setInterval(() => void flush(), RETRY_MS)
    return () => clearInterval(h)
  }, [waiting, flush])

  return { items, offline, enqueue, flush, drop }
}
