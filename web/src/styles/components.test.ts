import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

// Vitest stubs CSS imports (even ?raw), so the stylesheets are read from disk.
const read = (path: string) => readFileSync(new URL(path, import.meta.url), 'utf8')
const componentsCss = read('./components.css')
const moneyCss = read('../modules/money/money.css')
const trackerCss = read('../ui/kit/RecordTracker.css')
const formDrawerCss = read('../ui/kit/FormDrawer.css')

// jsdom does no layout, so these pin the CSS rules the live smoke run needed against phone overflow
// and the amount column being pushed out of view at 1440px.
// All declarations of top-level rules that list selector (later rules win, as in the cascade).
function rule(css: string, selector: string): string {
  const flat = css.replace(/\/\*[\s\S]*?\*\//g, '')
  let out = ''
  for (const m of flat.matchAll(/([^{}]+)\{([^}]*)\}/g)) {
    const selectors = (m[1] ?? '').split(',').map((s) => s.trim())
    if (selectors.includes(selector)) out += m[2] ?? ''
  }
  return out
}

describe('layout guards from the live smoke run', () => {
  it.each(['select.fld', '.field > select', '.field > .fld'])(
    'caps %s at its container width',
    (selector) => {
      const body = rule(componentsCss, selector)
      expect(body).toMatch(/max-width:\s*100%/)
      expect(body).toMatch(/min-width:\s*0/)
    },
  )

  it('shortens long account names in the transactions table', () => {
    const body = rule(moneyCss, '.tx-account')
    expect(body).toMatch(/max-width:\s*\d+px/)
    expect(body).toMatch(/text-overflow:\s*ellipsis/)
    expect(body).toMatch(/white-space:\s*nowrap/)
    expect(body).toMatch(/overflow:\s*hidden/)
  })

  it('keeps the receipts table action menu and full dates visible', () => {
    // The cells clip overflow: a 48px action column cut the menu trigger, 96px cut «15.11.2026».
    expect(
      Number(rule(moneyCss, '.rc-table .rc-act').match(/width:\s*(\d+)px/)?.[1]),
    ).toBeGreaterThanOrEqual(72)
    expect(rule(moneyCss, '.rc-cell.rc-act')).toMatch(/overflow:\s*visible/)
    expect(
      Number(rule(moneyCss, '.rc-table .rc-date').match(/width:\s*(\d+)px/)?.[1]),
    ).toBeGreaterThanOrEqual(110)
  })

  it('gives the receipts payment line the full row at phone width', () => {
    // As a fifth table column it squeezed merchant and payment to a few letters at 390px.
    expect(moneyCss).toMatch(/\.rc-table td\.rc-pay-col \{\s*grid-area: 2 \/ 1 \/ 3 \/ -1;/)
    expect(moneyCss).toMatch(/\.rc-table tr \{\s*display: grid;/)
  })

  it('folds the record tracker by its own width, with 44px decisions on a phone', () => {
    // The list measures itself (beside a docked drawer the page is narrow on a wide window).
    expect(rule(trackerCss, '.kit-record-tracker-list')).toMatch(/container:\s*kit-tracker/)
    expect(trackerCss).toMatch(/@container kit-tracker \(max-width:\s*\d+px\)/)
    // The open button of a row and a phone card's decisions keep the touch size.
    expect(rule(trackerCss, '.kit-record-tracker-open')).toMatch(
      /min-height:\s*var\(--target-min\)/,
    )
    expect(trackerCss).toMatch(
      /\.kit-record-tracker-decisions > button \{[^}]*min-height:\s*var\(--target-min\)/,
    )
  })

  it('keeps two form fields side by side only where they fit', () => {
    expect(rule(formDrawerCss, '.kit-form-drawer-row')).toMatch(
      /grid-template-columns:\s*repeat\(2, minmax\(0, 1fr\)\)/,
    )
    expect(formDrawerCss).toMatch(/@media \(max-width:\s*\d+px\)/)
  })

  it('keeps the sticky drawer action bar flush on its bottom edge', () => {
    // .drawer-actions sticks at bottom: 0 of the drawer body; bottom padding on the body left a
    // 20px gap under «Подтвердить / Правило…» with the scrolled text showing through it.
    const drawerCss = read('../ui/Drawer.css')
    expect(rule(drawerCss, '.ui-drawer-body')).toMatch(/padding:\s*\S+\s+\S+\s+0;/)
    expect(rule(moneyCss, '.drawer-actions')).toMatch(/bottom:\s*0/)
  })

  it('lifts toasts over the phone bottom bar wherever the bar shows', () => {
    // The bar shows below 760px; a toast lifted only below 560px covered its tabs at 561-760px.
    const shellCss = read('../app/Shell.module.css')
    const toastCss = read('../ui/kit/Toast.css')
    const barBreakpoint = shellCss.match(
      /@media \(max-width: (\d+)px\) \{[^@]*?\.bnav \{[^}]*display: grid;/,
    )?.[1]
    expect(barBreakpoint).toBe('760')
    expect(toastCss).toMatch(
      new RegExp(
        `@media \\(max-width: ${barBreakpoint}px\\) \\{\\s*\\.kit-toast-region \\{\\s*bottom:`,
      ),
    )
  })

  it('lets every page fill the content area', () => {
    // «Кто кому должен», «Снять и отправить» and «Наличные» were capped at 760-820px and left half
    // of a wide screen empty while the other pages stretched. A page lays wide content out in
    // columns (.cols) and caps only its paragraphs, in ch.
    // The glob only lists the files (nothing is imported); they are read from disk as above.
    const capped: string[] = []
    // The pack modules' pages too (pension and health in packs/de since K12).
    for (const path of Object.keys(
      import.meta.glob(['../modules/*/*.css', '../packs/*/*/*.css']),
    )) {
      const css = read(path)
      for (const selector of css.match(/^\.[a-z-]+-page(?= \{)/gm) ?? []) {
        if (/max-width:\s*\d+(px|rem|em)/.test(rule(css, selector)))
          capped.push(`${path} ${selector}`)
      }
    }
    expect(capped).toEqual([])
  })
})

// Every stylesheet and source file under src, listed by the glob (nothing is imported) and read from
// disk as above. Tests are left out: they quote CSS on purpose.
const cssFiles = Object.keys(import.meta.glob('../**/*.css'))
const sourceFiles = Object.keys(import.meta.glob('../**/*.{ts,tsx}')).filter(
  (path) => !/\.test\.tsx?$/.test(path),
)
const stripComments = (css: string) => css.replace(/\/\*[\s\S]*?\*\//g, '')

describe('design tokens', () => {
  it('defines every custom property the stylesheets and inline styles use', () => {
    // A var() whose property nobody defines falls back to its hard-coded light colour (or to
    // nothing), so the dark theme silently skipped it: --warn/--danger/--ok on the utilities page,
    // --line/--paper/--ink on the cancellation letter. A fallback does not excuse it.
    const defined = new Set<string>()
    for (const path of cssFiles) {
      for (const m of stripComments(read(path)).matchAll(/(--[\w-]+)\s*:/g)) defined.add(m[1] ?? '')
    }
    // Properties set at runtime: style={{ '--x': v }} and el.style.setProperty('--x', v).
    for (const path of sourceFiles) {
      for (const m of read(path).matchAll(/['"](--[\w-]+)['"]\s*[:,]/g)) defined.add(m[1] ?? '')
    }
    // React Aria sets these on its popovers (the width of the field that opened one).
    for (const name of ['--trigger-width']) defined.add(name)
    const undefinedUses: string[] = []
    for (const path of [...cssFiles, ...sourceFiles]) {
      const text = path.endsWith('.css') ? stripComments(read(path)) : read(path)
      for (const m of text.matchAll(/var\(\s*(--[\w-]+)/g)) {
        if (!defined.has(m[1] ?? '')) undefinedUses.push(`${path} ${m[1]}`)
      }
    }
    expect(undefinedUses).toEqual([])
  })

  it('leaves the chip tones to the kit', () => {
    // utilities.css redefined .chip.red with light-only fallbacks; once its lazy page had loaded,
    // every red chip in the app turned light-red, in the dark theme too.
    const overrides: string[] = []
    for (const path of cssFiles) {
      if (path === './components.css') continue
      for (const m of stripComments(read(path)).matchAll(/([^{}]+)\{/g)) {
        for (const selector of (m[1] ?? '').split(',').map((s) => s.trim())) {
          if (/^\.chip\.(teal|amber|red|blue|gray|priv)$/.test(selector))
            overrides.push(`${path} ${selector}`)
        }
      }
    }
    expect(overrides).toEqual([])
  })
})

describe('button kit', () => {
  const kit = stripComments(componentsCss)

  it.each(['.btn.pri', '.btn.ghost', '.btn.icon', '.btn.danger', '.btn.sm', '.btn.link'])(
    'defines the %s variant',
    (selector) => {
      expect(rule(kit, selector)).not.toBe('')
    },
  )

  it('keeps the 44px touch target for compact buttons', () => {
    expect(kit).toMatch(/@media \(pointer: coarse\) \{\s*\.btn,\s*\.btn\.sm,/)
  })

  it('has an amber notice for warnings', () => {
    expect(rule(kit, '.notice.warn')).toMatch(/background:\s*var\(--amber-bg\)/)
  })

  it('leaves button variants to the kit', () => {
    // Six modules each had their own red button (.rcv-danger, .inv-danger, .sh-danger, …), two
    // their own small one, and .btn.link lived in invest.css: it styled the links elsewhere only
    // after the invest page had been opened.
    const local: string[] = []
    for (const path of cssFiles) {
      if (path === './components.css') continue
      for (const m of stripComments(read(path)).matchAll(/([^{}]+)\{/g)) {
        for (const selector of (m[1] ?? '').split(',').map((s) => s.trim())) {
          if (/^\.btn\.(link|pri|primary|danger|sm|small|[\w-]+-(danger|sm|small))$/.test(selector))
            local.push(`${path} ${selector}`)
          if (/^\.[\w-]+-danger$/.test(selector)) local.push(`${path} ${selector}`)
        }
      }
    }
    expect(local).toEqual([])
  })
})
