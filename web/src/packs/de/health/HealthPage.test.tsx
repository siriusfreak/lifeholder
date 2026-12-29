import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ServiceImpl } from '@connectrpc/connect'
import { screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  EntrySource,
  EntryStatus,
  HealthService,
  Kind,
  type OverviewSchema,
} from '../../../gen/lifeholder/health/v1/health_pb.ts'
import { confirmIn } from '../../../test/confirm.ts'
import { meInEnglish } from '../../../test/identity.ts'
import { setupMswServer } from '../../../test/msw.ts'
import { renderApp } from '../../../test/renderApp.tsx'
import { createTestTransport } from '../../../test/transport.ts'
import healthModule from './index.ts'

setupMswServer()

type OverviewInit = MessageInitShape<typeof OverviewSchema>

const E1 = '00000000-0000-4000-8000-0000000000e1'
const E2 = '00000000-0000-4000-8000-0000000000e2'
const E3 = '00000000-0000-4000-8000-0000000000e3'
const eur = (amount: string) => ({ amount, currency: 'EUR' })

function overview(over: Partial<OverviewInit> = {}): OverviewInit {
  const jan = {
    period: '2026-01-01',
    employer: 'Muster GmbH',
    kv: eur('520.22'),
    base: eur('5812.50'),
    capped: true,
    employeeRate: '8.950',
    zusatz: '3.30',
  }
  return {
    year: 2026,
    profile: {
      insurerName: 'Nordlicht Krankenkasse',
      watchZusatz: true,
      bonusProgramme: true,
      bonusDeadlineMonth: 3,
      bonusDeadlineDay: 31,
      bonusheft: true,
      saved: true,
    },
    zusatz: {
      months: [{ ...jan, period: '2025-12-01', zusatz: '2.90' }, jan],
      current: jan,
      since: '2026-01-01',
      previous: '2.90',
      averageYear: 2026,
      average: '2.90',
      averageKnown: true,
      aboveAverage: true,
      rose: true,
      perYearVsAverage: eur('140'),
      perYearChange: eur('140'),
      specialRightUntil: '2026-12-31',
      membershipEnds: '2027-02-28',
    },
    entries: [
      {
        id: E1,
        kind: Kind.DENTIST,
        doneOn: '2026-03-10',
        title: 'Zahnarzt Kontrolle',
        source: EntrySource.CALENDAR,
        status: EntryStatus.PROPOSED,
      },
      {
        id: E2,
        kind: Kind.SPORTS,
        doneOn: '2026-06-01',
        title: 'Sportverein',
        source: EntrySource.MANUAL,
        status: EntryStatus.CONFIRMED,
      },
      {
        id: E3,
        kind: Kind.VACCINATION,
        doneOn: '2026-10-01',
        source: EntrySource.CALENDAR,
        status: EntryStatus.DISMISSED,
      },
    ],
    bonus: { year: 2026 },
    deadline: '2027-03-31',
    dentistOn: '2026-03-10',
    params: [{ year: 2026, averageZusatz: '2.90', kvBbgMonth: eur('5812.50'), source: 'BAnz' }],
    ...over,
  } as OverviewInit
}

function render(path: string, impl: Partial<ServiceImpl<typeof HealthService>> = {}) {
  const calls: Record<string, unknown[]> = {}
  const log = (k: string, v: unknown) => {
    calls[k] = [...(calls[k] ?? []), v]
    return {}
  }
  const transport = createTestTransport((router) =>
    router.service(HealthService, {
      getHealthOverview: (req) => {
        log('overview', req)
        return { overview: overview() }
      },
      updateHealthEntry: (req) => log('update', req),
      deleteHealthEntry: (req) => log('delete', req),
      addHealthEntry: (req) => log('add', req),
      saveHealthProfile: (req) => log('profile', req),
      saveHealthBonusYear: (req) => log('bonus', req),
      ...impl,
    }),
  )
  return { ...renderApp({ modules: [healthModule], path, transport }), calls }
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date('2026-11-21T09:00:00'))
})
afterEach(() => vi.useRealTimers())

describe('«Здоровье»', () => {
  it('shows the Zusatzbeitrag, the activities and confirms a calendar visit', async () => {
    const { user, calls } = render('/health')
    const list = await screen.findByTestId('health-entries')
    await within(list).findByText('Sportverein')
    // A dismissed proposal stays out.
    expect(within(list).queryByText('Прививка')).toBeNull()
    expect(screen.getByTestId('health-zusatz-current')).toHaveTextContent('3,30 %')
    expect(screen.getByTestId('health-zusatz-special')).toHaveTextContent('31.12.2026')
    const actions = screen.getByTestId('health-actions')
    expect(actions).toHaveTextContent('из календаря')
    expect(actions).toHaveTextContent('Sonderkündigungsrecht до 31.12.2026')
    const row = within(list)
      .getAllByTestId('health-entry')
      .find((r) => r.textContent?.includes('Zahnarzt Kontrolle'))
    if (!row) throw new Error('no row')
    await user.click(within(row).getByRole('button', { name: 'Подтвердить' }))
    await waitFor(() =>
      expect(calls.update).toEqual([
        expect.objectContaining({ id: E1, status: EntryStatus.CONFIRMED }),
      ]),
    )
  })

  it('reads another year from the URL', async () => {
    const { user, calls, router } = render('/papers/health?year=2025')
    expect(await screen.findByTestId('health-year')).toHaveTextContent('2025')
    await waitFor(() => expect(calls.overview?.[0]).toMatchObject({ year: 2025 }))
    await user.click(screen.getByRole('button', { name: 'Следующий год' }))
    await waitFor(() => expect(router.state.location.search).toBe(''))
  })

  it('keeps the recorded activities with the programme off, only adding waits for it', async () => {
    const off = overview({ profile: { ...overview().profile, bonusProgramme: false } })
    const { user, calls } = render('/papers/health', {
      getHealthOverview: () => ({ overview: off }),
    })
    const list = await screen.findByTestId('health-entries')
    await within(list).findByText('Sportverein')
    expect(list).toHaveTextContent('Бонусная программа выключена')
    expect(screen.getByTestId('health-add')).toBeDisabled()
    const row = within(list)
      .getAllByTestId('health-entry')
      .find((r) => r.textContent?.includes('Zahnarzt Kontrolle'))
    if (!row) throw new Error('no row')
    await user.click(within(row).getByRole('button', { name: 'Не то' }))
    await waitFor(() =>
      expect(calls.update).toEqual([
        expect.objectContaining({ id: E1, status: EntryStatus.DISMISSED }),
      ]),
    )
  })

  it('reads this year from the clock, not from when the page was loaded', async () => {
    vi.setSystemTime(new Date('2027-01-02T09:00:00'))
    const { calls } = render('/papers/health')
    expect(await screen.findByTestId('health-year')).toHaveTextContent('2027')
    await waitFor(() => expect(calls.overview?.[0]).toMatchObject({ year: 2027 }))
  })

  it('edits and deletes an activity only after the dialog', async () => {
    const { user, calls } = render(`/papers/health?entry=${E2}`)
    const drawer = await screen.findByTestId('health-drawer')
    await user.click(within(drawer).getByTestId('health-entry-edit'))
    const form = await screen.findByTestId('health-entry-form')
    const note = within(form).getByRole('textbox', { name: /Заметка/ })
    await user.clear(note)
    await user.type(note, 'Sportverein Muster')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() =>
      expect(calls.update).toEqual([
        expect.objectContaining({ id: E2, title: 'Sportverein Muster', doneOn: '2026-06-01' }),
      ]),
    )
    const again = await screen.findByTestId('health-drawer')
    await user.click(within(again).getByTestId('health-entry-delete'))
    await confirmIn(user, /Удалить «Sportverein» от 01\.06\.2026/, 'Удалить')
    await waitFor(() => expect(calls.delete).toEqual([expect.objectContaining({ id: E2 })]))
  })

  it('adds an activity and saves the settings (English)', async () => {
    meInEnglish()
    const { user, calls } = render('/papers/health')
    await user.click(await screen.findByTestId('health-add'))
    const form = await screen.findByTestId('health-entry-form')
    await user.type(within(form).getByRole('textbox', { name: /Note/ }), 'Prophylaxe')
    await user.click(within(form).getByRole('button', { name: 'Add' }))
    await waitFor(() =>
      expect(calls.add).toEqual([
        expect.objectContaining({ kind: Kind.DENTIST, doneOn: '2026-11-21', title: 'Prophylaxe' }),
      ]),
    )
    await user.click(screen.getByTestId('health-settings-open'))
    const settings = await screen.findByTestId('health-settings')
    const kv = within(settings).getByRole('textbox', { name: /member number/i })
    await user.type(kv, 'A123456789')
    await user.click(within(settings).getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(calls.profile).toEqual([
        expect.objectContaining({
          insurerName: 'Nordlicht Krankenkasse',
          memberNo: 'A123456789',
          bonusDeadlineDay: 31,
          bonusDeadlineMonth: 3,
        }),
      ]),
    )
  })
})
