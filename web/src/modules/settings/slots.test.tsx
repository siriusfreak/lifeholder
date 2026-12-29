import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { defineModule, type ModuleManifest } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { setTestMe } from '../../test/identity.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { modules, plugins } from '../registry.ts'
import { settingsSlots } from './slots.tsx'

setupMswServer()

const CARDS = [
  'google-card',
  'drive-settings',
  'pdf-passwords',
  'calendar-settings',
  'bank-settings',
  'settings-brokers',
]

// The cards of the connections section and the rows after them, in document order.
async function connections(): Promise<string[]> {
  const section = await screen.findByTestId('settings-connections')
  await within(section).findByTestId('settings-datev')
  return [...section.querySelectorAll('[data-testid]')]
    .map((e) => e.getAttribute('data-testid') ?? '')
    .filter((id) => [...CARDS, 'settings-datev'].includes(id))
}

function m(id: string, order: number, settings: ModuleManifest['settings']): ModuleManifest {
  return defineModule({
    id,
    messages: defineMessages({ ru: { t: 'т' }, en: { t: 't' } }),
    navLabelKey: 't',
    icon: 'doc',
    hub: 'home',
    order,
    path: `/${id}`,
    scope: 'household',
    routes: [],
    eventKinds: {},
    ...(settings ? { settings } : {}),
  })
}

describe('settings slots', () => {
  const load = async () => ({ default: () => null })

  it('orders a section’s cards by order, then module order, then id', () => {
    const got = settingsSlots(
      [
        m('a', 1, [
          { id: 'late', section: 'connections', order: 30, load },
          { id: 'z', section: 'connections', order: 10, load },
          { id: 'home', section: 'household', order: 1, load },
        ]),
        m('b', 2, [
          { id: 'y', section: 'connections', order: 10, load },
          { id: 'first', section: 'connections', order: 5, load },
        ]),
        m('c', 3, undefined),
      ],
      'connections',
    )
    expect(got.map((s) => s.key)).toEqual(['b:first', 'a:z', 'b:y', 'a:late'])
  })

  it('the six connection cards come from their modules and plugins, in the order Settings had them', async () => {
    const owners = settingsSlots([...modules, ...plugins], 'connections').map((s) => s.key)
    expect(owners).toEqual([
      'inbox:google',
      'documents:drive',
      'documents:pdfPasswords',
      'documents:calendar',
      'enablebanking:banks',
      'ibkr:brokers',
    ])
    renderApp({ path: '/system/settings?section=connections' })
    await waitFor(async () => expect(await connections()).toEqual([...CARDS, 'settings-datev']))
  })

  const allUnits = () => new Set([...modules, ...plugins].flatMap((x) => x.requires ?? []))

  it('leaves out the card of a module the server does not enable', async () => {
    const units = allUnits()
    units.delete('documents')
    setTestMe({ enabledModules: [...units].sort() })
    renderApp({ path: '/system/settings?section=connections' })
    const left = CARDS.filter(
      (c) => !['drive-settings', 'pdf-passwords', 'calendar-settings'].includes(c),
    )
    await waitFor(async () => expect(await connections()).toEqual([...left, 'settings-datev']))
  })

  it('leaves out the card of a plugin the server does not enable (enablebanking not configured)', async () => {
    const units = allUnits()
    units.delete('enablebanking')
    setTestMe({ enabledModules: [...units].sort() })
    renderApp({ path: '/system/settings?section=connections' })
    const left = CARDS.filter((c) => c !== 'bank-settings')
    await waitFor(async () => expect(await connections()).toEqual([...left, 'settings-datev']))
    expect(screen.queryByTestId('bank-settings')).not.toBeInTheDocument()
  })

  it("leaves out a plugin's card when the module it extends is off, as the server does", async () => {
    // ibkr requires invest (its lifeholder.unit.yaml): with invest off the server leaves ibkr out.
    const units = allUnits()
    units.delete('invest')
    units.delete('ibkr')
    setTestMe({ enabledModules: [...units].sort() })
    renderApp({ path: '/system/settings?section=connections' })
    await waitFor(async () =>
      expect(await connections()).toEqual([...CARDS.slice(0, 5), 'settings-datev']),
    )
    expect(screen.queryByTestId('settings-brokers')).not.toBeInTheDocument()
  })
})
