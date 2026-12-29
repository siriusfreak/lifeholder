// Visual safety net (local, not CI): screenshots the key routes of a running app at 1440 and 390 in
// light and dark, and checks every route for horizontal page overflow at 360 and 390. `make visual`
// runs it against a seeded scratch instance; docs/development.md has the details.
//
// usage (from web/): node e2e/visual/shoot.ts --base http://localhost:18640 --out <dir>
//   [--only name1,name2]  only these routes (names from routes.ts)
//   [--no-shots]          overflow check only
//   [--strict]            exit 1 when a route overflows
//
// Output: <out>/{desktop,mobile}-{light,dark}/<route>.png (full page), <out>/overflow/<w>-<route>.png
// (the viewport of each overflowing route) and <out>/report.json.

import { mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { parseArgs } from 'node:util'
import {
  type Browser,
  type BrowserContext,
  chromium,
  type Page,
  type Request,
} from '@playwright/test'
import { type Route, routes, visualPdfName } from './routes.ts'

const { values } = parseArgs({
  options: {
    base: { type: 'string' },
    out: { type: 'string' },
    only: { type: 'string' },
    'no-shots': { type: 'boolean' },
    strict: { type: 'boolean' },
  },
})
if (!values.base || !values.out) throw new Error('--base <url> and --out <dir> are required')
const base: string = values.base.replace(/\/$/, '')
const out: string = values.out
if (/\/\/127\.0\.0\.1[:/]/.test(`${base}/`)) {
  // PUBLIC_ORIGIN is http://localhost:…; the CSRF check answers 403 to unsafe requests otherwise.
  console.warn('warning: use http://localhost:<port>, not 127.0.0.1 (CSRF origin check)')
}
const only = values.only ? new Set(values.only.split(',')) : null

type Probe = {
  scrollWidth: number
  viewport: number
  culprits: string[]
  height: number
}

type Entry = {
  pass: string
  name: string
  path: string
  finalPath?: string
  console: string[]
  http: string[]
  probe?: Probe
  fail?: string
}

const desktop = { viewport: { width: 1440, height: 900 } }
const phone = (width: number) => ({
  viewport: { width, height: 844 },
  isMobile: true,
  hasTouch: true,
  deviceScaleFactor: 2,
})

// Runs in the page. vw is the device width: with isMobile the browser widens the layout viewport
// to fit wide content (as a phone zooms out), so innerWidth grows with the overflow and cannot be
// the measure. The page overflows when the document is wider than the device; culprits are the
// outermost elements whose right edge passes it outside any scroll or clip container.
function probe(vw: number): Probe {
  // Inside a scroll or clip container, or in a fixed layer (the bottom bar spans the widened
  // viewport, so it only echoes the overflow some other element causes).
  const clipped = (el: Element) => {
    for (let p = el.parentElement; p && p !== document.body; p = p.parentElement) {
      const cs = getComputedStyle(p)
      const ox = cs.overflowX
      if (ox === 'auto' || ox === 'scroll' || ox === 'hidden' || ox === 'clip') return true
      if (cs.position === 'fixed') return true
    }
    return false
  }
  const label = (el: Element) => {
    const cls = typeof el.className === 'string' ? el.className.trim().split(/\s+/).slice(0, 3) : []
    const tid = el.getAttribute('data-testid')
    const text = (el.textContent ?? '').trim().replace(/\s+/g, ' ').slice(0, 40)
    return `${el.tagName.toLowerCase()}${cls.length && cls[0] ? `.${cls.join('.')}` : ''}${tid ? `[${tid}]` : ''} right=${Math.round(el.getBoundingClientRect().right)} "${text}"`
  }
  const over: Element[] = []
  for (const el of document.querySelectorAll('body *')) {
    const r = el.getBoundingClientRect()
    if (r.width === 0 || r.height === 0 || r.right <= vw + 1) continue
    if (getComputedStyle(el).position === 'fixed' || clipped(el)) continue
    // Only the outermost: a child of an overflowing element says nothing new.
    if (over.some((o) => o.contains(el))) continue
    over.push(el)
  }
  // The same element repeated (a row per transaction) is one line with a count.
  const counts = new Map<string, number>()
  for (const l of over.map(label)) counts.set(l, (counts.get(l) ?? 0) + 1)
  const doc = document.scrollingElement ?? document.documentElement
  return {
    scrollWidth: doc.scrollWidth,
    viewport: vw,
    culprits: [...counts].slice(0, 6).map(([l, n]) => (n > 1 ? `${l} (x${n})` : l)),
    height: doc.scrollHeight,
  }
}

// Waits for the route to settle: the shell is there, no /api request (other than event streams)
// has been in flight for 400 ms, fonts are loaded.
async function settle(page: Page, inflight: Set<unknown>) {
  await page
    .getByTestId('app-root')
    .waitFor({ timeout: 15_000 })
    .catch(() => undefined)
  const deadline = Date.now() + 15_000
  let quietSince = Date.now()
  while (Date.now() < deadline) {
    if (inflight.size > 0) quietSince = Date.now()
    else if (Date.now() - quietSince >= 400) break
    await page.waitForTimeout(100)
  }
  await page.evaluate(() => document.fonts.ready.then(() => undefined))
  await page.waitForTimeout(300)
}

async function openContext(
  browser: Browser,
  opts: { viewport: { width: number; height: number } },
  scheme: 'light' | 'dark',
): Promise<{ ctx: BrowserContext; page: Page; visit: (r: Route, pass: string) => Promise<Entry> }> {
  const ctx = await browser.newContext({
    ...opts,
    colorScheme: scheme,
    locale: 'ru-RU',
    timezoneId: 'Europe/Berlin',
    reducedMotion: 'reduce',
  })
  const page = await ctx.newPage()
  const inflight = new Set<unknown>()
  let cur: Entry | undefined
  const isApi = (u: string) => u.includes('/api/') && !u.includes('/events')
  // An API answer belongs to the route that sent the request: one still in flight from the last
  // route that finishes after the next goto is not that route's error.
  const sentBy = new WeakMap<Request, Entry>()
  page.on('request', (q) => {
    if (!isApi(q.url())) return
    inflight.add(q)
    if (cur) sentBy.set(q, cur)
  })
  page.on('requestfinished', (q) => inflight.delete(q))
  page.on('requestfailed', (q) => inflight.delete(q))
  page.on('console', (m) => {
    if (m.type() === 'error' && cur) cur.console.push(m.text().slice(0, 200))
  })
  page.on('pageerror', (e) => cur?.console.push(`pageerror: ${e.message.slice(0, 200)}`))
  page.on('response', (s) => {
    const e = sentBy.get(s.request())
    if (e && s.status() >= 400)
      e.http.push(`${s.status()} ${s.request().method()} ${new URL(s.url()).pathname}`)
  })
  const visit = async (r: Route, pass: string): Promise<Entry> => {
    const e: Entry = { pass, name: r.name, path: r.path, console: [], http: [] }
    cur = e
    try {
      inflight.clear()
      await page.goto(base + r.path, { waitUntil: 'domcontentloaded', timeout: 20_000 })
      await settle(page, inflight)
      e.finalPath = page.url().slice(base.length)
      e.probe = await page.evaluate(probe, opts.viewport.width)
    } catch (err) {
      e.fail = String(err).slice(0, 300)
    }
    cur = undefined
    return e
  }
  return { ctx, page, visit }
}

// The document for the document page: the PDF seed.ts uploads, else the newest one.
async function pickDocument(browser: Browser): Promise<string | undefined> {
  const ctx = await browser.newContext()
  try {
    const res = await ctx.request.get(`${base}/api/documents?limit=50`)
    if (!res.ok()) return undefined
    const body = (await res.json()) as { items?: { id: string; filename: string }[] }
    const items = body.items ?? []
    return (items.find((d) => d.filename === visualPdfName) ?? items[0])?.id
  } finally {
    await ctx.close()
  }
}

const browser = await chromium.launch()
const all = routes(await pickDocument(browser)).filter((r) => !only || only.has(r.name))
const report: Entry[] = []

if (!values['no-shots']) {
  for (const [kind, opts] of [
    ['desktop', desktop],
    ['mobile', phone(390)],
  ] as const) {
    for (const scheme of ['light', 'dark'] as const) {
      const pass = `${kind}-${scheme}`
      const dir = join(out, pass)
      mkdirSync(dir, { recursive: true })
      const { ctx, page, visit } = await openContext(browser, opts, scheme)
      for (const r of all.filter((x) => x.key)) {
        const e = await visit(r, pass)
        if (!e.fail) await page.screenshot({ path: join(dir, `${r.name}.png`), fullPage: true })
        report.push(e)
        process.stdout.write('.')
      }
      await ctx.close()
    }
  }
  process.stdout.write('\n')
}

const overflowDir = join(out, 'overflow')
mkdirSync(overflowDir, { recursive: true })
const overflowing: Entry[] = []
for (const width of [360, 390]) {
  const pass = `overflow-${width}`
  const { ctx, page, visit } = await openContext(browser, phone(width), 'light')
  for (const r of all) {
    const e = await visit(r, pass)
    if (e.probe && e.probe.scrollWidth > e.probe.viewport) {
      overflowing.push(e)
      await page.screenshot({ path: join(overflowDir, `${width}-${r.name}.png`) })
    }
    report.push(e)
    process.stdout.write('.')
  }
  await ctx.close()
}
process.stdout.write('\n')
await browser.close()

mkdirSync(out, { recursive: true })
writeFileSync(join(out, 'report.json'), `${JSON.stringify(report, null, 1)}\n`)

const failed = report.filter((e) => e.fail)
const noisy = report.filter((e) => e.console.length || e.http.length)
const shots = report.filter((e) => !e.pass.startsWith('overflow') && !e.fail).length
console.log(`visual: ${shots} screenshots, ${all.length} routes checked at 360 and 390 -> ${out}`)
for (const e of failed) console.log(`FAILED   ${e.pass} ${e.path}: ${e.fail}`)
for (const e of noisy) {
  console.log(`ERRORS   ${e.pass} ${e.path}: ${[...e.http, ...e.console].slice(0, 3).join('; ')}`)
}
if (overflowing.length === 0) console.log('overflow: none')
for (const e of overflowing) {
  const p = e.probe as Probe
  console.log(`OVERFLOW ${p.viewport}px ${e.path}: page ${p.scrollWidth}px wide`)
  for (const c of p.culprits) console.log(`           ${c}`)
}
if (values.strict && (overflowing.length || failed.length)) process.exit(1)
