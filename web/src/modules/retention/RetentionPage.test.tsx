import type { MessageInitShape } from '@bufbuild/protobuf'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { AppError } from '../../gen/lifeholder/common/v1/errors_pb.ts'
import {
  Condition,
  type GetRetentionResponseSchema,
  type ItemSchema,
  RetentionService,
  RuleCode,
} from '../../gen/lifeholder/retention/v1/retention_pb.ts'
import { cancelIn, confirmIn } from '../../test/confirm.ts'
import { meInEnglish } from '../../test/identity.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport, rpcError } from '../../test/transport.ts'
import retentionModule from './index.ts'

setupMswServer()

type ItemInit = MessageInitShape<typeof ItemSchema>
type OverviewInit = MessageInitShape<typeof GetRetentionResponseSchema>

const D1 = '00000000-0000-4000-8000-0000000000d1'
const D2 = '00000000-0000-4000-8000-0000000000d2'
const D3 = '00000000-0000-4000-8000-0000000000d3'
const D4 = '00000000-0000-4000-8000-0000000000d4'

const item = (over: ItemInit): ItemInit => ({
  documentId: D1,
  title: 'Malerbetrieb Schulz Rechnung',
  issuer: 'Malerbetrieb Schulz',
  docType: 'invoice',
  docDate: '2023-06-14',
  rule: RuleCode.HANDWERKER,
  keepUntil: '2025-12-31',
  year: 2023,
  location: 'Ordner Haus, Fach 2',
  hasCopy: true,
  mine: true,
  shared: false,
  ...over,
})

const overview: OverviewInit = {
  today: '2026-11-21',
  rules: [
    { code: RuleCode.HANDWERKER, never: false, source: '§ 14b Abs. 1 Satz 5 UStG' },
    { code: RuleCode.NEVER_PERMIT, never: true, source: '§ 48 Abs. 1 AufenthG' },
  ],
  mayShred: [item({})],
  never: [
    (({ keepUntil: _, ...rest }) => rest)(
      item({
        documentId: D2,
        title: 'Aufenthaltstitel',
        rule: RuleCode.NEVER_PERMIT,
        location: '',
      }),
    ),
  ],
  keep: [
    item({
      documentId: D3,
      title: 'Fachbuch',
      rule: RuleCode.TAX_EVIDENCE,
      keepUntil: '2031-12-31',
      condition: Condition.BESCHEID_MISSING,
      year: 2024,
      shared: true,
    }),
  ],
  shredded: [
    item({
      documentId: D4,
      title: 'Telekom 2020',
      rule: RuleCode.INVOICE,
      location: '',
      shared: true,
      shredded: { on: '2026-11-01', byMe: false, byName: 'Boris' },
    }),
  ],
  noRule: 2,
  noCopy: 1,
  noPaper: 0,
}

function setup(o: OverviewInit, opts: { locale?: 'en'; shred?: () => Error | undefined } = {}) {
  const calls: string[] = []
  const transport = createTestTransport((router) =>
    router.service(RetentionService, {
      getRetention: async () => o,
      markShredded: async (req) => {
        const err = opts.shred?.()
        if (err) throw err
        calls.push(`mark ${req.id}`)
        return {}
      },
      undoShredded: async (req) => {
        calls.push(`undo ${req.id}`)
        return {}
      },
    }),
  )
  const view = renderApp({
    modules: [retentionModule],
    path: '/system/retention',
    transport,
    ...(opts.locale ? { locale: opts.locale } : {}),
  })
  return { ...view, calls }
}

describe('RetentionPage', () => {
  it('lists may/never/keep/shredded with their counts and laws', async () => {
    setup(overview)
    expect(await screen.findByTestId('ret-may-count')).toHaveTextContent('1')
    expect(screen.getByTestId('ret-never-count')).toHaveTextContent('1')
    expect(screen.getByTestId('ret-keep-count')).toHaveTextContent('1')
    expect(screen.getByTestId('ret-shredded-count')).toHaveTextContent('1')
    const may = screen.getByTestId('ret-may-item')
    expect(may).toHaveTextContent('Счёт Handwerker')
    expect(may).toHaveTextContent('до 31.12.2025')
    expect(may).toHaveTextContent('Ordner Haus, Fach 2')
    expect(screen.getByTestId('ret-never-item')).toHaveTextContent('бумага не записана')
    const keep = screen.getByTestId('ret-keep-item')
    expect(keep).toHaveTextContent('не позже 31.12.2031')
    expect(keep).toHaveTextContent('Bescheid за 2024 ещё не найден')
    expect(keep).toHaveTextContent('общий')
    expect(screen.getByTestId('ret-shredded-by')).toHaveTextContent('01.11.2026 · Boris')
    expect(screen.getByTestId('ret-notes')).toHaveTextContent('без правила: 2')
    expect(screen.getByTestId('ret-rules')).toHaveTextContent('§ 14b Abs. 1 Satz 5 UStG')
  })

  it('shreds only after a confirmation, and undoes', async () => {
    const { user, calls } = setup(overview)
    const may = await screen.findByTestId('ret-may-item')
    await user.click(within(may).getByTestId('ret-shred'))
    await cancelIn(user, /Бумага «Malerbetrieb Schulz Rechnung» уничтожена\?/)
    expect(calls).toEqual([])
    await user.click(within(may).getByTestId('ret-shred'))
    await confirmIn(
      user,
      /Бумага «Malerbetrieb Schulz Rechnung» уничтожена\?/,
      'Да, уничтожена',
      /цифровая копия останется/,
    )
    await waitFor(() => expect(calls).toEqual([`mark ${D1}`]))
    await user.click(within(screen.getByTestId('ret-shredded-item')).getByTestId('ret-undo'))
    await waitFor(() => expect(calls).toEqual([`mark ${D1}`, `undo ${D4}`]))
  })

  it('keeps the confirmation open with the reason when the server refuses', async () => {
    const { user, calls } = setup(overview, {
      shred: () => rpcError(AppError.NOT_SHREDDABLE, 'not_shreddable'),
    })
    const may = await screen.findByTestId('ret-may-item')
    await user.click(within(may).getByTestId('ret-shred'))
    const dialog = await screen.findByRole('alertdialog')
    await user.click(within(dialog).getByRole('button', { name: 'Да, уничтожена' }))
    expect(await within(dialog).findByRole('alert')).toBeInTheDocument()
    expect(calls).toEqual([])
  })

  it('opens the document when a row is opened', async () => {
    const { user, router } = setup(overview)
    const may = await screen.findByTestId('ret-may-item')
    await user.click(within(may).getByRole('button', { name: /Malerbetrieb Schulz Rechnung/ }))
    await waitFor(() => expect(router.state.location.pathname).toBe(`/papers/documents/${D1}`))
  })

  it('says when there is nothing, in English', async () => {
    meInEnglish()
    setup(
      { ...overview, mayShred: [], never: [], keep: [], shredded: [], noRule: 0, noCopy: 0 },
      { locale: 'en' },
    )
    expect(await screen.findByTestId('ret-may')).toHaveTextContent('Nothing to shred right now.')
    expect(screen.queryByTestId('ret-shredded')).not.toBeInTheDocument()
    expect(screen.queryByTestId('ret-notes')).not.toBeInTheDocument()
    expect(screen.queryByTestId('ret-no-paper')).not.toBeInTheDocument()
  })

  it('says why the lists are empty when no paper location is recorded', async () => {
    setup({ ...overview, mayShred: [], keep: [], shredded: [], noPaper: 12 })
    const note = await screen.findByTestId('ret-no-paper')
    expect(note).toHaveTextContent('без записанного места бумаги: 12')
    // Born-digital documents are counted too, so the note must not ask to record a place for all.
    expect(note).toHaveTextContent('Электронным документам (из почты, порталов) место не нужно')
    expect(screen.getByTestId('ret-may')).toHaveTextContent('среди бумаг с записанным местом')
    expect(screen.getByTestId('ret-keep')).toHaveTextContent('и записанным местом')
  })
})
