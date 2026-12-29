import { readdirSync, readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { modules } from '../modules/registry.ts'
import { healthNames, jobLabel } from '../modules/syshealth/labels.ts'

// What the web manifests say about the server (ADR 0001 §10), checked against the server's own
// composition golden (server/testdata, the modules and jobs of the full build) and the
// packs' unit manifests. Vitest runs in web/.
const golden = JSON.parse(readFileSync('../server/testdata/composition.golden.json', 'utf8')) as {
  modules: string[]
  jobs: { kind: string }[]
  periodic_jobs: { kind: string }[]
}
const packs = readdirSync('../packs', { withFileTypes: true })
  .filter((d) => d.isDirectory())
  .map((d) => d.name)

describe('module manifests and the server', () => {
  it('require only units the server has', () => {
    const units = new Set([...golden.modules, ...packs])
    for (const m of modules) {
      for (const u of m.requires ?? []) expect(units.has(u), `${m.id} requires ${u}`).toBe(true)
    }
  })

  it('name a unit for every module but the shell’s own', () => {
    // Home's decision queue reads the platform's actions, which every build has.
    const own = modules.filter((m) => !m.requires?.length).map((m) => m.id)
    expect(own).toEqual(['decisions'])
  })
})

describe('health labels', () => {
  it('have the same non-empty keys in ru and en', () => {
    for (const m of modules) {
      if (!m.health) continue
      expect(Object.keys(m.health.en).sort(), m.id).toEqual(Object.keys(m.health.ru).sort())
      for (const [k, v] of Object.entries(m.health.ru)) {
        expect(v.trim(), `${m.id} ru.${k}`).not.toBe('')
        expect(m.health.en[k as keyof typeof m.health.en]?.trim(), `${m.id} en.${k}`).not.toBe('')
      }
    }
  })

  it('name the jobs as before they moved into the manifests', () => {
    expect(jobLabel('ru', 'finance.categorize')).toBe('Банки: категории платежей')
    expect(jobLabel('en', 'documents.extract')).toBe('Documents: read a document')
    expect(jobLabel('ru', 'shipments.track')).toBe('DHL: отслеживание посылки')
    expect(jobLabel('ru', 'gmail.label')).toBe('Gmail: ярлыки')
    expect(jobLabel('ru', 'tax.evaluate')).toBe('Налоги: пересчёт года')
    expect(jobLabel('ru', 'search.embed')).toBe('Поиск: индексация записи')
    // A kind without a name of its own is named by its unit, from the unit's manifest.
    expect(jobLabel('ru', 'rent.reconcile')).toBe('Аренда: фоновая задача')
    expect(jobLabel('en', 'notify.deliver')).toBe('Notifications: background job')
    expect(jobLabel('ru', 'actions.execute')).toBe('Действия: фоновая задача')
    expect(jobLabel('ru', 'nobody.knows')).toBe('nobody.knows')
  })

  it('name every unit that runs jobs (but agent, which never had a name)', () => {
    const names = healthNames(modules)
    const units = new Set(
      [...golden.jobs, ...golden.periodic_jobs].map((j) => j.kind.split('.')[0] ?? ''),
    )
    const unnamed = [...units].filter((u) => !names('ru').has(`area.${u}`)).sort()
    expect(unnamed).toEqual(['agent'])
  })

  it('refuse a manifest naming what syshealth names itself', () => {
    const health = {
      ru: { 'area.tax': 'Налоги' },
      en: { 'area.tax': 'Taxes' },
      de: { 'area.tax': 'Steuern' },
    }
    expect(() => healthNames([{ id: 'x', health }])).toThrow(/syshealth's own/)
    const own = healthNames([
      {
        id: 'x',
        health: { ru: { 'area.x': 'Икс' }, en: { 'area.x': 'X' }, de: { 'area.x': 'X' } },
      },
    ])
    expect(jobLabel('en', 'x.y', own)).toBe('X: background job')
  })
})
