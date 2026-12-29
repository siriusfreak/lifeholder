import { screen, waitFor } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { catalogue, finding, preloadViews, taxTransport } from './fixtures.test-utils.ts'
import { collectTaxPacks, formChip, packSections, taxPack } from './packSlot.tsx'
import type { TaxPack } from './packTypes.ts'

setupMswServer()
preloadViews()

const none = () => null

describe('the tax packs of the build', () => {
  it('finds the German pack by its jurisdiction', () => {
    const de = taxPack('DE')
    expect(de?.jurisdiction).toBe('DE')
    expect(Object.keys(de?.sections?.year ?? {})).toEqual(['bescheid', 'simulator'])
    expect(de?.cards?.['declaration.checks']).toBeDefined()
    expect(taxPack('NL')).toBeUndefined()
    expect(taxPack(undefined)).toBeUndefined()
    expect(packSections('year')).toEqual(['bescheid', 'simulator'])
    expect(packSections('expenses')).toEqual([])
  })

  it('refuses a pack whose jurisdiction is not its folder, and a pack twice', () => {
    const pack = (jurisdiction: string): { default: TaxPack } => ({ default: { jurisdiction } })
    expect(() => collectTaxPacks({ '../../packs/nl/tax/pack.ts': pack('DE') })).toThrow(/declares/)
    expect(() =>
      collectTaxPacks({
        '../../packs/nl/tax/pack.ts': pack('NL'),
        '../../packs/NL/tax/pack.ts': pack('NL'),
      }),
    ).toThrow(/twice/)
    const nl: TaxPack = { jurisdiction: 'NL', sections: { year: { box3: none } } }
    expect(collectTaxPacks({ '../../packs/nl/tax/pack.ts': { default: nl } }).get('NL')).toBe(nl)
    expect(packSections('year', [nl])).toEqual(['box3'])
  })

  it('names a finding’s form on its chip by the pack’s short name, else by its key', () => {
    const de = taxPack('DE')
    expect(formChip(de, 'Haushaltsnahe')).toBe('§35a')
    expect(formChip(de, 'main')).toBe('ESt')
    expect(formChip(de, 'KAP')).toBe('KAP')
    // A form named like a member of Object.prototype is a key like any other.
    expect(formChip(de, 'constructor')).toBe('constructor')
    expect(formChip(undefined, 'Haushaltsnahe')).toBe('Haushaltsnahe')
  })
})

// A year whose tax system has no pack in the build (here a jurisdiction "XX" with the German
// lists) shows the core's sections and cards only: the German ones are the pack's.
describe('a year without a pack', () => {
  const foreign = () => {
    const c = catalogue(2025)
    c.jurisdiction = 'XX'
    return taxTransport({ tax: { getTaxCatalogue: () => ({ catalogue: c }) } })
  }

  it('has the parameters but no Bescheid or simulator, and an address of them lands on «Год»', async () => {
    const { transport } = foreign()
    const { router } = renderApp({ path: '/papers/tax/2025/year/bescheid', transport })
    await screen.findAllByTestId('tax-param')
    await waitFor(() => expect(router.state.location.pathname).toBe('/papers/tax/2025/year/params'))
    expect(screen.getByTestId('tax-section-params')).toBeInTheDocument()
    expect(screen.queryByTestId('tax-section-bescheid')).not.toBeInTheDocument()
    expect(screen.queryByTestId('tax-section-simulator')).not.toBeInTheDocument()
  })

  it('shows the findings without the German small checks', async () => {
    const { transport } = foreign()
    renderApp({ path: '/papers/tax/2025/declaration/checks', transport })
    await screen.findByTestId('tax-checks-findings')
    expect(screen.queryByTestId('tax-checks')).not.toBeInTheDocument()
  })

  it('shows a finding’s form by its key on the chip, a German year by the pack’s short name', async () => {
    const f35a = { ...finding, form: 'Haushaltsnahe', deadline: '' }
    const c = catalogue(2025)
    c.jurisdiction = 'XX'
    const xx = taxTransport({
      findings: [f35a],
      tax: { getTaxCatalogue: () => ({ catalogue: c }) },
    })
    const { unmount } = renderApp({
      path: '/papers/tax/2025/declaration/checks',
      transport: xx.transport,
    })
    const plain = await screen.findByTestId('tax-finding')
    expect(plain).toHaveTextContent('Haushaltsnahe')
    expect(plain).not.toHaveTextContent('§35a')
    unmount()
    const de = taxTransport({ findings: [f35a] })
    renderApp({ path: '/papers/tax/2025/declaration/checks', transport: de.transport })
    expect(await screen.findByTestId('tax-finding')).toHaveTextContent('§35a')
  })

  it('keeps the German sections for a German year', async () => {
    const { transport } = taxTransport()
    renderApp({ path: '/papers/tax/2025/year/params', transport })
    expect(await screen.findByTestId('tax-section-bescheid')).toBeInTheDocument()
    expect(screen.getByTestId('tax-section-simulator')).toBeInTheDocument()
  })
})
