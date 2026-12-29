import { useQueryClient } from '@tanstack/react-query'
import { useCallback, useEffect, useRef, useState } from 'react'
import { useMe } from '../../app/me.ts'
import { documentsRpcKey } from '../documents/keys.ts'
import { uploadDocument } from '../documents/upload.ts'
import {
  flushOutbox,
  indexedDbOutbox,
  memoryOutbox,
  type OutboxItem,
  type OutboxStore,
  type Upload,
} from './outbox.ts'

const stores = new Map<string, OutboxStore>()
let override: ((userId: string) => OutboxStore) | null = null

// outboxStore is the signed-in person's outbox: IndexedDB when the browser has it, else memory.
export function outboxStore(userId: string): OutboxStore {
  let s = stores.get(userId)
  if (!s) {
    s = override ? override(userId) : (indexedDbOutbox(userId) ?? memoryOutbox())
    stores.set(userId, s)
  }
  return s
}

// setOutboxStore replaces the stores (tests).
export function setOutboxStore(s: OutboxStore | ((userId: string) => OutboxStore) | null): void {
  stores.clear()
  override = s === null ? null : typeof s === 'function' ? s : () => s
}

const RETRY_MS = 30_000

export interface Outbox {
  // The signed-in person is known (their outbox can take a file): until then «Сохранить» waits.
  ready: boolean
  items: OutboxItem[]
  offline: boolean
  sent: number
  add(items: OutboxItem[]): Promise<void>
  flush(): Promise<void>
  drop(key: string): Promise<void>
}

// useOutbox uploads the queue on mount, when the browser comes back online and every 30 s while
// something waits. Each upload is the caller's private document with the item's Idempotency-Key.
export function useOutbox(): Outbox {
  const queryClient = useQueryClient()
  const userId = useMe().data?.id
  const [items, setItems] = useState<OutboxItem[]>([])
  const [offline, setOffline] = useState(false)
  const [sent, setSent] = useState(0)
  const busy = useRef<Promise<void> | null>(null)

  // POST /api/documents as always (plain HTTP, ARCH-V2 §2.5): a network failure leaves the file in
  // the outbox, the same Idempotency-Key makes a retry harmless.
  const upload: Upload = useCallback(async (file, key) => {
    await uploadDocument(file, 'private', { key })
  }, [])

  const refresh = useCallback(async () => {
    setItems(userId ? await outboxStore(userId).list() : [])
  }, [userId])

  const flush = useCallback(async () => {
    if (!userId) return
    if (busy.current) return busy.current
    const run = (async () => {
      try {
        const r = await flushOutbox(outboxStore(userId), upload)
        setOffline(r.offline)
        if (r.sent > 0) {
          setSent((n) => n + r.sent)
          await queryClient.invalidateQueries({ queryKey: documentsRpcKey })
        }
      } finally {
        busy.current = null
        await refresh()
      }
    })()
    busy.current = run
    return run
  }, [queryClient, refresh, upload, userId])

  const add = useCallback(
    async (next: OutboxItem[]) => {
      if (!userId) throw new Error('session not loaded')
      if (busy.current) await busy.current
      const store = outboxStore(userId)
      for (const it of next) await store.put(it)
      await flush()
    },
    [flush, userId],
  )

  const drop = useCallback(
    async (key: string) => {
      if (userId) await outboxStore(userId).remove(key)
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

  return { ready: userId !== undefined, items, offline, sent, add, flush, drop }
}
