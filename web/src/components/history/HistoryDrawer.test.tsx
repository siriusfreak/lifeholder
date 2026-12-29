import { screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { describe, expect, it } from 'vitest'
import { fromRest } from '../../api/restShape.ts'
import { defineModule } from '../../app/module.ts'
import {
  ChangeSchema,
  GetHistoryRunResponseSchema,
  HistoryService,
  RevertResultSchema,
  Table,
} from '../../gen/lifeholder/history/v1/history_pb.ts'
import { createFormatters } from '../../i18n/format.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { meInEnglish, testSpouseId } from '../../test/identity.ts'
import { setupMswServer, testMe } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport } from '../../test/transport.ts'
import { formatValue } from './format.ts'
import { HistoryDrawer } from './HistoryDrawer.tsx'

setupMswServer()

const TX = '11111111-1111-4111-8111-111111111111'
const RUN = '22222222-2222-4222-8222-222222222222'
const SPOUSE = testSpouseId

// A host page standing in for a module's detail view: one line opens the drawer.
function Host() {
  const [open, setOpen] = useState(false)
  return (
    <>
      <button type="button" onClick={() => setOpen(true)}>
        open
      </button>
      <HistoryDrawer
        table="transactions"
        id={open ? TX : null}
        what="REWE"
        onClose={() => setOpen(false)}
      />
    </>
  )
}

const hostModule = defineModule({
  id: 'host',
  messages: defineMessages({ ru: { nav: 'Хост' }, en: { nav: 'Host' } }),
  navLabelKey: 'nav',
  icon: 'gear',
  hub: 'home',
  scope: 'household',
  order: 1,
  path: '/host',
  routes: [{ path: 'host', Component: Host }],
  eventKinds: {},
})

// Fixtures are written as the REST API sends them (restShape.ts) and served by HistoryService.
const changes = [
  {
    id: 3,
    table: 'transactions',
    row_id: TX,
    op: 'update',
    fields: [{ column: 'category_key', old: 'groceries', new: 'health.pharmacy' }],
    actor_kind: 'user',
    actor_id: SPOUSE,
    run_id: '33333333-3333-4333-8333-333333333333',
    run_label: 'PATCH /api/finance/transactions/{id}',
    at: '2026-11-21T10:00:00Z',
  },
  {
    id: 2,
    table: 'transactions',
    row_id: TX,
    op: 'update',
    fields: [
      { column: 'amount', old: -10.5, new: -12 },
      { column: 'category_key', old: null, new: 'groceries' },
    ],
    actor_kind: 'pipeline',
    actor_id: testMe.id,
    run_id: RUN,
    run_label: 'pipelines.run_rule',
    at: '2026-11-20T10:00:00Z',
  },
  {
    id: 1,
    table: 'transactions',
    row_id: TX,
    op: 'insert',
    fields: [],
    actor_kind: 'import',
    actor_id: testMe.id,
    run_id: null,
    at: '2026-11-19T10:00:00Z',
  },
]

const run = {
  run: {
    run_id: RUN,
    actor_kind: 'pipeline',
    actor_id: testMe.id,
    label: 'pipelines.run_rule',
    started_at: '2026-11-20T10:00:00Z',
    ended_at: '2026-11-20T10:00:05Z',
    rows: 50,
    updates: 50,
    inserts: 0,
    deletes: 0,
    tables: ['transactions'],
  },
  items: [changes[1]],
  truncated: false,
  too_large: false,
  preview: {
    reverted: 48,
    skipped: 0,
    conflicts: [
      { table: 'transactions', row_id: TX, reason: 'changed_since', columns: ['category_key'] },
    ],
  },
}

describe('HistoryDrawer', () => {
  it('shows who changed the record and reverts a run after confirmation', async () => {
    let reverted = ''
    const transport = createTestTransport((r) =>
      r.service(HistoryService, {
        getRecordHistory: (req) => {
          expect(req.table).toBe(Table.TRANSACTIONS)
          expect(req.id).toBe(TX)
          return { items: changes.map((c) => fromRest(ChangeSchema, c)) }
        },
        getHistoryRun: () => fromRest(GetHistoryRunResponseSchema, run),
        revertHistoryRun: (req) => {
          reverted = req.runId
          return {
            revertResult: fromRest(RevertResultSchema, {
              reverted: 48,
              skipped: 0,
              conflicts: run.preview.conflicts,
            }),
          }
        },
      }),
    )
    const { user } = renderApp({ modules: [hostModule], path: '/host', transport })
    await user.click(await screen.findByRole('button', { name: 'open' }))
    const drawer = await screen.findByTestId('history-drawer')
    expect(drawer).toHaveTextContent('История: REWE')
    const items = await within(drawer).findAllByTestId('history-change')
    expect(items).toHaveLength(3)
    expect(items[0]).toHaveTextContent('Олег')
    expect(items[0]).toHaveTextContent('Категория')
    expect(items[0]).toHaveTextContent('groceries')
    expect(items[0]).toHaveTextContent('health.pharmacy')
    expect(items[1]).toHaveTextContent('Пайплайны')
    // Amounts in the app locale, not with a dot decimal.
    expect(items[1]).toHaveTextContent('-10,50')
    expect(items[2]).toHaveTextContent('создана')
    expect(within(items[2] as HTMLElement).queryByTestId('history-open-run')).toBeNull()

    await user.click(within(items[1] as HTMLElement).getByTestId('history-open-run'))
    const review = await within(drawer).findByTestId('history-run')
    expect(review).toHaveTextContent('Записей: 50')
    expect(within(review).getByTestId('history-run-preview')).toHaveTextContent('48')
    expect(within(review).getByTestId('history-run-conflicts')).toHaveTextContent('изменено позже')
    // Column and run label are in words, not database names.
    expect(within(review).getByTestId('history-run-conflicts')).toHaveTextContent('(Категория)')
    expect(within(review).getByTestId('history-run-conflicts')).not.toHaveTextContent(
      'category_key',
    )
    expect(within(review).getByTestId('history-run-label')).toHaveTextContent(
      'Пайплайны · фоновая задача',
    )
    await user.click(within(review).getByTestId('history-run-revert'))
    await user.click(within(review).getByTestId('history-run-revert-confirm'))
    expect(await within(review).findByTestId('history-run-done')).toHaveTextContent('возвращено 48')
    expect(reverted).toBe(RUN)
  })

  it('says when there is no history, in English too', async () => {
    meInEnglish()
    const { user } = renderApp({ modules: [hostModule], path: '/host', locale: 'en' })
    await user.click(await screen.findByRole('button', { name: 'open' }))
    expect(await screen.findByTestId('history-empty')).toHaveTextContent('No changes yet.')
    await user.click(screen.getByTestId('history-drawer-close'))
    await waitFor(() => expect(screen.queryByTestId('history-drawer')).toBeNull())
  })
})

const DOC = '44444444-4444-4444-8444-444444444444'

function DocHost() {
  const [open, setOpen] = useState(false)
  return (
    <>
      <button type="button" onClick={() => setOpen(true)}>
        open
      </button>
      <HistoryDrawer
        table="documents"
        id={open ? DOC : null}
        onClose={() => setOpen(false)}
        valueLabel={(col, v) => (col === 'status' && v === 'extracted' ? 'разобран' : undefined)}
      />
    </>
  )
}

const docModule = defineModule({
  ...hostModule,
  id: 'dochost',
  path: '/dochost',
  routes: [{ path: 'dochost', Component: DocHost }],
})

describe('HistoryDrawer columns and values', () => {
  it('names columns, formats values in the locale and shortens keys', async () => {
    const doc = {
      items: [
        {
          id: 9,
          table: 'documents',
          row_id: DOC,
          op: 'update',
          fields: [
            { column: 'status', old: 'extracting', new: 'extracted' },
            { column: 'doc_date', old: null, new: '2026-11-20' },
            { column: 'extracted_at', old: null, new: '2026-11-23T20:53:40.713776+00:00' },
            { column: 'total', old: null, new: 54.1 },
            { column: 'currency', old: null, new: 'EUR' },
            { column: 'size_bytes', old: 1024, new: 2048 },
            { column: 'original_sha256', old: null, new: '\\x0123456789abcdef0123' },
            { column: 'visibility', old: 'private', new: 'household' },
            { column: 'some_new_column', old: null, new: 'x' },
          ],
          actor_kind: 'pipeline',
          actor_id: testMe.id,
          run_id: null,
          at: '2026-11-23T20:53:40Z',
        },
      ],
    }
    const transport = createTestTransport((r) =>
      r.service(HistoryService, {
        getRecordHistory: (req) => {
          expect(req.table).toBe(Table.DOCUMENTS)
          return { items: doc.items.map((c) => fromRest(ChangeSchema, c)) }
        },
      }),
    )
    const { user } = renderApp({ modules: [docModule], path: '/dochost', transport })
    await user.click(await screen.findByRole('button', { name: 'open' }))
    const [item] = await screen.findAllByTestId('history-change')
    const field = (col: string) =>
      (item as HTMLElement).querySelector(`[data-column="${col}"]`) as HTMLElement
    expect(field('status')).toHaveTextContent('Статус')
    // The host names its own enum value; one it does not name stays as sent.
    expect(field('status')).toHaveTextContent('extracting → разобран')
    expect(field('doc_date')).toHaveTextContent('Дата документа')
    expect(field('doc_date')).toHaveTextContent('20.11.2026')
    expect(field('extracted_at')).toHaveTextContent('Распознан')
    expect(field('extracted_at')).toHaveTextContent('23.11.2026')
    expect(field('extracted_at')).not.toHaveTextContent('T20')
    expect(field('total')).toHaveTextContent(/54,10\s€/)
    expect(field('size_bytes')).toHaveTextContent('Размер')
    expect(field('size_bytes')).toHaveTextContent(/1\sкБ → 2\sкБ/)
    expect(field('original_sha256')).toHaveTextContent('01234567…')
    expect(field('original_sha256')).not.toHaveTextContent('\\x')
    expect(field('visibility')).toHaveTextContent('личная → общая')
    expect(field('some_new_column')).toHaveTextContent('Some new column')
    expect(item).not.toHaveTextContent('doc_date')
  })
})

describe('formatValue', () => {
  const ctx = { fmt: createFormatters('ru'), yes: 'да', no: 'нет' }
  it('renders stored JSON values', () => {
    expect(formatValue('x', null, ctx).text).toBe('—')
    expect(formatValue('x', true, ctx).text).toBe('да')
    expect(formatValue('amount', '-12.50', ctx).text).toBe('-12,50')
    expect(formatValue('amount', '-12.50', { ...ctx, currency: 'EUR' }).text).toMatch(/-12,50\s€/)
    expect(formatValue('x', { a: 1 }, ctx).text).toBe('{"a":1}')
    expect(formatValue('x', 'x'.repeat(200), ctx).text).toHaveLength(120)
    // A number-like text column (a contract number) stays text.
    expect(formatValue('contract_number', '0012345', ctx).text).toBe('0012345')
    const id = formatValue('account_id', '11111111-1111-4111-8111-111111111111', ctx)
    expect(id.text).toBe('11111111…')
    expect(id.title).toBe('11111111-1111-4111-8111-111111111111')
  })
})
