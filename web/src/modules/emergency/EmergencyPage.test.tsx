import type { MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import type { ServiceImpl } from '@connectrpc/connect'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { AppError } from '../../gen/lifeholder/common/v1/errors_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  type CandidateSchema,
  FieldType,
  type ItemSchema,
  type OverviewSchema,
  Section,
} from '../../gen/lifeholder/emergency/v1/emergency_pb.ts'
import { meInEnglish } from '../../test/identity.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport, rpcError } from '../../test/transport.ts'
import { kindName, KINDS as PERMIT_KIND_VALUES } from '../permits/queries.ts'
import { messages } from './i18n.ts'
import emergencyModule from './index.ts'
import { PRESENCE_EVERY_MS, startPresence } from './nav.ts'
import { binderUrl, EmergencyService } from './queries.ts'

setupMswServer()

type ItemInit = MessageInitShape<typeof ItemSchema>

const I1 = '00000000-0000-4000-8000-0000000000e1'
const I2 = '00000000-0000-4000-8000-0000000000e2'

const mine: ItemInit = {
  id: I1,
  ownerId: '00000000-0000-0000-0000-000000000001',
  ownerName: 'Вера',
  mine: true,
  visibility: Visibility.HOUSEHOLD,
  sourceKey: 'account:a1',
  section: Section.ACCOUNTS,
  title: 'Girokonto Sparkasse',
  fields: [
    { key: 'provider', value: 'Sparkasse', type: FieldType.TEXT },
    { key: 'iban_tail', value: '…3000', type: FieldType.TEXT },
  ],
  location: 'Ordner im Flur',
  note: 'Dauerauftrag Miete läuft hier.',
  asOf: timestampFromDate(new Date('2026-11-20T09:00:00Z')),
}
const partners: ItemInit = {
  id: I2,
  ownerId: '00000000-0000-0000-0000-000000000002',
  ownerName: 'Олег',
  mine: false,
  visibility: Visibility.HOUSEHOLD,
  sourceKey: 'contract:c1',
  section: Section.INSURANCE,
  title: 'Haftpflicht Muster GmbH',
  fields: [{ key: 'contract_no', value: 'HP-123', type: FieldType.TEXT }],
}

function overview(
  over: Partial<MessageInitShape<typeof OverviewSchema>> = {},
): MessageInitShape<typeof OverviewSchema> {
  return {
    settings: { reviewedOn: '2025-11-01' },
    items: [mine, partners],
    releases: [],
    partners: [{ id: '00000000-0000-0000-0000-000000000002', name: 'Олег' }],
    reviewDue: '2026-11-01',
    deadmanChoices: [14, 30, 60],
    ...over,
  } as MessageInitShape<typeof OverviewSchema>
}

function render(
  path: string,
  impl: Partial<ServiceImpl<typeof EmergencyService>> = {},
  locale: 'ru' | 'en' = 'ru',
) {
  const calls: Record<string, unknown[]> = {}
  const log = (k: string, v: unknown) => {
    calls[k] = [...(calls[k] ?? []), v]
    return {}
  }
  const transport = createTestTransport((router) =>
    router.service(EmergencyService, {
      getEmergencyOverview: () => ({ overview: overview() }),
      listEmergencyCandidates: () => ({ items: [] }),
      emergencyPresence: (req) => log('presence', req),
      addEmergencyItem: (req) => log('add', req),
      updateEmergencyItem: (req) => log('update', req),
      deleteEmergencyItem: (req) => log('delete', req),
      saveEmergencySettings: (req) => log('settings', req),
      reviewEmergencyBinder: (req) => log('review', req),
      ...impl,
    }),
  )
  return { ...renderApp({ modules: [emergencyModule], path, transport, locale }), calls }
}

describe('Notfallordner', () => {
  it('lists both binders by section, opens an entry and edits where it lies', async () => {
    const { user, calls } = render('/emergency')
    const list = await screen.findByTestId('emergency-items')
    await within(list).findByText('Girokonto Sparkasse')
    expect(list.textContent?.indexOf('Счета и карты')).toBeLessThan(
      list.textContent?.indexOf('Haftpflicht Muster GmbH') ?? 0,
    )
    expect(within(list).getByText('Олег')).toBeInTheDocument()
    expect(screen.getByTestId('emergency-kpi-mine')).toHaveTextContent('1')
    // The review was due on 1 November.
    expect(screen.getByTestId('emergency-actions')).toHaveTextContent('пора проверить папку')
    await user.click(within(list).getByRole('button', { name: /Girokonto Sparkasse/ }))
    const drawer = await screen.findByTestId('emergency-drawer')
    expect(within(drawer).getByTestId('emergency-item-location')).toHaveTextContent(
      'Ordner im Flur',
    )
    await user.click(within(drawer).getByTestId('emergency-edit'))
    const form = await screen.findByTestId('emergency-form')
    const where = within(form).getByRole('textbox', { name: /Где лежит оригинал/ })
    await user.clear(where)
    await user.type(where, 'Safe, Fach 2')
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() =>
      expect(calls.update).toEqual([expect.objectContaining({ id: I1, location: 'Safe, Fach 2' })]),
    )
    // A sure presence report on open.
    expect(calls.presence?.length).toBeGreaterThan(0)
  })

  it("shows the spouse's entry without anything to change", async () => {
    render(`/papers/emergency?item=${I2}`)
    const drawer = await screen.findByTestId('emergency-drawer')
    expect(within(drawer).getByText(/Запись супруга/)).toBeInTheDocument()
    expect(within(drawer).queryByTestId('emergency-edit')).toBeNull()
    expect(within(drawer).queryByTestId('emergency-remove')).toBeNull()
  })

  it('asks a household of three adults to confirm the recipients and refuses a subset', async () => {
    const two = [
      { id: '00000000-0000-0000-0000-000000000002', name: 'Олег' },
      { id: '00000000-0000-0000-0000-000000000003', name: 'Ира' },
    ]
    const { user, calls } = render('/papers/emergency', {
      getEmergencyOverview: () => ({ overview: overview({ partners: two }) }),
    })
    const sw = await screen.findByTestId('emergency-switch')
    await user.click(within(sw).getByRole('button', { name: /Таймер отсутствия/ }))
    await user.click(await screen.findByRole('option', { name: '30 дн. без входа' }))
    const box = await within(sw).findByTestId('emergency-recipients')
    expect(calls.settings).toBeUndefined()
    expect(box).toHaveTextContent('Олег')
    expect(box).toHaveTextContent('Ира')
    // Leaving one out is refused, with the reason.
    await user.click(within(box).getByTestId(`emergency-recipient-${two[1]?.id}`))
    expect(within(box).getByTestId('emergency-recipients-subset')).toHaveTextContent(
      'скрыть её от части семьи нельзя',
    )
    expect(within(box).getByTestId('emergency-recipients-confirm')).toBeDisabled()
    await user.click(within(box).getByTestId(`emergency-recipient-${two[1]?.id}`))
    await user.click(within(box).getByTestId('emergency-recipients-confirm'))
    await waitFor(() =>
      expect(calls.settings).toEqual([expect.objectContaining({ deadmanDays: 30 })]),
    )
  })

  it('arms the absence timer and links the printable binder', async () => {
    const { user, calls } = render('/papers/emergency')
    const sw = await screen.findByTestId('emergency-switch')
    await user.click(within(sw).getByRole('button', { name: /Таймер отсутствия/ }))
    await user.click(await screen.findByRole('option', { name: '30 дн. без входа' }))
    await waitFor(() =>
      expect(calls.settings).toEqual([expect.objectContaining({ deadmanDays: 30 })]),
    )
    await user.click(screen.getByTestId('emergency-print'))
    const dialog = await screen.findByTestId('emergency-print-dialog')
    expect(dialog).toBeInTheDocument()
    expect(screen.getByTestId('emergency-open')).toHaveAttribute(
      'href',
      expect.stringContaining('/api/emergency/binder.html?lang=ru'),
    )
  })

  it('shows a released binder and explains a refused secret (English)', async () => {
    meInEnglish()
    const { user } = render(
      '/papers/emergency',
      {
        getEmergencyOverview: () => ({
          overview: overview({
            items: [partners],
            releases: [
              {
                id: '00000000-0000-4000-8000-0000000000aa',
                ownerName: 'Oleg',
                releasedAt: timestampFromDate(new Date('2026-11-19T09:00:00Z')),
                lastSeenAt: timestampFromDate(new Date('2026-10-20T09:00:00Z')),
                days: 30,
              },
            ],
          }),
        }),
        addEmergencyItem: () => {
          throw rpcError(AppError.SECRET_LIKE, 'secret_like')
        },
      },
      'en',
    )
    expect(await screen.findByTestId('emergency-release')).toHaveTextContent(
      'Oleg: the binder is open since 19/11/2026',
    )
    await user.click(screen.getByTestId('emergency-manual'))
    const form = await screen.findByTestId('emergency-form')
    await user.type(within(form).getByTestId('emergency-manual-title'), 'Bank')
    await user.type(within(form).getByRole('textbox', { name: /Note/ }), 'PIN: 4711')
    await user.click(within(form).getByRole('button', { name: 'Add' }))
    expect(await within(form).findByText(/looks like a password or PIN/)).toBeInTheDocument()
  })

  it('names codes per field and shows a long register a page at a time', async () => {
    const many: MessageInitShape<typeof CandidateSchema>[] = Array.from({ length: 35 }, (_, i) => ({
      sourceKey: `subscription:s${i}`,
      section: Section.SUBSCRIPTIONS,
      title: `Abo ${i}`,
      fields: [
        { key: 'category', value: i === 0 ? 'telecom' : 'insurance', type: FieldType.ENUM },
        { key: 'doc_type', value: 'insurance', type: FieldType.ENUM },
      ],
      mine: true,
    }))
    const { user, calls } = render('/papers/emergency?view=add', {
      listEmergencyCandidates: () => ({ items: many }),
    })
    const list = await screen.findByTestId('emergency-candidates')
    await within(list).findByText('Abo 0')
    expect(within(list).getByText('связь · страховой полис')).toBeInTheDocument()
    expect(within(list).queryByText('Abo 30')).toBeNull()
    expect(screen.getByText('Показано 30 из 35')).toBeInTheDocument()
    await user.click(screen.getByTestId('emergency-candidates-more'))
    expect(within(list).getByText('Abo 34')).toBeInTheDocument()
    const rows = within(list).getAllByTestId('emergency-candidate')
    await user.click(within(rows[0] as HTMLElement).getByRole('button', { name: 'В папку' }))
    await waitFor(() =>
      expect(calls.add).toEqual([expect.objectContaining({ sourceKey: 'subscription:s0' })]),
    )
  })
})

describe('presence', () => {
  it('reports on open and on interaction, at most every few minutes, only while visible', () => {
    const listeners = new Map<string, () => void>()
    const target = {
      addEventListener: (k: string, fn: () => void) => listeners.set(k, fn),
      removeEventListener: (k: string) => listeners.delete(k),
    } as unknown as Window
    const doc = {
      visibilityState: 'visible',
      addEventListener: (k: string, fn: () => void) => listeners.set(k, fn),
      removeEventListener: (k: string) => listeners.delete(k),
    } as unknown as Document
    let now = 1_000_000
    const send = vi.fn(() => Promise.resolve())
    const stop = startPresence(send, target, doc, () => now)
    expect(send).toHaveBeenCalledTimes(1)
    listeners.get('pointerdown')?.()
    expect(send).toHaveBeenCalledTimes(1)
    now += PRESENCE_EVERY_MS
    ;(doc as { visibilityState: string }).visibilityState = 'hidden'
    listeners.get('keydown')?.()
    expect(send).toHaveBeenCalledTimes(1)
    ;(doc as { visibilityState: string }).visibilityState = 'visible'
    listeners.get('visibilitychange')?.()
    expect(send).toHaveBeenCalledTimes(2)
    stop()
    expect(listeners.size).toBe(0)
  })

  it('builds binder links', () => {
    expect(binderUrl('ru', 'all', false, 'https://x/api')).toBe(
      'https://x/api/emergency/binder.html?lang=ru',
    )
    expect(binderUrl('en', 'partner', true, 'https://x/api')).toBe(
      'https://x/api/emergency/binder.html?lang=en&whose=partner&download=true',
    )
  })
})

describe('labels', () => {
  it('names every permit kind a permit candidate can carry, in every locale', () => {
    for (const locale of ['ru', 'en'] as const) {
      const dict = messages[locale] as Record<string, string>
      for (const kind of PERMIT_KIND_VALUES.map(kindName))
        expect(dict[`enum.doc_type.${kind}`], kind).toBeTruthy()
    }
  })
})
