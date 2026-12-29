// The web dictionaries codemod (sweep S3, ADR 0009 §4). See README.md.
//
//   node scripts/codemods/web-i18n/main.ts            what it would change
//   node scripts/codemods/web-i18n/main.ts --write    change it, then biome check --write the files
//   node scripts/codemods/web-i18n/main.ts --check    exit 1 if anything is left to change
//
// Options: --only split|intl, --no-format; file or directory arguments narrow it (default:
// web/src without tests, stories and generated code).
import { execFileSync } from 'node:child_process'
import { existsSync, readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs'
import { dirname, join, relative, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { planEager } from './eager.ts'
import { rewriteIntl } from './intl.ts'
import { splitDictionaries } from './split.ts'

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../../..')
const WEB = join(ROOT, 'web')
const SRC = join(WEB, 'src')
const MESSAGES = join(SRC, 'i18n', 'messages.ts')
const FORMAT = join(SRC, 'i18n', 'format.ts')
const SETUP = join(SRC, 'test', 'setup.ts')
const SETUP_IMPORT = "import '../i18n/testing.ts'"

// Files the codemod reads: sources, not their tests, stories, generated code or locale files.
export function isSource(path: string): boolean {
  if (!/\.tsx?$/.test(path) || /\.d\.ts$/.test(path)) return false
  if (/\.(test|stories)\.tsx?$/.test(path)) return false
  if (/\.[a-z]{2,3}(-[A-Z]{2})?\.ts$/.test(path)) return false
  const rel = relative(SRC, path)
  return !/^(gen|api\/gen|test)\//.test(rel.split('\\').join('/'))
}

function walk(path: string, out: string[]) {
  const st = statSync(path)
  if (st.isDirectory()) {
    for (const name of readdirSync(path).sort()) {
      if (name === 'node_modules' || name.startsWith('.')) continue
      walk(join(path, name), out)
    }
  } else if (isSource(path)) out.push(path)
}

interface Options {
  write: boolean
  check: boolean
  format: boolean
  only: 'split' | 'intl' | undefined
  paths: string[]
}

function parseArgs(argv: readonly string[]): Options {
  const o: Options = { write: false, check: false, format: true, only: undefined, paths: [] }
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i] ?? ''
    if (a === '--write') o.write = true
    else if (a === '--check') o.check = true
    else if (a === '--no-format') o.format = false
    else if (a === '--only') {
      const v = argv[++i]
      if (v !== 'split' && v !== 'intl') throw new Error('--only takes split or intl')
      o.only = v
    } else if (a.startsWith('-')) throw new Error(`unknown option ${a}`)
    else o.paths.push(resolve(a))
  }
  if (o.write && o.check) throw new Error('--write and --check exclude each other')
  return o
}

function biome(args: readonly string[], files: readonly string[]): string {
  const bin = join(WEB, 'node_modules', '.bin', 'biome')
  return execFileSync(bin, [...args, ...files.map((f) => relative(WEB, f))], {
    cwd: WEB,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'pipe'],
  })
}

function main() {
  const o = parseArgs(process.argv.slice(2))
  const files: string[] = []
  for (const p of o.paths.length ? o.paths : [SRC]) walk(p, files)
  // The web units' manifests: modules, and plugins and packs once they have web parts.
  const manifests = ['modules', 'plugins', 'packs']
    .map((d) => join(SRC, d))
    .filter((d) => existsSync(d))
    .flatMap((d) => readdirSync(d).map((m) => join(d, m, 'index.ts')))
    .filter((f) => existsSync(f))
  const eager = planEager(SRC, manifests)

  const changed = new Map<string, string>()
  const created = new Map<string, string>()
  // A lazy locale file anywhere: the unit tests need them loaded before each test.
  let lazy = false
  const log: string[] = []
  // A note is text naming absolute paths (and code, which path.relative would normalise).
  const notes: string[] = [...eager.notes.map((n) => n.split(`${ROOT}/`).join(''))]
  for (const path of files) {
    let text = readFileSync(path, 'utf8')
    const rel = relative(ROOT, path)
    if (text.includes('lazy: import.meta.glob(')) lazy = true
    if (o.only !== 'intl' && path !== MESSAGES) {
      const r = splitDictionaries({
        path,
        text,
        messagesFile: MESSAGES,
        eager: (name) => eager.keys(path, name),
      })
      const clash = r.files.find((f) => existsSync(f.path) || created.has(f.path))
      if (clash) {
        notes.push(`${rel}: left alone, ${relative(ROOT, clash.path)} exists already`)
      } else if (r.text !== undefined) {
        text = r.text
        changed.set(path, text)
        if (text.includes('lazy: import.meta.glob(')) lazy = true
        for (const f of r.files) created.set(f.path, f.text)
        for (const c of r.converted) log.push(`split ${relative(ROOT, dirname(path))}/${c}`)
      }
      for (const n of r.notes) notes.push(`${relative(ROOT, dirname(path))}/${n}`)
    }
    if (o.only !== 'split' && !path.startsWith(join(SRC, 'i18n'))) {
      const r = rewriteIntl({ path, text, formatFile: FORMAT })
      if (r.text !== undefined) {
        changed.set(path, r.text)
        for (const c of r.rewritten) log.push(`intl ${c}`)
      }
      notes.push(...r.notes)
    }
  }
  if (o.only !== 'intl' && lazy && existsSync(SETUP)) {
    const setup = readFileSync(SETUP, 'utf8')
    if (!setup.includes(SETUP_IMPORT)) {
      // The unit tests render in Russian at once: every locale file loads before each test.
      const anchor = "import '@testing-library/jest-dom/vitest'\n"
      const next = setup.includes(anchor)
        ? setup.replace(anchor, `${anchor}${SETUP_IMPORT}\n`)
        : `${SETUP_IMPORT}\n${setup}`
      changed.set(SETUP, next)
      log.push(`setup ${relative(ROOT, SETUP)}: ${SETUP_IMPORT}`)
    }
  }

  for (const l of log) console.log(l)
  for (const n of notes) console.log(`note ${n}`)
  console.log(
    `${changed.size} files to change, ${created.size} locale files to create, ${notes.length} notes`,
  )
  if (o.check) {
    process.exitCode = changed.size + created.size > 0 ? 1 : 0
    return
  }
  if (!o.write) return

  for (const [path, text] of created) writeFileSync(path, text)
  for (const [path, text] of changed) writeFileSync(path, text)
  const touched = [...changed.keys(), ...created.keys()]
  if (o.format && touched.length > 0) {
    try {
      // Formatting and import order only: a lint fix would change code the sweep did not.
      biome(['check', '--write', '--linter-enabled=false'], touched)
    } catch (err) {
      // biome exits non-zero when something is left after its fixes; the next call says what.
      void err
    }
    try {
      biome(['check'], touched)
      console.log(`biome check: ${touched.length} files clean`)
    } catch (err) {
      const e = err as { stdout?: string; stderr?: string }
      console.error(`biome check failed:\n${e.stdout ?? ''}${e.stderr ?? ''}`)
      process.exitCode = 1
    }
  }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) main()
