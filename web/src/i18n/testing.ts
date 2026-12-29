// For the unit tests (src/test/setup.ts imports this file). They render in Russian at once
// (the ~3,700 Russian assertions; renderApp and renderKit render in ru), so a dictionary's lazy
// locale files are read as the dictionary registers, synchronously, with Node's own loader
// (it strips the types), also for a page or a sheet a test imports on the way, and a component
// never suspends for its texts. What that misses loads before each test.
import { createRequire } from 'node:module'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { beforeEach } from 'vitest'
import { preload, setReadNow } from './dictionaries.ts'

const require = createRequire(join(process.cwd(), 'package.json'))

// The file of the defineMessages call: the first frame outside the i18n runtime.
function callerFile(stack: string): string | undefined {
  for (const line of stack.split('\n').slice(1)) {
    const m = /((?:file:\/\/)?\/[^():]+\.tsx?)(?:\?[^:]*)?:\d+:\d+\)?\s*$/.exec(line)
    const file = m?.[1]
    if (!file || /\/src\/i18n\/(dictionaries|messages)\.ts$/.test(file)) continue
    return file.startsWith('file://') ? fileURLToPath(file) : file
  }
  return undefined
}

setReadNow((keys, stack) => {
  const file = callerFile(stack)
  if (!file) return undefined
  const out = new Map<string, unknown>()
  for (const key of keys) {
    try {
      out.set(key, (require(join(dirname(file), key)) as { default?: unknown }).default)
    } catch {
      // Left to preload().
    }
  }
  return out
})

beforeEach(() => preload())
