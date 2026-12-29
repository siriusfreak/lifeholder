import type { MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { AppError } from '../../gen/lifeholder/common/v1/errors_pb.ts'
import {
  type CreateExportRunRequest,
  ExportService,
  type GetExportOverviewResponseSchema,
  Lang,
  Preset,
  type RunSchema,
  Status,
} from '../../gen/lifeholder/export/v1/export_pb.ts'
import { cancelIn, confirmIn } from '../../test/confirm.ts'
import { meInEnglish } from '../../test/identity.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport, rpcError } from '../../test/transport.ts'
import exportModule from './index.ts'

setupMswServer()

type RunInit = MessageInitShape<typeof RunSchema>
type OverviewInit = MessageInitShape<typeof GetExportOverviewResponseSchema>

const R1 = '00000000-0000-4000-8000-0000000000e1'
const R2 = '00000000-0000-4000-8000-0000000000e2'
const ts = (iso: string) => timestampFromDate(new Date(iso))

const run = (over: RunInit = {}): RunInit => ({
  id: R1,
  preset: Preset.FULL,
  lang: Lang.RU,
  includeHousehold: true,
  includeFiles: true,
  includeMail: false,
  status: Status.DONE,
  sizeBytes: 5_242_880n,
  tableCount: 12,
  rowCount: 3400,
  fileCount: 87,
  skippedCount: 2,
  downloads: 0,
  createdAt: ts('2026-11-20T09:00:00Z'),
  startedAt: ts('2026-11-20T09:00:05Z'),
  finishedAt: ts('2026-11-20T09:03:00Z'),
  expiresAt: ts('2026-11-27T09:03:00Z'),
  ...over,
})

const overview = (over: OverviewInit = {}): OverviewInit => ({
  runs: [],
  taxYears: [2025, 2024],
  hasMail: true,
  expiryDays: 7,
  schemaVersion: 1,
  ...over,
})

function setup(opts: {
  overview: OverviewInit
  create?: (req: CreateExportRunRequest) => unknown
  path?: string
  locale?: 'ru' | 'en'
}) {
  const calls: string[] = []
  const created: CreateExportRunRequest[] = []
  const transport = createTestTransport((router) =>
    router.service(ExportService, {
      getExportOverview: async () => opts.overview,
      createExportRun: async (req) => {
        created.push(req)
        const answer = opts.create?.(req)
        if (answer instanceof Error) throw answer
        return { run: run({ status: Status.QUEUED }) }
      },
      deleteExportRun: async (req) => {
        calls.push(`delete ${req.id}`)
        return {}
      },
    }),
  )
  const view = renderApp({
    modules: [exportModule],
    path: opts.path ?? '/system/export',
    transport,
    ...(opts.locale ? { locale: opts.locale } : {}),
  })
  return { ...view, calls, created }
}

describe('ExportPage', () => {
  it("lists only the caller's runs the server returns, with state, size and a plain download link", async () => {
    // The server scopes the runs to the caller; the page adds none and hides none.
    setup({
      overview: overview({
        runs: [
          run(),
          run({
            id: R2,
            preset: Preset.TAX_ADVISOR,
            taxYear: 2025,
            status: Status.FAILED,
            errorClass: 'timeout',
            includeHousehold: false,
            sizeBytes: 0n,
          }),
        ],
      }),
    })
    const rows = await screen.findAllByTestId('export-run')
    expect(rows).toHaveLength(2)
    const done = rows[0] as HTMLElement
    expect(within(done).getByTestId('export-run-status')).toHaveTextContent('Готов')
    expect(done).toHaveTextContent('Полный архив')
    expect(done).toHaveTextContent('с общими данными · RU')
    expect(done).toHaveTextContent('5 МБ')
    // The archive stays a plain HTTP download, not an RPC.
    const link = within(done).getByTestId('export-download')
    expect(link.tagName).toBe('A')
    expect(link).toHaveAttribute('href', `/api/export/runs/${R1}/download`)
    expect(link).toHaveAttribute('download')

    const failed = rows[1] as HTMLElement
    expect(failed).toHaveTextContent('Для Steuerberater, 2025')
    expect(within(failed).getByTestId('export-run-failure')).toHaveTextContent(
      'не уложился во время',
    )
    expect(within(failed).queryByTestId('export-download')).toBeNull()
    expect(screen.getByText('Готовый архив хранится 7 дн., потом удаляется.')).toBeInTheDocument()
  })

  it('shows an empty list when the server has no runs for the caller', async () => {
    setup({ overview: overview() })
    expect(await screen.findByText('Архивов пока нет.')).toBeInTheDocument()
    expect(screen.queryByTestId('export-run')).toBeNull()
  })

  it('deletes a run only after a confirmation', async () => {
    const { user, calls } = setup({ overview: overview({ runs: [run()] }) })
    const row = await screen.findByTestId('export-run')
    await user.click(within(row).getByTestId('export-delete'))
    await cancelIn(user, /Удалить этот архив\?/)
    expect(calls).toEqual([])
    await user.click(within(row).getByTestId('export-delete'))
    await confirmIn(user, /Удалить этот архив\?/, 'Да, удалить')
    await waitFor(() => expect(calls).toEqual([`delete ${R1}`]))
  })

  it('opens a run in the drawer with its details', async () => {
    const { user } = setup({ overview: overview({ runs: [run({ downloads: 3 })] }) })
    const row = await screen.findByTestId('export-run')
    await user.click(within(row).getByRole('button', { name: /Полный архив/ }))
    const details = await screen.findByTestId('export-run-details')
    expect(details).toHaveTextContent('таблиц 12 · строк 3400 · файлов 87')
    expect(details).toHaveTextContent('пропущено 2 (см. README)')
    expect(details).toHaveTextContent('Скачан 3 раз')
  })

  it('asks for an explicit confirmation before mail goes into the archive', async () => {
    const { user, created } = setup({ overview: overview() })
    await user.click(await screen.findByTestId('export-new'))
    const form = await screen.findByTestId('export-form')
    expect(within(form).getByRole('checkbox', { name: /Общие данные семьи/ })).toBeChecked()
    expect(within(form).getByRole('checkbox', { name: /Файлы документов/ })).toBeChecked()
    await user.click(within(form).getByRole('checkbox', { name: /Моя почта/ }))
    await user.click(within(form).getByRole('checkbox', { name: /Общие данные семьи/ }))
    await user.click(within(form).getByRole('button', { name: /Собрать архив/ }))
    // Without the tick the request is not sent and the field says why.
    expect(await within(form).findByTestId('export-mail-confirm-error')).toHaveTextContent(
      'подтвердите, что ваша почта попадёт в архив',
    )
    expect(created).toHaveLength(0)
    await user.click(within(form).getByRole('checkbox', { name: /Да, я понимаю/ }))
    await user.click(within(form).getByRole('button', { name: /Собрать архив/ }))
    await waitFor(() => expect(created).toHaveLength(1))
    expect(created[0]).toMatchObject({
      preset: Preset.FULL,
      lang: Lang.RU,
      includeHousehold: false,
      includeFiles: true,
      includeMail: true,
      confirmMail: true,
    })
    expect(created[0]?.taxYear).toBeUndefined()
    await waitFor(() => expect(screen.queryByTestId('export-form')).toBeNull())
  })

  it('builds the Steuerberater preset for a chosen year, in English', async () => {
    meInEnglish()
    const { user, created } = setup({ overview: overview({ hasMail: false }), locale: 'en' })
    await user.click(await screen.findByTestId('export-new'))
    const form = await screen.findByTestId('export-form')
    expect(within(form).queryByRole('checkbox', { name: /My mail/ })).toBeNull()
    await user.click(within(form).getByRole('button', { name: /What to export/ }))
    await user.click(await screen.findByRole('option', { name: /For the Steuerberater/ }))
    await user.click(within(form).getByRole('button', { name: /Tax year/ }))
    await user.click(await screen.findByRole('option', { name: '2024' }))
    await user.click(within(form).getByRole('button', { name: /Table language/ }))
    await user.click(await screen.findByRole('option', { name: 'Deutsch' }))
    await user.click(within(form).getByRole('button', { name: /Build the archive/ }))
    await waitFor(() => expect(created).toHaveLength(1))
    expect(created[0]).toMatchObject({
      preset: Preset.TAX_ADVISOR,
      taxYear: 2024,
      lang: Lang.DE,
      includeMail: false,
    })
  })

  it("puts the server's field violations on the fields", async () => {
    const { user } = setup({
      overview: overview(),
      create: () => rpcError(AppError.INVALID, 'invalid', { violations: { lang: 'enum.in' } }),
    })
    await user.click(await screen.findByTestId('export-new'))
    const form = await screen.findByTestId('export-form')
    await user.click(within(form).getByRole('button', { name: /Собрать архив/ }))
    const lang = within(form).getByRole('button', { name: /Язык таблиц/ })
    await waitFor(() => expect(lang.closest('.kit-field')).toHaveTextContent('Проверьте значение'))
    expect(within(form).queryByRole('alert')).toBeNull()
  })

  it('blocks a second archive while one is being built', async () => {
    meInEnglish()
    setup({ overview: overview({ runs: [run({ status: Status.RUNNING })] }), locale: 'en' })
    expect(await screen.findByText('An archive is being built — wait for it.')).toBeInTheDocument()
    expect(screen.getByTestId('export-new')).toBeDisabled()
    expect(screen.getByTestId('export-run-status')).toHaveTextContent('Building…')
    expect(screen.queryByTestId('export-delete')).toBeNull()
  })

  it('translates a refused request under the form', async () => {
    const { user } = setup({
      overview: overview(),
      create: () => rpcError(AppError.ALREADY_RUNNING, 'already_running'),
    })
    await user.click(await screen.findByTestId('export-new'))
    const form = await screen.findByTestId('export-form')
    await user.click(within(form).getByRole('button', { name: /Собрать архив/ }))
    expect(await within(form).findByRole('alert')).toHaveTextContent('архив уже собирается')
  })
})
