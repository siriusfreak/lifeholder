// The share-target service worker (ARCHITECTURE.md §9.59), built standalone to /sw.js (no imports:
// the file must run as a classic worker script). It does exactly two things:
//   1. the phone's share sheet POSTs files to /capture/share (manifest share_target): the worker
//      stores them in IndexedDB (the share inbox, names as in modules/capture/inbox.ts) and
//      redirects to /capture, where the signed-in person files them as a private document, a
//      receipt or a cash entry — nothing reaches the server before that;
//   2. on sign-out (navigation to /oauth2/logout behind Envoy, /oauth2/sign_out behind oauth2-proxy,
//      /auth/logout when the app signs people in itself) it deletes the share inbox, every person's
//      capture outbox and every person's cash queue (a shared photo filed as cash waits there), so a
//      shared phone keeps no queued photos of either member.
// Every other request passes through untouched: no caching, so the OIDC gateway sees each load.

const INBOX_DB = 'lifeholder-share-inbox'
const INBOX_STORE = 'items'
const OUTBOX_PREFIX = 'lifeholder-capture:'
// The cash module's offline queue (modules/cash/queue.ts queueDbName).
const CASH_QUEUE_PREFIX = 'lifeholder-cash:'
const SHARE_PATH = '/capture/share'
const LOGOUT_PATHS = ['/oauth2/logout', '/oauth2/sign_out', '/auth/logout']
// One share may carry at most this much (a scanned contract, a few photos).
const MAX_SHARE_BYTES = 60 * 1024 * 1024
const MAX_FILES = 20

interface ExtendableEventLike extends Event {
  waitUntil(p: Promise<unknown>): void
}

interface FetchEventLike extends ExtendableEventLike {
  readonly request: Request
  respondWith(r: Promise<Response> | Response): void
}

interface WorkerScope {
  addEventListener(type: 'install' | 'activate', fn: (e: ExtendableEventLike) => void): void
  addEventListener(type: 'fetch', fn: (e: FetchEventLike) => void): void
  skipWaiting(): Promise<void>
  clients: { claim(): Promise<void> }
  location: { origin: string }
  indexedDB?: IDBFactory
}

const worker = self as unknown as WorkerScope

function request<T>(r: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    r.onsuccess = () => resolve(r.result)
    r.onerror = () => reject(r.error)
  })
}

function openInbox(idb: IDBFactory): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    const open = idb.open(INBOX_DB, 1)
    open.onupgradeneeded = () => {
      if (!open.result.objectStoreNames.contains(INBOX_STORE)) {
        open.result.createObjectStore(INBOX_STORE, { keyPath: 'id' })
      }
    }
    open.onsuccess = () => resolve(open.result)
    open.onerror = () => reject(open.error)
  })
}

function newId(): string {
  const c = globalThis.crypto
  if (c && typeof c.randomUUID === 'function') return c.randomUUID()
  return `s-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`
}

function redirect(location: string): Response {
  return new Response(null, { status: 303, headers: { Location: location } })
}

// fromOtherSite: a form another web site posted at the share URL (the phone's share sheet sends no
// referrer). Such a POST never reaches the inbox, so a page cannot plant a «shared» file to file.
// A site that also suppresses its referrer is not caught here; its file still only waits in the
// inbox, unfiled, until the person files or discards it.
function fromOtherSite(req: Request): boolean {
  const site = req.headers.get('Sec-Fetch-Site')
  if (site === 'cross-site' || site === 'same-site') return true
  if (!req.referrer || req.referrer === 'about:client') return false
  try {
    return new URL(req.referrer).origin !== worker.location.origin
  } catch {
    return true
  }
}

async function handleShare(req: Request): Promise<Response> {
  if (fromOtherSite(req)) return redirect('/capture?shared=foreign')
  const idb = worker.indexedDB ?? globalThis.indexedDB
  if (!idb) return redirect('/capture?shared=lost')
  try {
    const form = await req.formData()
    const files: { name: string; type: string; blob: Blob }[] = []
    let total = 0
    for (const v of form.getAll('files')) {
      if (typeof v === 'string') continue
      total += v.size
      files.push({ name: v.name || 'shared', type: v.type || 'application/octet-stream', blob: v })
    }
    if (files.length > MAX_FILES || total > MAX_SHARE_BYTES)
      return redirect('/capture?shared=too_big')
    const text = (k: string) => {
      const v = form.get(k)
      return typeof v === 'string' ? v.slice(0, 2000) : ''
    }
    const item = {
      id: newId(),
      received_at: Date.now(),
      title: text('title'),
      text: text('text'),
      url: text('url'),
      files,
    }
    if (files.length === 0 && !item.title && !item.text && !item.url)
      return redirect('/capture?shared=empty')
    const db = await openInbox(idb)
    await request(db.transaction(INBOX_STORE, 'readwrite').objectStore(INBOX_STORE).put(item))
    db.close()
    return redirect(`/capture?share=${encodeURIComponent(item.id)}`)
  } catch {
    return redirect('/capture?shared=lost')
  }
}

async function clearCaptureData(): Promise<void> {
  const idb = worker.indexedDB ?? globalThis.indexedDB
  if (!idb) return
  const names = new Set<string>([INBOX_DB])
  try {
    const list = typeof idb.databases === 'function' ? await idb.databases() : []
    for (const d of list) {
      if (d.name?.startsWith(OUTBOX_PREFIX) || d.name?.startsWith(CASH_QUEUE_PREFIX))
        names.add(d.name)
    }
  } catch {
    // databases() unsupported: the inbox at least goes.
  }
  await Promise.all(
    [...names].map(
      (n) =>
        new Promise<void>((resolve) => {
          const r = idb.deleteDatabase(n)
          r.onsuccess = () => resolve()
          r.onerror = () => resolve()
          r.onblocked = () => resolve()
        }),
    ),
  )
}

worker.addEventListener('install', (e) => e.waitUntil(worker.skipWaiting()))
worker.addEventListener('activate', (e) => e.waitUntil(worker.clients.claim()))
worker.addEventListener('fetch', (e) => {
  const url = new URL(e.request.url)
  if (url.origin !== worker.location.origin) return
  if (e.request.method === 'POST' && url.pathname === SHARE_PATH) {
    e.respondWith(handleShare(e.request))
    return
  }
  if (e.request.method === 'GET' && LOGOUT_PATHS.includes(url.pathname)) {
    e.waitUntil(clearCaptureData())
  }
})
