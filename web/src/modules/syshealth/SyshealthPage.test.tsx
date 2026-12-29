import type { MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import type { ServiceImpl } from '@connectrpc/connect'
import { screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AppError } from '../../gen/lifeholder/common/v1/errors_pb.ts'
import { BankService } from '../../gen/lifeholder/finance/v1/bank_pb.ts'
import { ConnectionStatus } from '../../gen/lifeholder/finance/v1/finance_pb.ts'
import { MailService } from '../../gen/lifeholder/mail/v1/mail_pb.ts'
import {
  FailedJobState,
  type GetSourceHealthResponseSchema,
  SourceHealthService,
  SourceKey,
  Status,
} from '../../gen/lifeholder/syshealth/v1/syshealth_pb.ts'
import { meInEnglish } from '../../test/identity.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport, rpcError } from '../../test/transport.ts'
import syshealthModule from './index.ts'
import { errorKind, errorText, jobLabel } from './labels.ts'
import { sourceLink } from './links.ts'
import { ago } from './queries.ts'

setupMswServer()

const ts = (iso: string) => timestampFromDate(new Date(iso))

const overview: MessageInitShape<typeof GetSourceHealthResponseSchema> = {
  checkedAt: ts('2026-11-21T09:00:00Z'),
  sources: [
    {
      key: SourceKey.GMAIL,
      status: Status.FAILING,
      integration: true,
      lastSuccessAt: ts('2026-11-18T09:00:00Z'),
      lastFailureAt: ts('2026-11-21T08:55:00Z'),
      failures: 3,
      lastError: 'error (*oauth2.RetrieveError) <b>see https://accounts.example.org/x</b>',
      kinds: [
        {
          kind: 'mail.sync_account',
          failures: 3,
          lastError: 'error (*oauth2.RetrieveError)',
          lastSuccessAt: ts('2026-11-18T09:00:00Z'),
        },
      ],
      alerted: true,
    },
    {
      key: SourceKey.BANK,
      status: Status.OK,
      integration: true,
      lastSuccessAt: ts('2026-11-21T07:00:00Z'),
      accounts: 3,
    },
    {
      key: SourceKey.ECB,
      status: Status.STALE,
      integration: true,
      lastSuccessAt: ts('2026-11-15T07:00:00Z'),
    },
  ],
  failedJobs: [
    {
      id: 42n,
      kind: 'mail.sync_account',
      source: SourceKey.GMAIL,
      state: FailedJobState.DISCARDED,
      attempt: 3,
      maxAttempts: 3,
      error: 'error (*oauth2.RetrieveError)',
      at: ts('2026-11-21T08:55:00Z'),
    },
  ],
  llm: {
    configured: true,
    spentTodayUsd: 1.25,
    limitUsd: 5,
    days: [
      { day: '2026-11-20', usd: 0.5 },
      { day: '2026-11-21', usd: 1.25 },
    ],
    calls24h: 40,
    errors24h: 2,
  },
}

function transport(impl: Partial<ServiceImpl<typeof SourceHealthService>>) {
  return createTestTransport((r) =>
    r.service(SourceHealthService, { getSourceHealth: () => overview, ...impl }),
  )
}

const row = (source: string) =>
  screen
    .getAllByTestId('syshealth-source')
    .find((el) => el.getAttribute('data-source') === source) as HTMLElement

describe('SyshealthPage', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-11-21T09:00:00Z'))
  })
  afterEach(() => vi.useRealTimers())

  it('shows the figures, the sources with what to do, retries a job and checks now', async () => {
    const retried: bigint[] = []
    let checked = 0
    const { user } = renderApp({
      modules: [syshealthModule],
      path: '/system/sources',
      transport: transport({
        retrySourceJob: (req) => {
          retried.push(req.id)
          return {}
        },
        checkSourceHealth: () => {
          checked++
          return {}
        },
      }),
    })
    await screen.findByTestId('syshealth-tracker')
    expect(await screen.findByTestId('syshealth-kpi-sources')).toHaveTextContent('1/3')
    expect(screen.getByTestId('syshealth-kpi-sources')).toHaveTextContent(
      'сбоят: 1, давно не обновлялись: 1',
    )
    expect(screen.getByTestId('syshealth-kpi-jobs')).toHaveTextContent('1')
    expect(screen.getByTestId('syshealth-kpi-llm')).toHaveTextContent('1,25')

    const gmail = row('gmail')
    expect(gmail).toHaveAttribute('data-status', 'failing')
    expect(gmail).toHaveTextContent('сбоит')
    expect(within(gmail).getByTestId('syshealth-failure')).toHaveTextContent(
      'Неудачных попыток подряд: 3',
    )
    expect(within(gmail).getByTestId('syshealth-failure')).toHaveTextContent(
      'Ошибка: нет доступа: нужно переподключить источник',
    )
    expect(gmail).toHaveTextContent('3 дня назад')
    expect(gmail).toHaveTextContent('Задача создана')
    expect(gmail).toHaveTextContent('Переподключите источник в настройках')
    const bank = row('bank')
    expect(bank).toHaveTextContent('работает')
    expect(bank).toHaveTextContent('Счетов: 3')
    expect(bank).toHaveTextContent('Ничего делать не нужно')
    expect(row('ecb')).toHaveTextContent('давно не обновлялся')

    const job = screen.getByTestId('syshealth-job')
    expect(job).toHaveTextContent('Почта: синхронизация')
    expect(job).not.toHaveTextContent('mail.sync_account')
    expect(job).toHaveTextContent('остановлена')
    expect(job).toHaveTextContent('попытка 3 из 3')
    await user.click(within(job).getByTestId('syshealth-retry'))
    await waitFor(() => expect(retried).toEqual([42n]))
    expect(await within(job).findByText('Поставлена в очередь')).toBeInTheDocument()

    expect(screen.getByTestId('syshealth-llm-today')).toHaveTextContent('1,25')
    expect(screen.getByTestId('syshealth-llm')).toHaveTextContent('из лимита 5,00')
    expect(screen.getByTestId('syshealth-llm-calls')).toHaveTextContent('40 вызовов, ошибок: 2')

    await user.click(screen.getByTestId('syshealth-check'))
    await waitFor(() => expect(checked).toBe(1))
    expect(await screen.findByText('Проверка запущена')).toBeInTheDocument()
  })

  it('opens a source from its deep link, its raw error as plain text', async () => {
    const { user, router } = renderApp({
      modules: [syshealthModule],
      path: sourceLink('gmail'),
      transport: transport({}),
    })
    const drawer = await screen.findByTestId('syshealth-drawer')
    await waitFor(() => expect(row('gmail')).toHaveAttribute('aria-current', 'true'))
    expect(within(drawer).getByRole('heading', { name: 'Gmail' })).toBeInTheDocument()
    expect(within(drawer).getByTestId('syshealth-todo')).toHaveTextContent(
      'Переподключите источник в настройках',
    )
    expect(within(drawer).getByTestId('syshealth-settings-link')).toHaveAttribute(
      'href',
      '/system/settings?section=connections',
    )
    // The error text is the server's string: markup in it stays characters.
    const raw = within(drawer).getByTestId('syshealth-raw-error')
    expect(raw).toHaveTextContent('<b>see')
    expect(raw.querySelector('b')).toBeNull()
    expect(within(drawer).getAllByTestId('syshealth-kind')[0]).toHaveTextContent(
      'Почта: синхронизация',
    )

    // A failed job's row opens its source; the next arrow walks the sources.
    await user.click(within(drawer).getByTestId('record-next'))
    await waitFor(() => expect(router.state.location.search).toBe('?source=bank'))
  })

  it('lists the source’s own connections with their problem lines', async () => {
    const { user } = renderApp({
      modules: [syshealthModule],
      path: sourceLink('gmail'),
      transport: createTestTransport((r) => {
        r.service(SourceHealthService, { getSourceHealth: () => overview })
        r.service(MailService, {
          getGoogleAccount: () => ({
            account: {
              configured: true,
              linked: true,
              email: 'anna@example.org',
              lastSyncAt: ts('2026-11-18T09:00:00Z'),
              lastError: 'error (*oauth2.RetrieveError)',
            },
          }),
        })
        r.service(BankService, {
          getBankStatus: () => ({
            configured: true,
            connections: [
              {
                id: 'c1',
                bankName: 'Muster Bank',
                country: 'DE',
                status: ConnectionStatus.ACTIVE,
                accounts: ['Giro'],
                validUntil: ts('2027-02-01T00:00:00Z'),
              },
            ],
          }),
        })
      }),
    })
    const drawer = await screen.findByTestId('syshealth-drawer')
    const google = await within(drawer).findByTestId('syshealth-connection')
    expect(google).toHaveTextContent('anna@example.org')
    expect(google).toHaveTextContent('3 дня назад')
    expect(google).toHaveTextContent('Последняя ошибка:')
    await user.click(within(drawer).getByTestId('record-next'))
    const bank = await within(await screen.findByTestId('syshealth-drawer')).findByText(
      'Muster Bank · Giro',
    )
    expect(bank.closest('li')).toHaveTextContent('ещё не синхронизировался')
  })

  it('says so when the linked source is not among the caller’s', async () => {
    renderApp({
      modules: [syshealthModule],
      path: sourceLink('ibkr'),
      transport: transport({}),
    })
    const drawer = await screen.findByTestId('syshealth-drawer')
    expect(await within(drawer).findByText(/Такого источника среди ваших нет/)).toBeInTheDocument()
  })

  it('shows the error with a retry when the overview fails, in English', async () => {
    meInEnglish()
    let calls = 0
    renderApp({
      modules: [syshealthModule],
      path: '/system/sources',
      locale: 'en',
      transport: transport({
        getSourceHealth: () => {
          calls++
          throw rpcError(AppError.UNAVAILABLE, 'unavailable')
        },
      }),
    })
    expect(await screen.findByRole('alert')).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Sources', level: 1 })).toBeInTheDocument()
    expect(calls).toBeGreaterThan(0)
  })

  it('asks for the caller’s own overview only: an empty request', async () => {
    const seen: unknown[] = []
    renderApp({
      modules: [syshealthModule],
      path: '/system/sources',
      transport: transport({
        getSourceHealth: (req) => {
          seen.push(req)
          return { checkedAt: ts('2026-11-21T09:00:00Z') }
        },
      }),
    })
    expect(await screen.findByText('Пока ни одна задача не запускалась.')).toBeInTheDocument()
    // No owner or scope override exists in the request: the server decides whose sources these are.
    expect(seen.length).toBeGreaterThan(0)
    for (const r of seen)
      expect(Object.keys(r as object).filter((k) => k !== '$typeName')).toEqual([])
  })

  it('names job kinds and reads error texts', () => {
    expect(jobLabel('ru', 'documents.extract')).toBe('Документы: распознавание документа')
    expect(jobLabel('ru', 'tax.purchases_backfill')).toBe('Налоги: фоновая задача')
    expect(jobLabel('en', 'unknown.kind')).toBe('unknown.kind')
    expect(errorKind('JobCancelError: refresh failed')).toBe('cancelled')
    expect(errorKind('context deadline exceeded')).toBe('timeout')
    expect(errorKind('status 429 Too Many Requests')).toBe('rateLimit')
    expect(errorKind('dial tcp: connection refused')).toBe('network')
    expect(errorKind('upstream returned 503')).toBe('upstream')
    expect(errorKind('document extraction failed (*pdf.Error)')).toBe('extract')
    // The cause wins over the cancellation and over the Safe message wrapping it.
    expect(errorKind('JobCancelError: account cannot sync (oauth2: invalid_grant)')).toBe('auth')
    expect(errorKind('JobCancelError: carrier tracking failed (timeout)')).toBe('timeout')
    expect(errorKind('JobCancelError: carrier tracking failed (*shipments.TrackError)')).toBe(
      'carrier',
    )
    expect(errorKind('JobCancelError: account cannot sync')).toBe('account')
    expect(errorKind('JobCancelError: calendar not configured')).toBe('calendarSetup')
    expect(errorKind('job has no scope')).toBe('other')
    expect(errorText('ru', 'job has no scope')).toBe('задача завершилась с ошибкой')
    expect(errorText('en', 'JobCancelError: account cannot sync')).toBe(
      'the account is not linked or the bank closed access to it',
    )
  })

  it('formats relative times and builds source links', () => {
    const now = new Date('2026-11-21T09:00:00Z')
    expect(ago(new Date('2026-11-18T09:00:00Z'), now, 'en')).toBe('3 days ago')
    expect(ago(new Date('2026-11-21T08:30:00Z'), now, 'en')).toBe('30 minutes ago')
    expect(sourceLink('bank')).toBe('/system/sources?source=bank')
  })
})
