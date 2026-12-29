import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import {
  compareBoundaries,
  crossings,
  exemptionCount,
  importSpecifiers,
  isPackPort,
  isPluginPort,
  unitOf,
} from './moduleBoundaries.ts'

// The module boundary lint (ADR 0001 §10): no web module, plugin or pack imports another one's
// files, except the imports moduleBoundaries.exemptions.json still lists. The list only shrinks:
// an import that stops crossing must leave it (stale), a new one is refused, and CEILING is the
// most it may hold; a change that removes exemptions lowers it, nothing raises it. Vitest runs in
// web/. It was 74 (F6); the wave-3 integration raised it to 83 for the German tax pack's
// jurisdiction slot (T4), and the final review of wave 3 made the pack's imports of the module's
// packApi.ts a rule (isPackPort) instead of exemptions: 79, the five left being test fixtures of
// the tax module and the pack that read each other's files. Wave 7 (W1) moved the bank and broker
// cards into their plugins, which reach money, invest and syshealth through each module's
// pluginApi.ts (isPluginPort): 75.
const CEILING = 75

const { $comment: _, ...exempt } = JSON.parse(
  readFileSync('src/app/moduleBoundaries.exemptions.json', 'utf8'),
) as Record<string, string[]> & { $comment: string }

describe('module boundaries', () => {
  it('no unit imports another but through the exemptions, which list only what still crosses', () => {
    const report = compareBoundaries(crossings('.'), exempt)
    expect(report.unlisted, 'imports across units: use the shell, or a manifest field').toEqual([])
    expect(report.stale, 'exemptions no import needs any more: delete them').toEqual([])
  })

  it('holds no more exemptions than its ceiling', () => {
    expect(exemptionCount(exempt)).toBeLessThanOrEqual(CEILING)
  })
})

describe('the lint itself', () => {
  it('reads every kind of import, and not the commented ones', () => {
    const src = [
      "import { a } from '../money/keys.ts'",
      "import type { B } from '../tasks/types.ts'",
      'import {',
      '  c,',
      "} from '../documents/c.ts'",
      "export { d } from '../share/d.ts'",
      "import './own.css'",
      "const e = () => import('../rent/RentPage.tsx')",
      "vi.mock('../fees/api.ts', () => ({}))",
      "// import { x } from '../nope/x.ts'",
      "import { react } from 'react'",
    ].join('\n')
    expect(importSpecifiers(src).sort()).toEqual([
      '../documents/c.ts',
      '../fees/api.ts',
      '../money/keys.ts',
      '../rent/RentPage.tsx',
      '../share/d.ts',
      '../tasks/types.ts',
      './own.css',
    ])
  })

  it('knows the units: core modules, plugins and packs, not the registry or the shell', () => {
    expect(unitOf('src/modules/money/keys.ts')).toBe('src/modules/money')
    expect(unitOf('src/modules/registry.ts')).toBeUndefined()
    expect(unitOf('src/plugins/enablebanking/index.ts')).toBe('src/plugins/enablebanking')
    expect(unitOf('src/packs/de/tax/Card.tsx')).toBe('src/packs/de')
    expect(unitOf('src/app/nav.tsx')).toBeUndefined()
  })

  it("lets a pack reach a module through the module's packApi.ts only", () => {
    expect(isPackPort('src/packs/de/tax/Card.tsx', 'src/modules/tax/packApi.ts')).toBe(true)
    expect(isPackPort('src/packs/de/tax/Card.tsx', 'src/modules/tax/rpc.ts')).toBe(false)
    expect(isPackPort('src/packs/de/tax/Card.tsx', 'src/modules/tax/sub/packApi.ts')).toBe(false)
    expect(isPackPort('src/modules/money/x.ts', 'src/modules/tax/packApi.ts')).toBe(false)
    expect(isPackPort('src/plugins/x/Card.tsx', 'src/modules/tax/packApi.ts')).toBe(false)
  })

  it("lets a plugin reach a module through the module's pluginApi.ts only", () => {
    const card = 'src/plugins/enablebanking/BankSettingsCard.tsx'
    expect(isPluginPort(card, 'src/modules/money/pluginApi.ts')).toBe(true)
    expect(isPluginPort(card, 'src/modules/money/bank.tsx')).toBe(false)
    expect(isPluginPort(card, 'src/modules/money/sub/pluginApi.ts')).toBe(false)
    expect(isPluginPort(card, 'src/modules/tax/packApi.ts')).toBe(false)
    expect(isPluginPort('src/modules/invest/x.ts', 'src/modules/money/pluginApi.ts')).toBe(false)
    expect(isPluginPort('src/packs/de/tax/Card.tsx', 'src/modules/money/pluginApi.ts')).toBe(false)
  })

  it('reports what is not listed and what is listed for nothing', () => {
    const found = { 'src/modules/a/x.ts': ['src/modules/b/y.ts', 'src/modules/c/z.ts'] }
    const listed = { 'src/modules/a/x.ts': ['src/modules/b/y.ts', 'src/modules/d/w.ts'] }
    expect(compareBoundaries(found, listed)).toEqual({
      unlisted: ['src/modules/a/x.ts -> src/modules/c/z.ts'],
      stale: ['src/modules/a/x.ts -> src/modules/d/w.ts'],
    })
  })
})
