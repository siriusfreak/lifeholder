// Adds DOM matchers (toBeInTheDocument, ...) to vitest's expect and resets DOM/storage between tests.
import '@testing-library/jest-dom/vitest'
import '../i18n/testing.ts'
import { Blob as NodeBlob, File as NodeFile } from 'node:buffer'
import { cleanup, configure } from '@testing-library/react'
import { afterEach } from 'vitest'
import { resetTestIdentity } from './identity.ts'

// findBy*/waitFor resolve the moment their condition holds, so this bound only decides how long a
// genuinely failing wait takes to report. Testing Library's 1 s default assumes an idle machine;
// the suite runs one jsdom worker per core next to `go test -race` and other checkouts, where a
// first render of a page (MSW round trips, the query cache, a route transition) measured up to ~4x
// slower and timed out at random. vite.config.ts raises testTimeout to match.
configure({ asyncUtilTimeout: 5000 })

// The unit tests assert the Russian UI (~3,700 assertions written while Russian was the default):
// the browser is a Russian one, renderApp/renderKit render in ru unless a test asks for en, and the
// test profile (test/identity.ts) stores ru. The product's default and fallback is English.
for (const [key, value] of [
  ['language', 'ru-RU'],
  ['languages', ['ru-RU', 'ru']],
] as const) {
  Object.defineProperty(window.navigator, key, { value, configurable: true })
}

afterEach(() => {
  cleanup()
  resetTestIdentity()
  try {
    localStorage.clear()
  } catch {
    // jsdom always has storage; the guard mirrors production code paths.
  }
  delete document.documentElement.dataset.theme
})

// jsdom replaces AbortSignal but Request stays Node's (undici), which rejects foreign signals.
// React Router hands a jsdom signal to every navigation Request; our routes have no loaders to
// abort, so dropping the signal in tests changes nothing observable.
const NodeRequest = globalThis.Request
globalThis.Request = class extends NodeRequest {
  constructor(input: RequestInfo | URL, init?: RequestInit) {
    if (init?.signal) {
      const { signal: _dropped, ...rest } = init
      super(input, rest)
    } else {
      super(input, init)
    }
  }
}

// Node 26 defines its own global localStorage (undefined without --localstorage-file), which
// shadows jsdom's. Tests get an in-memory Storage instead; production code already tolerates a
// missing or throwing storage.
class MemoryStorage implements Storage {
  private map = new Map<string, string>()
  get length() {
    return this.map.size
  }
  clear() {
    this.map.clear()
  }
  getItem(key: string) {
    return this.map.get(key) ?? null
  }
  key(index: number) {
    return [...this.map.keys()][index] ?? null
  }
  removeItem(key: string) {
    this.map.delete(key)
  }
  setItem(key: string, value: string) {
    this.map.set(key, String(value))
  }
}
// Defined unconditionally: even reading Node's getter prints an ExperimentalWarning.
Object.defineProperty(globalThis, 'localStorage', {
  value: new MemoryStorage(),
  configurable: true,
  writable: true,
})

// Same split as AbortSignal: jsdom's FormData/File are invisible to Node's Request, which would
// send "[object FormData]". Multipart uploads in tests therefore use Node's own classes.
// Vitest 5 bridges jsdom bodies in its own Request, but its bridge turns each file part into an
// empty Blob named "blob", so the uploads would lose their names and bytes. Its jsdom globals are
// accessors that write through to the jsdom window, and a plain assignment would make Node's Blob
// look like jsdom's to that bridge, which then cannot read it; defining the properties replaces
// the accessors and leaves jsdom's window alone.
const nodeFormData = (
  await new Response('a=1', {
    headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
  }).formData()
).constructor
for (const [name, value] of [
  ['FormData', nodeFormData],
  ['File', NodeFile],
  ['Blob', NodeBlob],
] as const) {
  Object.defineProperty(globalThis, name, { value, configurable: true, writable: true })
}
