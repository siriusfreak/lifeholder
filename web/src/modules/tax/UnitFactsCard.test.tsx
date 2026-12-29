import type { MessageInitShape } from '@bufbuild/protobuf'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type {
  TaxUnitSharingMemberSchema,
  TaxUnitSharingSchema,
} from '../../gen/lifeholder/tax/v1/tax_pb.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import {
  type Call,
  ME,
  preloadViews,
  recorder,
  SPOUSE,
  taxTransport,
} from './fixtures.test-utils.ts'

setupMswServer()
preloadViews()

type SharingInit = MessageInitShape<typeof TaxUnitSharingSchema>
type MemberInit = MessageInitShape<typeof TaxUnitSharingMemberSchema>

const anna: MemberInit = {
  personId: 'p1',
  userId: ME,
  displayName: 'Anna',
  role: 'de:taxpayer',
  me: true,
}
const boris: MemberInit = {
  personId: 'p2',
  userId: SPOUSE,
  displayName: 'Boris',
  role: 'de:spouse',
  shared: true,
}

const sharing = (
  over: { available?: boolean; neededFacts?: string[]; members?: MemberInit[] } = {},
): SharingInit => ({
  year: 2025,
  available: true,
  unitKind: 'de:couple',
  neededFacts: [],
  members: [anna, boris],
  ...over,
})

const path = '/papers/tax/2025/year/params'

describe('UnitFactsCard', () => {
  it('says a German year needs nothing and switches only the caller', async () => {
    const calls: Call[] = []
    const rec = recorder(calls)
    let current = sharing()
    const { transport } = taxTransport({
      tax: {
        getTaxUnitSharing: () => ({ sharing: current }),
        updateTaxUnitSharing: rec((req: { shared: boolean }) => {
          current = sharing({ members: [{ ...anna, shared: req.shared }, boris] })
          return { sharing: current }
        }),
      },
    })
    const { user } = renderApp({ path, transport, locale: 'en' })
    const card = await screen.findByTestId('tax-unit-sharing')
    expect(within(card).getByTestId('tax-unit-sharing-intro').textContent).toMatch(
      /needs no member’s private figures/,
    )
    expect(within(card).getByTestId(`tax-unit-member-${ME}`).textContent).toMatch(
      /Anna \(you\).*does not share/,
    )
    expect(within(card).getByTestId(`tax-unit-member-${SPOUSE}`).textContent).toMatch(
      /Boris.*shares/,
    )
    await user.click(within(card).getByTestId('tax-unit-sharing-toggle'))
    await waitFor(() =>
      expect(calls).toEqual([
        { method: 'updateTaxUnitSharing', req: { year: 2025, shared: true } },
      ]),
    )
    await waitFor(() =>
      expect(screen.getByTestId('tax-unit-sharing-toggle').textContent).toBe('Stop sharing'),
    )
  })

  it('names the facts a year needs and when a member’s totals were written', async () => {
    const { transport } = taxTransport({
      tax: {
        getTaxUnitSharing: () => ({
          sharing: sharing({
            neededFacts: ['balances_at.20250101'],
            members: [
              { personId: 'p1', userId: ME, displayName: 'Anna', role: 'nl:partner', me: true },
              {
                personId: 'p2',
                userId: SPOUSE,
                displayName: 'Boris',
                role: 'nl:partner',
                shared: true,
                computedAt: { seconds: BigInt(Date.UTC(2026, 0, 2) / 1000), nanos: 0 },
              },
            ],
          }),
        }),
      },
    })
    renderApp({ path, transport, locale: 'en' })
    const card = await screen.findByTestId('tax-unit-sharing')
    expect(within(card).getByTestId('tax-unit-sharing-intro').textContent).toMatch(
      /balances_at\.20250101/,
    )
    expect(within(card).getByTestId(`tax-unit-member-${SPOUSE}`).textContent).toMatch(/totals of/)
  })

  it('is hidden without a stored unit of two, and when the server does not answer', async () => {
    for (const tax of [
      { getTaxUnitSharing: () => ({ sharing: sharing({ available: false }) }) },
      { getTaxUnitSharing: () => ({ sharing: sharing({ members: [anna] }) }) },
      {},
    ]) {
      const { transport } = taxTransport({ tax })
      const { unmount } = renderApp({ path, transport, locale: 'en' })
      await screen.findByTestId('tax-persons')
      expect(screen.queryByTestId('tax-unit-sharing')).toBeNull()
      unmount()
    }
  })
})
