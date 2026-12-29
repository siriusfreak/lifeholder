import { screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import type { components as PayrollC } from '../../api/gen/payroll.ts'
import { defineModule } from '../../app/module.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import type {
  CalendarSettings,
  Day,
  DriveImport,
  DriveSettings,
  WorkdaySummary,
} from '../../test/restTypes.ts'
import { CalendarSettingsCard } from './CalendarSettingsCard.tsx'
import { DriveSettingsCard } from './DriveSettingsCard.tsx'
import documentsModule from './index.ts'
import { workMessages } from './workI18n.ts'

setupMswServer()

// The workday summary sits on «План и капитал → Доходы», whose payroll the REST fixtures answer.
type Payslip = PayrollC['schemas']['Payslip']
type WageSummary = PayrollC['schemas']['WageSummary']

const year = new Date().getFullYear()

// The settings cards are mounted by the Settings page; here they get a route of their own, next to
// the real documents module (whose event kinds drive SSE invalidation).
const cardsModule = defineModule({
  id: 'worktest',
  messages: workMessages,
  navLabelKey: 'filter.payroll',
  icon: 'doc',
  order: 99,
  hub: 'system',
  scope: 'household',
  path: '/worktest',
  routes: [
    {
      path: 'worktest',
      element: (
        <>
          <DriveSettingsCard />
          <CalendarSettingsCard />
        </>
      ),
    },
  ],
  eventKinds: {},
})

const summary: WageSummary = {
  person_id: '00000000-0000-0000-0000-000000000001',
  is_mine: true,
  employer: 'Muster Software GmbH',
  certificate: false,
  months: 10,
  payslip_months: 10,
  payslip_ids: [],
  basis: [
    {
      kind: 'payslips',
      from: 1,
      to: 10,
      months: [1, 2, 3, 4, 5, 6, 7, 8, 9, 10],
      gross: '63280.00',
    },
  ],
  needs_review: 0,
  duplicates: 0,
  gross: '63280.00',
  lohnsteuer: '10512.50',
  soli: '0.00',
  kirchensteuer: '841.00',
  rv_employee: '5885.00',
  kv_employee: '4823.40',
  pv_employee: '1157.70',
  av_employee: '822.60',
  bav: '2000.00',
  tax_class: 3,
  visibility: 'private',
}

function workdays(over: Partial<WorkdaySummary> = {}): WorkdaySummary {
  return {
    year,
    through: `${year}-11-20`,
    configured: true,
    office_days: 64,
    home_office_days: 156,
    business_trip_days: 3,
    vacation_days: 25,
    sick_days: 2,
    holiday_days: 6,
    off_days: 0,
    distance_km: '11.0',
    commute_km: '704.0',
    conflict_days: 0,
    no_other_workplace: false,
    trips: [],
    months: Array.from({ length: 12 }, (_, i) => ({
      month: i + 1,
      office: 6,
      home_office: 12,
      business_trip: 0,
      vacation: 2,
      sick: 0,
      holiday: 0,
      off: 0,
      conflicts: 0,
      counted: i < 11,
    })),
    ...over,
  }
}

function payrollHandlers(slips: () => Payslip[]) {
  return [
    http.get('*/api/payroll/payslips', () => HttpResponse.json(slips())),
    http.get('*/api/payroll/summary', () => HttpResponse.json([summary])),
    http.get('*/api/payroll/notices', () => HttpResponse.json([])),
    http.get('*/api/calendar/workdays', () => HttpResponse.json(workdays())),
  ]
}

describe('workdays on «Доходы»', () => {
  it('reviews and corrects a day', async () => {
    const puts: { date: string; kind: string }[] = []
    let days: Day[] = [
      { date: `${year}-01-05`, kind: 'office', source: 'default', home_office: false },
      {
        date: `${year}-01-06`,
        kind: 'vacation',
        source: 'calendar',
        reason: 'Urlaub',
        home_office: false,
      },
      {
        date: `${year}-01-07`,
        kind: 'office',
        source: 'calendar',
        reason: 'Workshop',
        home_office: false,
        conflict: 'office_and_home_office',
      },
    ]
    server.use(
      ...payrollHandlers(() => []),
      http.get('*/api/calendar/days', () => HttpResponse.json(days)),
      http.put('*/api/calendar/days/:date', async ({ params, request }) => {
        const body = (await request.json()) as { kind: Day['kind'] }
        puts.push({ date: String(params.date), kind: body.kind })
        days = days.map((d) =>
          d.date === params.date ? { ...d, kind: body.kind, source: 'user' } : d,
        )
        return HttpResponse.json(days.find((d) => d.date === params.date))
      }),
    )
    const { user } = renderApp({ path: '/documents?filter=payroll' })
    const review = await screen.findByTestId('workdays-review')
    await user.click(within(review).getByText('Проверить дни'))
    await user.selectOptions(screen.getByTestId('workdays-review-month'), `${year}-01`)
    const select = await screen.findByTestId(`workday-kind-${year}-01-05`)
    expect(screen.getAllByTestId('workday-row')[1]).toHaveTextContent('из календаря · Urlaub')
    expect(screen.getByTestId(`workday-conflict-${year}-01-07`)).toHaveTextContent(
      'офис + homeoffice',
    )
    await user.selectOptions(select, 'sick')
    await waitFor(() => expect(puts).toEqual([{ date: `${year}-01-05`, kind: 'sick' }]))
    expect(await screen.findByTestId(`workday-reset-${year}-01-05`)).toBeInTheDocument()
  })

  it('warns when office days were never set', async () => {
    server.use(
      http.get('*/api/calendar/workdays', () => HttpResponse.json(workdays({ configured: false }))),
      ...payrollHandlers(() => []),
    )
    renderApp({ path: '/documents?filter=payroll' })
    expect(await screen.findByTestId('workdays-not-configured')).toHaveTextContent(
      'Офисные дни не настроены',
    )
  })

  it('shows conflicts and business trips', async () => {
    server.use(
      http.get('*/api/calendar/workdays', () =>
        HttpResponse.json(
          workdays({
            conflict_days: 2,
            trips: [
              { from: `${year}-05-04`, to: `${year}-05-04`, days: 1 },
              { from: `${year}-06-08`, to: `${year}-06-10`, days: 3 },
            ],
          }),
        ),
      ),
      ...payrollHandlers(() => []),
    )
    renderApp({ path: '/documents?filter=payroll' })
    expect(await screen.findByTestId('workdays-conflicts')).toHaveTextContent(
      'Дней с поездкой и homeoffice одновременно: 2',
    )
    expect(screen.getByTestId('workdays-trips')).toHaveTextContent(
      'Командировок: 2, дней в отъезде: 4',
    )
  })

  it('imports from HiBob and lists days from mail and HiBob', async () => {
    let sources = {
      feed_configured: false,
      feed_host: '',
      feed_status: 'none' as const,
      file_name: '',
      evidence: [
        {
          id: '00000000-0000-4000-8000-000000000001',
          source: 'mail' as const,
          origin: 'mail' as const,
          kind: 'business_trip' as const,
          from: `${year}-02-10`,
          to: `${year}-02-12`,
          half_day: false,
          label: 'travel.example',
          location: 'Copenhagen',
        },
      ],
    }
    const puts: string[] = []
    let uploads = 0
    server.use(
      ...payrollHandlers(() => []),
      http.get('*/api/calendar/sources', () => HttpResponse.json(sources)),
      http.put('*/api/calendar/sources/hibob-feed', async ({ request }) => {
        puts.push(((await request.json()) as { url: string }).url)
        sources = {
          ...sources,
          feed_configured: true,
          feed_host: 'app.hibob.com',
          feed_status: 'pending' as never,
        }
        return HttpResponse.json(sources)
      }),
      http.post('*/api/calendar/sources/hibob-file', () => {
        uploads++
        return HttpResponse.json({ rows: 5, imported: 3, skipped: 2, removed: 0 })
      }),
    )
    const { user } = renderApp({ path: '/documents?filter=payroll' })
    const box = await screen.findByTestId('workday-imports')
    await user.click(within(box).getByText('Импорт дней: почта и HiBob'))
    expect(await screen.findByTestId('workday-evidence-row')).toHaveTextContent('командировка')
    expect(screen.getByTestId('workday-evidence-row')).toHaveTextContent(
      'из почты · travel.example · Copenhagen',
    )
    await user.type(screen.getByTestId('hibob-feed-url'), 'https://app.hibob.com/ics/x')
    await user.click(screen.getByTestId('hibob-feed-save'))
    await waitFor(() => expect(puts).toEqual(['https://app.hibob.com/ics/x']))
    expect(await screen.findByTestId('hibob-feed-state')).toHaveTextContent('app.hibob.com')
    const file = new File(
      ['Policy type,Start date,End date\nHoliday,2025-03-03,2025-03-07\n'],
      'time-off.csv',
      {
        type: 'text/csv',
      },
    )
    await user.upload(screen.getByTestId('hibob-file'), file)
    await user.click(screen.getByTestId('hibob-file-upload'))
    expect(await screen.findByTestId('hibob-file-result')).toHaveTextContent(
      'Строк 5: импортировано 3, пропущено 2, удалено 0.',
    )
    expect(uploads).toBe(1)
  })

  it('offers the pasted session only where the server has a session import', async () => {
    server.use(
      ...payrollHandlers(() => []),
      http.get('*/api/calendar/sources', () =>
        HttpResponse.json({
          feed_configured: false,
          feed_host: '',
          feed_status: 'none',
          file_name: '',
          evidence: [],
          session_sync: false,
        }),
      ),
    )
    const { user } = renderApp({ path: '/documents?filter=payroll' })
    const box = await screen.findByTestId('workday-imports')
    await user.click(within(box).getByText('Импорт дней: почта и HiBob'))
    expect(await screen.findByTestId('hibob-feed-state')).toBeInTheDocument()
    expect(screen.getByTestId('hibob-file')).toBeInTheDocument()
    expect(screen.queryByTestId('hibob-curl')).not.toBeInTheDocument()
  })

  it('syncs time off from a pasted cURL and empties the field', async () => {
    const sent: string[] = []
    let expired = false
    server.use(
      ...payrollHandlers(() => []),
      http.get('*/api/calendar/sources', () =>
        HttpResponse.json({
          feed_configured: false,
          feed_host: '',
          feed_status: 'none',
          file_name: '',
          evidence: [],
          session_sync: true,
        }),
      ),
      http.post('*/api/calendar/sources/hibob-curl', async ({ request }) => {
        sent.push(((await request.json()) as { curl: string }).curl)
        if (expired) {
          return HttpResponse.json(
            {
              type: 'about:blank',
              title: 'Unprocessable Entity',
              status: 422,
              code: 'hibob_session_expired',
              detail: 'session expired — copy a fresh request',
            },
            { status: 422, headers: { 'Content-Type': 'application/problem+json' } },
          )
        }
        return HttpResponse.json({
          pages: 7,
          policies: ['Holiday', 'Sick'],
          requests: 9,
          imported: 8,
          removed: 1,
          skipped: 1,
          years: [2025, 2026],
        })
      }),
    )
    const { user } = renderApp({ path: '/documents?filter=payroll' })
    const box = await screen.findByTestId('workday-imports')
    await user.click(within(box).getByText('Импорт дней: почта и HiBob'))
    const field = await screen.findByTestId('hibob-curl')
    expect(screen.getByText('Вставьте cURL из HR-системы')).toBeInTheDocument()
    const pasted =
      "curl 'https://app.hibob.com/api/timeoff/employees/1/cycles-log/policy-types/Holiday' -b 'hibob=x'"
    await user.click(field)
    await user.paste(pasted)
    await user.click(screen.getByTestId('hibob-curl-sync'))
    expect(await screen.findByTestId('hibob-curl-result')).toHaveTextContent(
      'Страниц 7, заявок 9: импортировано 8, удалено 1, пропущено 1. Годы: 2025, 2026.',
    )
    expect(sent).toEqual([pasted])
    expect(field).toHaveValue('')
    expired = true
    await user.click(field)
    await user.paste(pasted)
    await user.click(screen.getByTestId('hibob-curl-sync'))
    expect(await within(box).findByRole('alert')).toHaveTextContent(
      'сессия HiBob истекла — скопируйте свежий запрос',
    )
    expect(field).toHaveValue('')
  })
})

const driveDefaults: DriveSettings = {
  configured: false,
  enabled: false,
  folder_name: 'Scans',
  default_visibility: 'private',
  status: 'pending',
  imported_count: 0,
  connection: 'connected',
}

const calendarDefaults: CalendarSettings = {
  configured: false,
  enabled: false,
  office_days: [],
  commute_km: '0.0',
  office_address: '',
  no_other_workplace: false,
  status: 'pending',
  lifeholder_calendar: false,
  connection: 'connected',
}

describe('settings cards', () => {
  it('saves the Drive folder and default visibility, then shows imports and syncs', async () => {
    let drive = driveDefaults
    const bodies: unknown[] = []
    let synced = 0
    const imports: DriveImport[] = [
      {
        id: 'i1',
        name: 'scan_001.pdf',
        mime_type: 'application/pdf',
        status: 'imported',
        document_id: 'd9',
        imported_at: `${year}-11-20T08:00:00Z`,
      },
      {
        id: 'i2',
        name: 'notes.docx',
        mime_type: 'application/msword',
        status: 'skipped',
        skip_reason: 'unsupported_type',
        imported_at: `${year}-11-20T08:00:00Z`,
      },
    ]
    server.use(
      http.get('*/api/drive/settings', () => HttpResponse.json(drive)),
      http.put('*/api/drive/settings', async ({ request }) => {
        const body = (await request.json()) as Pick<
          DriveSettings,
          'folder_name' | 'default_visibility' | 'enabled'
        >
        bodies.push(body)
        drive = {
          ...drive,
          ...body,
          configured: true,
          status: 'ok',
          imported_count: 1,
          last_sync_at: `${year}-11-20T08:00:00Z`,
        }
        return HttpResponse.json(drive)
      }),
      http.get('*/api/drive/imports', () => HttpResponse.json(imports)),
      http.post('*/api/drive/sync', () => {
        synced++
        return new HttpResponse(null, { status: 202 })
      }),
      http.get('*/api/calendar/settings', () => HttpResponse.json(calendarDefaults)),
    )
    const { user } = renderApp({ path: '/worktest', modules: [documentsModule, cardsModule] })
    const card = await screen.findByTestId('drive-settings')
    const folder = await within(card).findByTestId('drive-folder')
    expect(folder).toHaveValue('Scans')
    expect(within(card).getByTestId('connection-chip')).toHaveTextContent('подключено')
    expect(within(card).queryByTestId('drive-status')).not.toBeInTheDocument()
    await user.click(within(card).getByTestId('drive-visibility-household'))
    await user.click(within(card).getByTestId('drive-save'))
    await waitFor(() =>
      expect(bodies).toEqual([
        { folder_name: 'Scans', default_visibility: 'household', enabled: true },
      ]),
    )
    expect(await within(card).findByTestId('drive-status')).toHaveTextContent(
      'импортировано файлов: 1',
    )
    const rows = await within(card).findAllByTestId('drive-import')
    expect(rows[0]).toHaveTextContent('scan_001.pdf')
    expect(within(rows[0] as HTMLElement).getByRole('link')).toHaveAttribute(
      'href',
      '/papers/documents/d9',
    )
    expect(rows[1]).toHaveTextContent('пропущен: не PDF/JPG')
    expect(within(card).getByTestId('drive-visibility-household')).toHaveAttribute(
      'data-selected',
      'true',
    )
    await user.click(within(card).getByTestId('drive-sync'))
    await waitFor(() => expect(synced).toBe(1))
  })

  it('tells how to connect Google when Drive access is missing', async () => {
    server.use(
      http.get('*/api/drive/settings', () =>
        HttpResponse.json({ ...driveDefaults, connection: 'needs_reauth' }),
      ),
      http.get('*/api/calendar/settings', () =>
        HttpResponse.json({ type: 'about:blank', title: 'Error', status: 500 }, { status: 500 }),
      ),
    )
    renderApp({ path: '/worktest', modules: [documentsModule, cardsModule] })
    expect(await screen.findByTestId('drive-conn-hint')).toHaveTextContent('Мои подключения')
    expect(screen.getByTestId('connection-chip')).toHaveTextContent('переподключить')
    expect(await screen.findByTestId('calendar-settings-error')).toBeInTheDocument()
  })

  it('saves office days and the commute distance', async () => {
    let cal = calendarDefaults
    const bodies: unknown[] = []
    server.use(
      http.get('*/api/drive/settings', () => HttpResponse.json(driveDefaults)),
      http.get('*/api/calendar/settings', () => HttpResponse.json(cal)),
      http.put('*/api/calendar/settings', async ({ request }) => {
        const body = (await request.json()) as {
          office_days: number[]
          commute_km: string
          enabled: boolean
        }
        bodies.push(body)
        cal = { ...cal, ...body, commute_km: '11.5', configured: true, status: 'ok' }
        return HttpResponse.json(cal)
      }),
    )
    const { user } = renderApp({
      path: '/worktest',
      modules: [documentsModule, cardsModule],
    })
    const card = await screen.findByTestId('calendar-settings')
    await user.click(await within(card).findByTestId('calendar-day-4'))
    await user.click(within(card).getByTestId('calendar-day-2'))
    const km = within(card).getByTestId('calendar-distance')
    await user.type(km, '11 km')
    expect(within(card).getByRole('alert')).toHaveTextContent('Введите расстояние числом')
    expect(within(card).getByTestId('calendar-save')).toBeDisabled()
    await user.clear(km)
    await user.type(km, '11,5')
    const address = within(card).getByTestId('calendar-office-address')
    // A city alone would match every event in it.
    await user.type(address, 'Musterstadt')
    expect(within(card).getByRole('alert')).toHaveTextContent('Укажите улицу и номер дома')
    expect(within(card).getByTestId('calendar-save')).toBeDisabled()
    await user.clear(address)
    await user.type(address, ' Musterstraße 1 ')
    await user.click(within(card).getByTestId('calendar-no-other-workplace'))
    await user.click(within(card).getByTestId('calendar-save'))
    await waitFor(() =>
      expect(bodies).toEqual([
        {
          office_days: [2, 4],
          commute_km: '11,5',
          enabled: true,
          office_address: 'Musterstraße 1',
          no_other_workplace: true,
        },
      ]),
    )
    expect(await within(card).findByTestId('calendar-status')).toHaveTextContent(
      'появится с первой подтверждённой записью',
    )
    expect(within(card).getByTestId('calendar-day-2')).toHaveAttribute('aria-pressed', 'true')
    expect(within(card).getByTestId('calendar-distance')).toHaveValue('11.5')
  })
})
