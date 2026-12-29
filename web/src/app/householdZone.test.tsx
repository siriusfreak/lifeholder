import { clone, create } from '@bufbuild/protobuf'
import { createConnectQueryKey } from '@connectrpc/connect-query'
import { QueryClient } from '@tanstack/react-query'
import { cleanup, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import {
  GetMeResponseSchema,
  HouseholdSchema,
  IdentityService,
} from '../gen/lifeholder/identity/v1/identity_pb.ts'
import { setTestMe, testMe } from '../test/identity.ts'
import { setupMswServer } from '../test/msw.ts'
import { renderApp } from '../test/renderApp.tsx'
import { createTestTransport } from '../test/transport.ts'
import {
  DEFAULT_HOUSEHOLD_TZ,
  householdDay,
  householdDaysUntil,
  householdZone,
  setHouseholdZone,
} from '../ui/kit/dates.ts'
import { followHouseholdZone, setMe } from './me.ts'

setupMswServer()

afterEach(() => {
  setHouseholdZone(undefined)
})

function householdIn(timezone: string) {
  const h = clone(HouseholdSchema, testMe.household ?? create(HouseholdSchema))
  h.timezone = timezone
  return h
}

function meIn(timezone: string) {
  return create(GetMeResponseSchema, { me: { ...testMe, household: householdIn(timezone) } }).me
}

describe('the household’s zone', () => {
  it('counts the household’s days in it, Berlin until it is known', () => {
    const at = new Date('2026-06-30T23:30:00Z')
    expect(householdZone()).toBe(DEFAULT_HOUSEHOLD_TZ)
    expect(householdDay(at)).toBe('2026-07-01')
    expect(setHouseholdZone('America/New_York')).toBe(true)
    expect(householdDay(at)).toBe('2026-06-30')
    expect(householdDaysUntil('2026-07-01', at)).toBe(1)
    expect(setHouseholdZone('America/New_York')).toBe(false)
    expect(setHouseholdZone('Pacific/Auckland')).toBe(true)
    expect(householdDay(at)).toBe('2026-07-01')
  })

  it('keeps the default for an empty zone or one the browser does not know', () => {
    setHouseholdZone('Asia/Tokyo')
    setHouseholdZone('Mars/Olympus_Mons')
    expect(householdZone()).toBe(DEFAULT_HOUSEHOLD_TZ)
    setHouseholdZone('Asia/Tokyo')
    setHouseholdZone('')
    expect(householdZone()).toBe(DEFAULT_HOUSEHOLD_TZ)
  })

  it('follows every GetMe answer in the cache, and the default comes back after', () => {
    const queryClient = new QueryClient()
    const transport = createTestTransport()
    queryClient.setQueryData(
      createConnectQueryKey({
        schema: IdentityService.method.getMe,
        input: {},
        transport,
        cardinality: 'finite',
      }),
      create(GetMeResponseSchema, { me: meIn('Europe/Amsterdam') }),
    )
    const stop = followHouseholdZone(queryClient, setHouseholdZone)
    // What the cache already held.
    expect(householdZone()).toBe('Europe/Amsterdam')
    // An update answered with the household's new zone (UpdateHousehold → setMe).
    setMe(queryClient, transport, meIn('America/Sao_Paulo'))
    expect(householdZone()).toBe('America/Sao_Paulo')
    stop()
    expect(householdZone()).toBe(DEFAULT_HOUSEHOLD_TZ)
    setMe(queryClient, transport, meIn('Asia/Tokyo'))
    expect(householdZone()).toBe(DEFAULT_HOUSEHOLD_TZ)
  })

  it('is the zone GetMe names while the app runs', async () => {
    setTestMe({ household: householdIn('America/New_York') })
    renderApp({ path: '/system/settings' })
    await screen.findByTestId('settings-page')
    await waitFor(() => expect(householdZone()).toBe('America/New_York'))
    cleanup()
    expect(householdZone()).toBe(DEFAULT_HOUSEHOLD_TZ)
  })
})
