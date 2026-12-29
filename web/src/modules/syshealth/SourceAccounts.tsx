import type { Timestamp } from '@bufbuild/protobuf/wkt'
import { useQuery } from '@connectrpc/connect-query'
import type { ReactNode } from 'react'
import { CalendarService } from '../../gen/lifeholder/calendar/v1/calendar_pb.ts'
import { DriveService } from '../../gen/lifeholder/drive/v1/drive_pb.ts'
import { BankService } from '../../gen/lifeholder/finance/v1/bank_pb.ts'
import { InvestService } from '../../gen/lifeholder/invest/v1/invest_pb.ts'
import { MailService } from '../../gen/lifeholder/mail/v1/mail_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { importErrorText } from '../invest/ImportView.tsx'
import { messages as investMessages } from '../invest/i18n.ts'
import { visibleBankConnections } from '../money/financeApi.ts'
import { ConnectionIssue } from './ConnectionIssue.tsx'
import { messages } from './i18n.ts'
import { ago, type SourceName, tsDate } from './queries.ts'
import s from './syshealth.module.css'

// One row per connection of a source in its drawer: the caller's Google account, Drive folder,
// calendar, bank logins and IBKR connections, each with its last sync and its problem line. The
// rows come from the modules' own services (the queries the Settings cards make, so one cache):
// the overview counts per kind of job, not per login.
export function SourceAccounts({ source, now }: { source: SourceName; now: Date }) {
  switch (source) {
    case 'gmail':
      return <GoogleRows now={now} />
    case 'drive':
      return <DriveRows now={now} />
    case 'calendar':
      return <CalendarRows now={now} />
    case 'bank':
      return <BankRows now={now} />
    case 'ibkr':
      return <IbkrRows now={now} />
    default:
      return null
  }
}

type Row = {
  id: string
  label: string
  at?: Timestamp | undefined
  error?: string | undefined
  // An error its module put in words already (IBKR's codes).
  text?: string | undefined
}

function Rows({ rows, pending, now }: { rows: Row[]; pending: boolean; now: Date }) {
  const t = useT(messages)
  const { locale } = useLocale()
  let body: ReactNode
  if (pending) body = <p className={s.muted}>{t('conn.loading')}</p>
  else if (rows.length === 0) body = <p className={s.muted}>{t('conn.none')}</p>
  else
    body = (
      <ul className={s.kinds}>
        {rows.map((r) => {
          const at = tsDate(r.at)
          return (
            <li key={r.id} data-testid="syshealth-connection">
              <span>{r.label}</span>
              {at && (
                <span className={s.muted}>
                  {' · '}
                  {t('conn.synced', { when: ago(at, now, locale) })}
                </span>
              )}
              <ConnectionIssue error={r.error} text={r.text} synced={!!at || !!r.text} />
            </li>
          )
        })}
      </ul>
    )
  return (
    <section className={s.section}>
      <h3 className={s.sectionTitle}>{t('drawer.connections')}</h3>
      {body}
    </section>
  )
}

function GoogleRows({ now }: { now: Date }) {
  const q = useQuery(MailService.method.getGoogleAccount, {}, { select: (r) => r.account })
  const a = q.data
  const rows: Row[] =
    a?.linked && a.email
      ? [{ id: a.email, label: a.email, at: a.lastSyncAt, error: a.lastError }]
      : []
  return <Rows rows={rows} pending={q.isPending} now={now} />
}

function DriveRows({ now }: { now: Date }) {
  const q = useQuery(DriveService.method.getDriveSettings, {}, { select: (r) => r.settings })
  const d = q.data
  const rows: Row[] = d?.configured
    ? [{ id: 'drive', label: d.folderName || 'Drive', at: d.lastSyncAt, error: d.lastError }]
    : []
  return <Rows rows={rows} pending={q.isPending} now={now} />
}

function CalendarRows({ now }: { now: Date }) {
  const q = useQuery(CalendarService.method.getCalendarSettings, {}, { select: (r) => r.settings })
  const c = q.data
  const rows: Row[] = c?.configured
    ? [{ id: 'calendar', label: 'Google Calendar', at: c.lastSyncAt, error: c.lastError }]
    : []
  return <Rows rows={rows} pending={q.isPending} now={now} />
}

function BankRows({ now }: { now: Date }) {
  const q = useQuery(BankService.method.getBankStatus, {})
  const rows: Row[] = visibleBankConnections(q.data?.connections ?? []).map((c) => ({
    id: c.id,
    label: c.accounts.length > 0 ? `${c.bankName} · ${c.accounts.join(' · ')}` : c.bankName,
    at: c.lastSyncedAt,
  }))
  return <Rows rows={rows} pending={q.isPending} now={now} />
}

function IbkrRows({ now }: { now: Date }) {
  const ti = useT(investMessages)
  const q = useQuery(InvestService.method.getIbkrConnections, {})
  const rows: Row[] = (q.data?.connections ?? []).map((c) => {
    const refs = c.accounts.map((a) => a.accountRef).join(', ')
    return {
      id: c.id,
      label: c.label || (refs ? `IBKR ${refs}` : `IBKR · Query ${c.queryId}`),
      at: c.lastSyncAt,
      text: c.errorCode ? importErrorText(ti, c.errorCode) : undefined,
    }
  })
  return <Rows rows={rows} pending={q.isPending} now={now} />
}
