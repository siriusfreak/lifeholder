// A small in-memory IndexedDB for tests (jsdom has none): open/upgrade, one object store per
// database with keyPath, put/get/getAll/delete/clear, deleteDatabase and databases(). Requests
// complete asynchronously like the real thing.

type Rec = Record<string, unknown>

class FakeRequest<T> {
  result!: T
  error: unknown = null
  onsuccess: (() => void) | null = null
  onerror: (() => void) | null = null
  onupgradeneeded: (() => void) | null = null
  onblocked: (() => void) | null = null
}

function settle<T>(r: FakeRequest<T>, fn: () => T) {
  setTimeout(() => {
    try {
      r.result = fn()
      r.onsuccess?.()
    } catch (e) {
      r.error = e
      r.onerror?.()
    }
  }, 0)
  return r
}

class FakeStore {
  rows = new Map<string, Rec>()
  constructor(readonly keyPath: string) {}
  put(v: Rec) {
    return settle(new FakeRequest(), () => {
      this.rows.set(String(v[this.keyPath]), structuredClone(v))
      return v[this.keyPath]
    })
  }
  get(k: string) {
    return settle(new FakeRequest(), () => this.rows.get(k))
  }
  getAll() {
    return settle(new FakeRequest(), () => [...this.rows.values()])
  }
  delete(k: string) {
    return settle(new FakeRequest(), () => {
      this.rows.delete(k)
      return undefined
    })
  }
  clear() {
    return settle(new FakeRequest(), () => {
      this.rows.clear()
      return undefined
    })
  }
}

class FakeDB {
  stores = new Map<string, FakeStore>()
  objectStoreNames = { contains: (n: string) => this.stores.has(n) }
  createObjectStore(name: string, opts: { keyPath: string }) {
    const s = new FakeStore(opts.keyPath)
    this.stores.set(name, s)
    return s
  }
  transaction(name: string) {
    const s = this.stores.get(name)
    if (!s) throw new Error(`no store ${name}`)
    return { objectStore: () => s }
  }
  close() {}
}

export function fakeIndexedDB(): IDBFactory & { dbs: Map<string, FakeDB> } {
  const dbs = new Map<string, FakeDB>()
  const factory = {
    dbs,
    open(name: string) {
      const r = new FakeRequest<FakeDB>()
      setTimeout(() => {
        let db = dbs.get(name)
        const fresh = !db
        if (!db) {
          db = new FakeDB()
          dbs.set(name, db)
        }
        r.result = db
        if (fresh) r.onupgradeneeded?.()
        r.onsuccess?.()
      }, 0)
      return r
    },
    deleteDatabase(name: string) {
      return settle(new FakeRequest(), () => {
        dbs.delete(name)
        return undefined
      })
    },
    async databases() {
      return [...dbs.keys()].map((name) => ({ name, version: 1 }))
    },
    cmp: () => 0,
  }
  return factory as unknown as IDBFactory & { dbs: Map<string, FakeDB> }
}
