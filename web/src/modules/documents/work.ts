import { postForm } from '../../api/plainHttp.ts'
import { enumName } from '../../api/restShape.ts'
import {
  type Connection as CalendarConnection,
  CalendarService,
  type CalendarSettings,
  type Day,
  DayKind,
  DayKindSchema,
  DaySource,
  DaySourceSchema,
  EvidenceOriginSchema,
  EvidenceSourceSchema,
  FeedStatusSchema,
  type WorkdayEvidence,
  type WorkdaySources,
  type WorkdaySummary,
} from '../../gen/lifeholder/calendar/v1/calendar_pb.ts'
import {
  Connection,
  ConnectionSchema,
  type DriveImport,
  DriveImportSkipReasonSchema,
  DriveImportStatus,
  DriveService,
  type DriveSettings,
} from '../../gen/lifeholder/drive/v1/drive_pb.ts'

// The scanner's Drive folder (lifeholder.drive.v1) and the calendar's workdays
// (lifeholder.calendar.v1) of «Система → Настройки» and «Доходы»: the services and the short names
// the messages are keyed by (conn.connected, sync.folder_not_found, day.home_office). The HiBob
// export goes up over plain HTTP to the generic upload endpoint and is imported by its token
// (ARCH-V2 §2.5, ADR 0001 §9).

export type {
  CalendarSettings,
  Day,
  DriveImport,
  DriveSettings,
  WorkdayEvidence,
  WorkdaySources,
  WorkdaySummary,
}
export { CalendarService, DayKind, DaySource, DriveImportStatus, DriveService }

export type ConnectionName = 'connected' | 'not_connected' | 'needs_reauth'

// Drive and calendar number their Connection alike.
export const connectionName = (c: Connection | CalendarConnection) =>
  (enumName(ConnectionSchema, c) || 'not_connected') as ConnectionName
export const isConnected = (c: Connection | CalendarConnection) =>
  (c as number) === Connection.CONNECTED
export const skipReasonName = (r: number | undefined) =>
  enumName(DriveImportSkipReasonSchema, r) as 'too_large' | 'unsupported_type' | 'rejected' | ''

export type DayKindName =
  | 'office'
  | 'home_office'
  | 'business_trip'
  | 'vacation'
  | 'sick'
  | 'holiday'
  | 'weekend'
  | 'off'
export const dayKindName = (k: DayKind) => (enumName(DayKindSchema, k) || 'off') as DayKindName
// A time-off source of a plugin has no enum value: its key (source_key) names it, and the generic
// timeoff plugin's has a label of its own.
const pluginSource = (key: string | undefined) => (key === 'timeoff' ? 'timeoff' : undefined)
export const daySourceName = (s: DaySource, key?: string) =>
  (enumName(DaySourceSchema, s) || pluginSource(key) || 'default') as
    | 'user'
    | 'calendar'
    | 'rule'
    | 'default'
    | 'mail'
    | 'hibob'
    | 'timeoff'
export const evidenceSourceName = (s: number, key?: string) =>
  (enumName(EvidenceSourceSchema, s) || pluginSource(key) || 'mail') as 'mail' | 'hibob' | 'timeoff'
export const evidenceOriginName = (s: number) =>
  (enumName(EvidenceOriginSchema, s) || 'mail') as 'mail' | 'ics' | 'file'
export const feedStatusName = (s: number) =>
  (enumName(FeedStatusSchema, s) || 'none') as 'none' | 'pending' | 'ok' | 'error'

// ISO weekdays as the API sends them (1 = Monday ... 7 = Sunday).
export const WEEKDAYS = [1, 2, 3, 4, 5, 6, 7] as const

// Month "YYYY-MM" of a date in local time.
export function monthOf(d: Date): string {
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}`
}

// uploadTimeOffFile sends a time-off export (HiBob's «My time off») to the generic upload endpoint
// (POST /api/uploads, ADR 0001 §9); ImportHiBobFile then names it by the token answered.
export async function uploadTimeOffFile(file: File): Promise<{ token: string }> {
  const form = new FormData()
  form.append('file', file, file.name)
  return postForm<{ token: string }>('/uploads', form)
}
