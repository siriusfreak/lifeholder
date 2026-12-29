import './WorkdayImports.css'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { createClient } from '@connectrpc/connect'
import { useMutation, useQuery, useTransport } from '@connectrpc/connect-query'
import { useQueryClient, useMutation as useTaskMutation } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { svcKey } from '../../api/rpcKeys.ts'
import type {
  ImportHiBobCurlResponse as HiBobCurlImport,
  ImportHiBobFileResponse as HiBobImport,
} from '../../gen/lifeholder/calendar/v1/calendar_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import {
  CalendarService,
  dayKindName,
  evidenceSourceName,
  feedStatusName,
  uploadTimeOffFile,
  type WorkdaySources,
} from './work.ts'
import { workMessages } from './workI18n.ts'
import type { WorkT } from './workParts.tsx'

// §9.73: «Import from HiBob» (the time-off calendar link, sealed on the server and never shown
// again, a «My time off» export, or — where the server has a time-off session import
// (sources.sessionSync) — a pasted «Copy as cURL» of the person's signed-in HR system session, read
// once on the server and never kept: the textarea empties as soon as it is sent) and the days
// imported from HiBob and the person's own mail.
export function WorkdayImports() {
  const t = useT(workMessages)
  const transport = useTransport()
  const queryClient = useQueryClient()
  const errorText = useDescribeError(workMessages)
  const id = useId()
  const [url, setUrl] = useState('')
  const [file, setFile] = useState<File | null>(null)
  const [result, setResult] = useState<HiBobImport | null>(null)
  const [open, setOpen] = useState(false)
  const [curl, setCurl] = useState('')
  const [curlBusy, setCurlBusy] = useState(false)
  const [curlResult, setCurlResult] = useState<HiBobCurlImport | null>(null)
  const [curlError, setCurlError] = useState<unknown>(null)
  const sources = useQuery(
    CalendarService.method.getWorkdaySources,
    {},
    {
      enabled: open,
      select: (r) => r.sources,
    },
  )
  const invalidate = () => queryClient.invalidateQueries({ queryKey: svcKey(CalendarService) })
  const setFeed = useMutation(CalendarService.method.setHiBobFeed)
  const removeFeed = useMutation(CalendarService.method.removeHiBobFeed)
  // A link sets the feed, none removes it.
  const feed = useTaskMutation({
    mutationFn: async (v: string | null) => {
      if (v === null) await removeFeed.mutateAsync({})
      else await setFeed.mutateAsync({ url: v })
    },
    onSuccess: () => setUrl(''),
    onSettled: invalidate,
  })
  const importFile = useMutation(CalendarService.method.importHiBobFile)
  // The file goes up over plain HTTP, then the import names it (ARCH-V2 §2.5).
  const upload = useTaskMutation({
    mutationFn: async (f: File) =>
      importFile.mutateAsync({ uploadToken: (await uploadTimeOffFile(f)).token }),
    onSuccess: (r) => setResult(r),
    onSettled: invalidate,
  })
  const refresh = useMutation(CalendarService.method.refreshWorkdaySources, {
    onSettled: invalidate,
  })
  // Not a react-query mutation: its cache would keep the pasted cookies as the mutation's variables.
  const syncCurl = async () => {
    const text = curl.trim()
    setCurl('')
    setCurlBusy(true)
    setCurlResult(null)
    setCurlError(null)
    try {
      setCurlResult(await createClient(CalendarService, transport).importHiBobCurl({ curl: text }))
    } catch (e) {
      setCurlError(e)
    } finally {
      setCurlBusy(false)
      void invalidate()
    }
  }
  const s = sources.data
  const error = feed.error ?? upload.error ?? refresh.error ?? sources.error ?? curlError
  return (
    <details onToggle={(e) => setOpen(e.currentTarget.open)} data-testid="workday-imports">
      <summary className="small">{t('work.imports.title')}</summary>
      <p className="muted xsmall">{t('work.imports.hint')}</p>
      {error ? (
        <div className="notice error" role="alert">
          {errorText(error)}
        </div>
      ) : null}
      {s && <FeedState t={t} s={s} />}
      <form
        className="row wdi-form"
        onSubmit={(e) => {
          e.preventDefault()
          if (url.trim()) feed.mutate(url.trim())
        }}
      >
        <label className="field wdi-field" htmlFor={`${id}-url`}>
          {t('work.imports.feed')}
          <input
            id={`${id}-url`}
            className="fld"
            type="url"
            autoComplete="off"
            value={url}
            data-testid="hibob-feed-url"
            onChange={(e) => setUrl(e.target.value)}
          />
        </label>
        <button
          type="submit"
          className="btn"
          disabled={!url.trim() || feed.isPending}
          data-testid="hibob-feed-save"
        >
          {t('work.imports.feedSave')}
        </button>
        {s?.feedConfigured && (
          <button
            type="button"
            className="btn ghost"
            disabled={feed.isPending}
            data-testid="hibob-feed-remove"
            onClick={() => feed.mutate(null)}
          >
            {t('work.imports.feedRemove')}
          </button>
        )}
      </form>
      <form
        className="row wdi-form"
        onSubmit={(e) => {
          e.preventDefault()
          if (file) upload.mutate(file)
        }}
      >
        <label className="field wdi-field" htmlFor={`${id}-file`}>
          {t('work.imports.file')}
          <input
            id={`${id}-file`}
            className="fld"
            type="file"
            accept=".csv,.xlsx,text/csv,application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
            data-testid="hibob-file"
            onChange={(e) => setFile(e.target.files?.[0] ?? null)}
          />
        </label>
        <button
          type="submit"
          className="btn"
          disabled={!file || upload.isPending}
          data-testid="hibob-file-upload"
        >
          {t('work.imports.upload')}
        </button>
        <button
          type="button"
          className="btn ghost"
          disabled={refresh.isPending}
          onClick={() => refresh.mutate({})}
        >
          {t('work.imports.refresh')}
        </button>
      </form>
      {s?.sessionSync && (
        <form
          className="wdi-result"
          onSubmit={(e) => {
            e.preventDefault()
            if (curl.trim()) void syncCurl()
          }}
        >
          <label className="field" htmlFor={`${id}-curl`}>
            {t('work.imports.curl')}
            <textarea
              id={`${id}-curl`}
              className="fld"
              rows={4}
              autoComplete="off"
              spellCheck={false}
              value={curl}
              data-testid="hibob-curl"
              onChange={(e) => setCurl(e.target.value)}
            />
          </label>
          <p className="muted xsmall">{t('work.imports.curlHint')}</p>
          <button
            type="submit"
            className="btn"
            disabled={!curl.trim() || curlBusy}
            data-testid="hibob-curl-sync"
          >
            {t('work.imports.curlSync')}
          </button>
        </form>
      )}
      {curlResult && (
        <p className="small" role="status" data-testid="hibob-curl-result">
          {t('work.imports.curlDone', {
            pages: curlResult.pages,
            requests: curlResult.requests,
            imported: curlResult.imported,
            removed: curlResult.removed,
            skipped: curlResult.skipped,
            years: curlResult.years.length
              ? curlResult.years.join(', ')
              : t('work.imports.curlNone'),
          })}
        </p>
      )}
      {result && (
        <p className="small" role="status" data-testid="hibob-file-result">
          {t('work.imports.uploaded', {
            rows: result.rows,
            imported: result.imported,
            skipped: result.skipped,
            removed: result.removed,
          })}
        </p>
      )}
      {s && <EvidenceList t={t} s={s} />}
    </details>
  )
}

function FeedState({ t, s }: { t: WorkT; s: WorkdaySources }) {
  const { fmt } = useLocale()
  const feedStatus = feedStatusName(s.feedStatus)
  const status =
    feedStatus === 'ok'
      ? t('work.imports.feedStatus.ok', {
          date: s.feedFetchedAt ? fmt.date(timestampDate(s.feedFetchedAt)) : '',
        })
      : feedStatus === 'error'
        ? t('work.imports.feedStatus.error', { reason: s.feedError ?? '' })
        : t(`work.imports.feedStatus.${feedStatus}`)
  return (
    <p className="small" data-testid="hibob-feed-state">
      {s.feedConfigured ? `${t('work.imports.feedSet', { host: s.feedHost })} · ` : ''}
      {status}
    </p>
  )
}

function EvidenceList({ t, s }: { t: WorkT; s: WorkdaySources }) {
  const { fmt } = useLocale()
  if (s.evidence.length === 0) {
    return <p className="muted small">{t('work.imports.empty')}</p>
  }
  return (
    <div className="tblwrap">
      <table className="table" data-testid="workday-evidence">
        <caption className="small">{t('work.imports.list', { count: s.evidence.length })}</caption>
        <tbody>
          {s.evidence.map((e) => (
            <tr
              key={e.id}
              data-testid="workday-evidence-row"
              data-source={evidenceSourceName(e.source, e.sourceKey)}
            >
              <td className="num">
                {fmt.date(`${e.from}T12:00:00`)}
                {e.to !== e.from ? ` – ${fmt.date(`${e.to}T12:00:00`)}` : ''}
              </td>
              <td>
                {t(`work.kind.${dayKindName(e.kind)}`)}
                {e.halfDay ? ` · ${t('work.imports.halfDay')}` : ''}
              </td>
              <td className="muted small">
                {t(`work.source.${evidenceSourceName(e.source, e.sourceKey)}`)}
                {e.label ? ` · ${e.label}` : ''}
                {e.location ? ` · ${e.location}` : ''}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}
