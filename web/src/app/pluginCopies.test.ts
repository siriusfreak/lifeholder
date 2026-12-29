import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'
import { plugins } from '../modules/registry.ts'

// The plugins' web folders (ADR 0001 §10): plugins/<id>/web is the source, web/src/plugins/<id>
// the committed copy the web build reads (`make web-plugins`, the Dockerfile). An edit made to the
// copy alone would be lost at the next copy, one made to the source alone would not be built: both
// fail here, as `make gen-check` fails in CI. Vitest runs in web/.
const SOURCES = '../plugins'
const COPIES = 'src/plugins'

// The files under dir, relative to it, without the CSS Modules' generated types.
function files(dir: string): string[] {
  return readdirSync(dir, { recursive: true, encoding: 'utf8' })
    .map((f) => f.split('\\').join('/'))
    .filter((f) => !f.endsWith('.module.css.d.ts') && statSync(join(dir, f)).isFile())
    .sort()
}

const withWeb = readdirSync(SOURCES, { withFileTypes: true })
  .filter((e) => e.isDirectory() && existsSync(join(SOURCES, e.name, 'web')))
  .map((e) => e.name)
  .sort()
const copies = readdirSync(COPIES, { withFileTypes: true })
  .filter((e) => e.isDirectory())
  .map((e) => e.name)
  .sort()

describe("the plugins' web folders", () => {
  it('are copied, one folder per plugin that has one, and nothing else', () => {
    expect(copies, 'run `make web-plugins`').toEqual(withWeb)
  })

  it.each(withWeb)('%s: the copy is the source, file by file', (id) => {
    const src = join(SOURCES, id, 'web')
    const copy = join(COPIES, id)
    expect(files(copy), 'run `make web-plugins`').toEqual(files(src))
    for (const f of files(src))
      expect(readFileSync(join(copy, f), 'utf8'), `${id}/${f}: edit plugins/${id}/web`).toBe(
        readFileSync(join(src, f), 'utf8'),
      )
  })

  it.each(withWeb)('%s: is a unit of this repository, named by its manifest', (id) => {
    expect(existsSync(join(SOURCES, id, 'lifeholder.unit.yaml'))).toBe(true)
    const manifest = plugins.find((p) => p.id === id)
    // A plugin with pages exports a module manifest instead; none does yet.
    expect(manifest?.requires).toContain(id)
  })
})
