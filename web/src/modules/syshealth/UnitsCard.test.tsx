import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { I18nProvider } from '../../i18n/I18nProvider.tsx'
import { type UnitReport, UnitsCard } from './UnitsCard.tsx'

const report: UnitReport = {
  profile: 'official',
  units: [
    { id: 'identity', kind: 'module', status: 'enabled', version: 'dev', module: 'lifeholder' },
    { id: 'rent', kind: 'module', status: 'disabled', version: 'dev', module: 'lifeholder' },
    {
      id: 'pension',
      kind: 'module',
      status: 'dependency',
      requires: 'tax',
      version: 'dev',
      module: 'lifeholder',
    },
    {
      id: 'example',
      kind: 'plugin',
      status: 'enabled',
      version: '0.1.0',
      module: 'lifeholder',
      package: 'lifeholder/plugins/example',
      title: 'Example notes',
      system_fanout: 'the periodic fetch enumerates the members',
      egress: ['feed.example.org'],
      tools: ['example_list_notes'],
    },
    { id: 'de', kind: 'pack', status: 'enabled', version: '0.1.0', module: 'lifeholder' },
    { id: 'nl', kind: 'pack', status: 'not_applicable', version: '0.1.0', module: 'lifeholder' },
  ],
}

const renderCard = (load: () => Promise<UnitReport>) =>
  render(
    <I18nProvider initialLocale="en">
      <UnitsCard load={load} />
    </I18nProvider>,
  )

describe('UnitsCard', () => {
  it('lists the plugins with their trust facts, the packs and the modules left out', async () => {
    renderCard(() => Promise.resolve(report))
    const plugin = await screen.findByTestId('unit-example')
    expect(plugin.textContent).toContain('Example notes')
    expect(plugin.textContent).toContain('System role: the periodic fetch enumerates the members')
    expect(plugin.textContent).toContain('Network: feed.example.org')
    expect(plugin.textContent).toContain('Agent tools: example_list_notes')
    expect(plugin.textContent).toContain('Code: lifeholder/plugins/example 0.1.0')
    expect(screen.getByTestId('unit-nl').textContent).toContain('Not for this country')
    expect(screen.getByTestId('units-modules').textContent).toBe('identity')
    expect(screen.getByTestId('unit-rent').textContent).toContain('Disabled by configuration')
    expect(screen.getByTestId('unit-pension').textContent).toContain('Disabled: needs tax')
  })

  it('says so when the build has no plugins', async () => {
    renderCard(() =>
      Promise.resolve({ ...report, units: report.units.filter((u) => u.kind !== 'plugin') }),
    )
    expect(await screen.findByText('This build has no plugins.')).toBeTruthy()
  })

  it('reports a failed load', async () => {
    renderCard(() => Promise.reject(new Error('down')))
    expect(await screen.findByText('The units could not be loaded.')).toBeTruthy()
  })
})
