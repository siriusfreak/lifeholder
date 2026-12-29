// Fails the build when the main bundle (what every first load downloads and parses before any
// page renders) grows past its budget, in gzip bytes. The kit's overlays, toasts and forms belong
// in the lazy page chunks: K4/K6 once moved ~32 KB gz of React Aria into main through one eager
// import (documents/navCount.ts → DuplexCard.tsx → kit Dialog) and nothing noticed. Runs after
// `vite build` (npm run build, so the Dockerfile and make web-build check it too).
//
// A budget is raised only on purpose, in the commit that needs it, saying why.
import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { gzipSync } from 'node:zlib'

const BUDGET = {
  // 325.0 KB when set (a104682: 329.6 KB). 385.5 KB with the Connect pilot (proto-pilot alone:
  // 387.4 KB): the tasks and forecast descriptors are eager (the module manifests and nav counts
  // of tasks, money and deadlines, rpcErrors, listScope), and with them @bufbuild/protobuf's
  // runtime and JSON codec (~101 KB minified), the buf/validate descriptors every generated file
  // depends on (~70 KB), connect and connect-web (~13 KB) and src/gen (~30 KB). Raised by that,
  // with the same 20 KB headroom.
  'main js': { pattern: /^main-.*\.js$/, gzip: 405 * 1024 },
  // 7.4 KB when set (a104682: 7.5 KB).
  'main css': { pattern: /^main-.*\.css$/, gzip: 8.5 * 1024 },
}
// Chunks other than main: one lazy page or a shared piece of several.
const CHUNK_GZIP = 160 * 1024

const assets = join(fileURLToPath(new URL('..', import.meta.url)), 'dist', 'assets')
const files = readdirSync(assets)
const gz = (name) => gzipSync(readFileSync(join(assets, name)), { level: 9 }).length
const kb = (n) => `${(n / 1024).toFixed(1)} KB`

const over = []
for (const [label, { pattern, gzip }] of Object.entries(BUDGET)) {
  const matched = files.filter((f) => pattern.test(f))
  if (matched.length !== 1) {
    over.push(`${label}: expected one file matching ${pattern}, found ${matched.length}`)
    continue
  }
  const size = gz(matched[0])
  console.log(`bundle budget: ${label} ${kb(size)} gz of ${kb(gzip)}`)
  if (size > gzip) over.push(`${label} (${matched[0]}) is ${kb(size)} gz, over its ${kb(gzip)}`)
}
for (const f of files) {
  if (!f.endsWith('.js') || f.startsWith('main-') || f.startsWith('pdf.worker')) continue
  const size = gz(f)
  if (size > CHUNK_GZIP)
    over.push(`${f} is ${kb(size)} gz, over the ${kb(CHUNK_GZIP)} chunk budget`)
}
if (over.length > 0) {
  console.error(`bundle budget exceeded:\n  ${over.join('\n  ')}`)
  process.exit(1)
}
