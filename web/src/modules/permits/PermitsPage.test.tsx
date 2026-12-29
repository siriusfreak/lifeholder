import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ServiceImpl } from '@connectrpc/connect'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  Decision,
  DocKind,
  DocState,
  type DocumentSchema,
  type HolderSchema,
  ItemStatus,
  type OverviewSchema,
  PermitsService,
  SettlementTrack,
  TripSource,
} from '../../gen/lifeholder/permits/v1/permits_pb.ts'
import { TaskService } from '../../gen/lifeholder/tasks/v1/tasks_pb.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport } from '../../test/transport.ts'
import permitsModule from './index.ts'
import { needsReturnChoice } from './queries.ts'

setupMswServer()

type DocInit = MessageInitShape<typeof DocumentSchema>
type HolderInit = MessageInitShape<typeof HolderSchema>

const H1 = '00000000-0000-4000-8000-000000000001'
const H2 = '00000000-0000-4000-8000-000000000002'
const D1 = '00000000-0000-4000-8000-0000000000d1'
const D2 = '00000000-0000-4000-8000-0000000000d2'
const D3 = '00000000-0000-4000-8000-0000000000d3'
const D4 = '00000000-0000-4000-8000-0000000000d4'
const D5 = '00000000-0000-4000-8000-0000000000d5'
const TR1 = '00000000-0000-4000-8000-0000000000f1'
const TR2 = '00000000-0000-4000-8000-0000000000f2'

const abroad = {
  limitMonths: 6,
  limitBasis: '§ 51 Abs. 1 Nr. 7 AufenthG',
  daysLast12Months: 29,
  daysSinceStart: 120,
  longestDays: 21,
  tripsCounted: 3,
  proposed: 1,
}

const anna: HolderInit = {
  id: H1,
  name: 'Anna Muster',
  isSelf: true,
  germanLevel: 'b1',
  livelihoodOk: true,
  rvMonthsManual: 24,
  readiness: {
    currentKind: DocKind.SETTLEMENT_PERMIT,
    settled: true,
    naturalisation: {
      residenceStart: '2022-03-01',
      residenceMonths: 56,
      requiredMonths: 60,
      readyOn: '2027-03-01',
      ready: false,
      checks: [
        { key: 'residence', ok: false, have: 56, need: 60 },
        { key: 'language', ok: true, level: 'b1' },
      ],
    },
    abroad,
  },
}
const boris: HolderInit = {
  id: H2,
  name: 'Boris',
  germanLevel: 'a2',
  readiness: {
    currentKind: DocKind.RESIDENCE_PERMIT,
    currentValidUntil: '2026-10-14',
    ne: {
      track: SettlementTrack.GENERAL,
      basis: '§ 9 Abs. 2 AufenthG',
      requiredMonths: 60,
      readyOn: '2031-11-21',
      checks: [{ key: 'months', ok: false, have: 44, need: 60 }],
    },
    abroad: { ...abroad, proposed: 0 },
  },
}

const doc = (over: Partial<DocInit>): DocInit =>
  ({
    id: D1,
    holderId: H1,
    kind: DocKind.PASSPORT,
    status: ItemStatus.CONFIRMED,
    visibility: Visibility.PRIVATE,
    isMine: true,
    state: DocState.VALID,
    ...over,
  }) as DocInit

function overview(): MessageInitShape<typeof OverviewSchema> {
  return {
    today: '2026-11-21',
    holders: [anna, boris],
    documents: [
      doc({ id: D1, kind: DocKind.SETTLEMENT_PERMIT, unlimited: true, expiresOn: '2033-05-18' }),
      doc({
        id: D2,
        holderId: H2,
        kind: DocKind.RESIDENCE_PERMIT,
        expiresOn: '2026-10-14',
        titleValidUntil: '2026-10-14',
        state: DocState.EXPIRED,
        dueOn: '2026-08-14',
      }),
      doc({ id: D3, kind: DocKind.BLUE_CARD, expiresOn: '2025-02-28', state: DocState.SUPERSEDED }),
      doc({
        id: D4,
        holderId: undefined,
        holderHint: 'Boris Muster',
        kind: DocKind.PASSPORT,
        status: ItemStatus.PROPOSED,
        state: DocState.PROPOSED,
        expiresOn: '2031-04-01',
        documentId: '00000000-0000-4000-8000-0000000000aa',
      }),
    ],
    shared: [
      doc({
        id: D5,
        holderId: undefined,
        holderName: 'Борис',
        kind: DocKind.DRIVING_LICENCE,
        isMine: false,
        visibility: Visibility.HOUSEHOLD,
        expiresOn: '2033-01-01',
      }),
    ],
    trips: [
      {
        id: TR1,
        holderId: H1,
        leftOn: '2026-10-01',
        returnedOn: '2026-10-12',
        destination: 'Lissabon',
        source: TripSource.CALENDAR,
        status: ItemStatus.PROPOSED,
        days: 10,
      },
      {
        id: TR2,
        holderId: H1,
        leftOn: '2026-10-25',
        destination: 'Riga',
        source: TripSource.CALENDAR,
        status: ItemStatus.PROPOSED,
        days: 27,
      },
    ],
    sources: [
      {
        key: 'aufenthg',
        label: 'AufenthG',
        url: 'https://www.gesetze-im-internet.de/aufenthg_2004/',
      },
    ],
  }
}

function render(path: string, impl: Partial<ServiceImpl<typeof PermitsService>> = {}) {
  const calls: Record<string, unknown[]> = {}
  const log = (k: string, v: unknown) => {
    calls[k] = [...(calls[k] ?? []), v]
    return {}
  }
  const transport = createTestTransport((router) => {
    router.service(PermitsService, {
      getPermitsOverview: () => ({ overview: overview() }),
      setPermitDocumentStatus: (req) => log('status', req),
      setPermitDocumentVisibility: (req) => log('visibility', req),
      savePermitTrip: (req) => log('saveTrip', req),
      addPermitTrip: (req) => log('addTrip', req),
      deletePermitTrip: (req) => log('deleteTrip', req),
      savePermitHolder: (req) => log('saveHolder', req),
      addPermitDocument: (req) => log('addDoc', req),
      checkPermits: (req) => log('check', req),
      ...impl,
    })
    router.service(TaskService, {
      listTasks: () => ({ items: [] }),
      createTask: (req) => {
        log('task', req)
        return { task: { id: '00000000-0000-4000-8000-0000000000ee', title: req.title } }
      },
    })
  })
  return { ...renderApp({ modules: [permitsModule], path, transport }), calls }
}

describe('«Личные документы»', () => {
  it('shows the documents by person, what needs a hand and the figures', async () => {
    render('/papers/permits')
    const list = await screen.findByTestId('permits-list')
    await within(list).findByText('Найдено в документах')
    const text = list.textContent ?? ''
    // Read from a scan first, then each person, the spouse's shared ones, the replaced ones.
    const order = [
      'Найдено в документах',
      'Anna Muster (вы)',
      'Boris',
      'Супруг(а) поделился(ась)',
      'Старые и заменённые',
    ]
    let at = -1
    for (const h of order) {
      const i = text.indexOf(h, at + 1)
      expect(i, h).toBeGreaterThan(at)
      at = i
    }
    expect(within(list).getAllByTestId('permits-doc')).toHaveLength(5)
    const actions = screen.getByTestId('permits-actions')
    expect(actions).toHaveTextContent('истёк 14.10.2026')
    expect(actions).toHaveTextContent('найдено в скане')
    expect(actions).toHaveTextContent('поездка из календаря')
    expect(screen.getByTestId('permits-kpi-docs')).toHaveTextContent('2')
    expect(screen.getByTestId('permits-kpi-renew')).toHaveTextContent('1')
  })

  it('opens an expired title on its renewal and runs the check for its task', async () => {
    const { user, calls } = render(`/papers/permits?doc=${D2}`)
    const drawer = await screen.findByTestId('permits-drawer')
    expect(
      within(drawer).getByRole('tab', { name: /Продление/, selected: true }),
    ).toBeInTheDocument()
    expect(within(drawer).getByText('14.08.2026')).toBeInTheDocument()
    // The daily check makes the task linked to the document; the drawer runs it now rather than
    // making an unlinked task that a second press, or the check, would make again.
    await user.click(await within(drawer).findByTestId('permits-renew'))
    await waitFor(() => expect(calls.check).toHaveLength(1))
    expect(calls.task).toBeUndefined()
    expect(await within(drawer).findByText(/Проверка запущена/)).toBeInTheDocument()
    await user.click(within(drawer).getByTestId('permits-doc-share'))
    await waitFor(() =>
      expect(calls.visibility).toEqual([
        expect.objectContaining({ id: D2, visibility: Visibility.HOUSEHOLD }),
      ]),
    )
  })

  it('confirms a document read from a scan for a new person by the name read', async () => {
    const { user, calls } = render('/papers/permits')
    const actions = await screen.findByTestId('permits-actions')
    await user.click(
      (await within(actions).findAllByRole('button', { name: 'Разобрать' }))[0] as HTMLElement,
    )
    const drawer = await screen.findByTestId('permits-drawer')
    const proposal = within(drawer).getByTestId('permits-proposal')
    expect(within(proposal).getByRole('textbox', { name: 'Имя' })).toHaveValue('Boris Muster')
    await user.click(within(proposal).getByTestId('permits-proposal-confirm'))
    await waitFor(() =>
      expect(calls.status).toEqual([
        expect.objectContaining({
          id: D4,
          status: Decision.CONFIRMED,
          newHolderName: 'Boris Muster',
        }),
      ]),
    )
  })

  it("shows the spouse's shared document without anything to change", async () => {
    render(`/papers/permits?doc=${D5}`)
    const drawer = await screen.findByTestId('permits-drawer')
    expect(within(drawer).getByText(/поделился\(ась\) супруг/)).toBeInTheDocument()
    expect(within(drawer).queryByRole('tab', { name: /Продление/ })).toBeNull()
    expect(within(drawer).queryByTestId('permits-doc-edit')).toBeNull()
    expect(within(drawer).queryByTestId('permits-doc-share')).toBeNull()
  })

  it('confirms a calendar trip and asks about one without a return', async () => {
    const { user, calls } = render('/papers/permits?view=trips')
    const list = await screen.findByTestId('permits-trips')
    const rows = await within(list).findAllByTestId('permits-trip')
    const lisbon = rows.find((r) => r.textContent?.includes('Lissabon'))
    const riga = rows.find((r) => r.textContent?.includes('Riga'))
    if (!lisbon || !riga) throw new Error('no trips')
    await user.click(within(lisbon).getByRole('button', { name: 'Подтвердить' }))
    await waitFor(() => expect(calls.saveTrip).toHaveLength(1))
    expect(calls.saveTrip?.[0]).toMatchObject({
      id: TR1,
      trip: { leftOn: '2026-10-01', returnedOn: '2026-10-12' },
    })
    // Riga began over two weeks ago without a return: the form asks first.
    await user.click(within(riga).getByRole('button', { name: 'Подтвердить' }))
    const form = await screen.findByTestId('permits-trip-form')
    await user.click(within(form).getByRole('checkbox', { name: 'Ещё за границей' }))
    await user.click(within(form).getByRole('button', { name: 'Подтвердить' }))
    await waitFor(() => expect(calls.saveTrip).toHaveLength(2))
    expect(calls.saveTrip?.[1]).toMatchObject({ id: TR2, trip: { stillAbroad: true } })
  })

  it('shows the readiness per person and edits what it reads', async () => {
    const { user, calls } = render('/papers/permits?view=ready')
    const cards = await screen.findAllByTestId('permits-holder')
    expect(cards[0]).toHaveTextContent('Niederlassungserlaubnis или Daueraufenthalt-EU уже есть.')
    expect(
      within(cards[0] as HTMLElement).getByTestId('permits-check-residence'),
    ).toHaveTextContent('56 из 60')
    expect(cards[1]).toHaveTextContent('общий путь (§ 9 Abs. 2 AufenthG)')
    await user.click(within(cards[1] as HTMLElement).getByTestId('permits-holder-edit'))
    const form = await screen.findByTestId('permits-holder-form')
    await user.click(within(form).getByRole('checkbox', { name: /Доход покрывает/ }))
    await user.click(within(form).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(calls.saveHolder).toHaveLength(1))
    expect(calls.saveHolder?.[0]).toMatchObject({
      id: H2,
      holder: { name: 'Boris', germanLevel: 'a2', livelihoodOk: true },
    })
  })

  it('needs a return choice only for an open trip older than two weeks', () => {
    expect(needsReturnChoice('2026-11-01', undefined, '2026-11-21')).toBe(true)
    expect(needsReturnChoice('2026-11-07', undefined, '2026-11-21')).toBe(false)
    expect(needsReturnChoice('2026-11-01', '2026-11-15', '2026-11-21')).toBe(false)
    expect(needsReturnChoice('', undefined, '2026-11-21')).toBe(false)
  })
})
