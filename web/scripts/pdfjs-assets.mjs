// Copies pdf.js's pure-JS image decoders (JBIG2/CCITT fax and JPEG 2000) next to the app at
// /pdfjs/. The pdf.js worker imports them by fixed file name from its `wasmUrl`; WebAssembly itself
// stays off (the CSP has no 'wasm-unsafe-eval'), so black-and-white scanner PDFs (CCITT G4, JBIG2)
// still render. Runs before `vite` and `vite build`; the output is generated, not committed.
import { copyFileSync, mkdirSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const web = join(dirname(fileURLToPath(import.meta.url)), '..')
const from = join(web, 'node_modules', 'pdfjs-dist', 'wasm')
const to = join(web, 'public', 'pdfjs')
mkdirSync(to, { recursive: true })
for (const name of ['jbig2_nowasm_fallback.js', 'openjpeg_nowasm_fallback.js']) {
  copyFileSync(join(from, name), join(to, name))
}
