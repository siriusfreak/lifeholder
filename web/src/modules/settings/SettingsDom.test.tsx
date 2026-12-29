import { prettyDOM, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'

setupMswServer()

// The DOM of Settings once every section has loaded, pinned as a file (ADR 0001 §10, roadmap F6):
// moving the connection cards into their modules' manifests, the module gate and the settings
// slots must leave it as it was. Generated ids (React's useId, React Aria's) depend on where a
// component sits in the tree, not on what the page shows, so they are numbered by their first
// appearance; the date is fixed, because the date pickers carry today as their maximum.
function normalised(el: HTMLElement): string {
  const html = prettyDOM(el, Number.POSITIVE_INFINITY, { highlight: false })
  if (html === false) return ''
  const ids = new Map<string, string>()
  return html.replace(/«[^»]+»|_r_[0-9a-z]+_|:r[0-9a-z]+:|react-aria\d*-\d+/g, (id) => {
    let n = ids.get(id)
    if (n === undefined) {
      n = `id-${ids.size + 1}`
      ids.set(id, n)
    }
    return n
  })
}

// What settles each section: its cards' own content after their queries answered.
const SETTLED = [
  'google-card',
  'drive-settings',
  'calendar-settings',
  'bank-settings',
  'settings-brokers',
  'settings-datev',
  'settings-parcels',
  'settings-history-start',
]

describe('Settings DOM', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'], now: new Date('2026-06-15T10:00:00Z') })
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  it('is unchanged once every section has loaded', async () => {
    renderApp({ path: '/system/settings' })
    const page = await screen.findByTestId('settings-page')
    for (const id of SETTLED) await screen.findByTestId(id)
    await waitFor(() =>
      expect(within(page).getByTestId('settings-parcels')).toHaveTextContent('DHL'),
    )
    await waitFor(() => expect(page.querySelector('[aria-busy="true"]')).toBeNull())
    await waitFor(() =>
      expect(within(page).getByTestId('settings-profile-name')).toHaveTextContent('Вера'),
    )
    await expect(normalised(page)).toMatchFileSnapshot('__snapshots__/settings.dom.html')
  })
})
