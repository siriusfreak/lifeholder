import './ImportView.css'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useQuery } from '@connectrpc/connect-query'
import { useMutation } from '@tanstack/react-query'
import { type DragEvent, useId, useRef, useState } from 'react'
import { listScope } from '../../api/listScope.ts'
import { useRpcClient } from '../../api/rpcClient.ts'
import { errorDetail } from '../../api/rpcErrors.ts'
import { useScope } from '../../app/scope.tsx'
import { AppError } from '../../gen/lifeholder/common/v1/errors_pb.ts'
import {
  Broker,
  type Import,
  ImportFormat,
  type UpcomingVests,
} from '../../gen/lifeholder/invest/v1/invest_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Icon } from '../../ui/icons.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import { BrokerPreviewFlow, BrokerPreviewToggle, useBrokerPreviewToggle } from './BrokerPreview.tsx'
import { EquatePlusFlow, eqpMessages, PlanResult, sniffCsv } from './EquatePlusFlow.tsx'
import { messages } from './i18n.ts'
import {
  forgetUpload,
  type ImportStatusName,
  InvestService,
  importStatusName,
  isPdf,
  isXlsx,
  sourceName,
  useInvalidateInvest,
  withUpload,
} from './queries.ts'

type Key = MessageKey<typeof messages>
type T = TFunction<Key>

export const ACCEPT =
  '.csv,.pdf,.xlsx,text/csv,application/pdf,application/vnd.openxmlformats-officedocument.spreadsheetml.sheet'

const STATUS_CHIP: Record<ImportStatusName, string> = {
  queued: 'gray',
  running: 'amber',
  done: 'teal',
  failed: 'red',
}

// Upload of broker files: the file goes up, then CommitImport books it — a TR CSV and an EquatePlus
// «Completed transactions» XLSX at once, a PDF queued for extraction.
export function useBrokerUpload() {
  const client = useRpcClient(InvestService)
  const invalidate = useInvalidateInvest()
  return useMutation({
    mutationFn: async ({ file, accountId }: { file: File; accountId?: string | undefined }) => {
      const format = isPdf(file)
        ? ImportFormat.BROKER_PDF
        : isXlsx(file)
          ? ImportFormat.EQUATEPLUS_CSV
          : ImportFormat.TRADE_REPUBLIC_CSV
      const res = await withUpload(file, (uploadId) =>
        client.commitImport({ uploadId, format, options: accountId ? { accountId } : {} }),
      )
      forgetUpload(file)
      if (!res.import) throw new Error('no import')
      return res.import
    },
    onSettled: () => invalidate(),
  })
}

export function importErrorText(t: T, code: string | null | undefined): string {
  switch (code) {
    case 'token_invalid':
    case 'token_unreadable':
    case 'query_invalid':
    case 'statement_pending':
    case 'base_currency_not_eur':
    case 'fx_rate_missing':
    case 'bad_file':
    case 'extraction_failed':
    case 'ibkr_unavailable':
    case 'statement_unavailable':
    case 'document_missing':
    case 'interrupted':
    case 'stalled':
      return t(`importError.${code}`)
    case null:
    case undefined:
    case '':
      return ''
  }
  return t('importError.other', { code })
}

// useImportErrorText is the import's error sentence: «этот вестинг уже учтён из файла …» names the
// file the server reports (problem errors[0]).
export function useImportErrorText(): (err: unknown) => string {
  const errorText = useDescribeError(messages)
  const te = useT(eqpMessages)
  return (err: unknown) => {
    const e = errorDetail(err)
    if (e?.code === AppError.VEST_ALREADY_BOOKED) {
      const file = e.params.file
      if (file) return te('eqp.error.booked', { file })
    }
    return errorText(err)
  }
}

// View "Импорт": a drop zone and the latest runs.
export function ImportView() {
  const t = useT(messages)
  const client = useRpcClient(InvestService)
  const invalidate = useInvalidateInvest()
  const { scope } = useScope()
  const { fmt } = useLocale()
  const errorText = useImportErrorText()
  const accounts = useQuery(InvestService.method.listBrokerAccounts, {
    scope: listScope.mine,
  })
  const imports = useQuery(InvestService.method.listImports, { scope: listScope[scope] })
  const upload = useBrokerUpload()
  // The plan's unvested schedule replaces the stored one at once (§9.75).
  const upcoming = useMutation({
    mutationFn: async (file: File) => {
      const res = await withUpload(file, (uploadId) => client.importUpcomingVests({ uploadId }))
      forgetUpload(file)
      if (!res.schedule) throw new Error('no schedule')
      return res.schedule
    },
    onSettled: () => invalidate(),
  })
  const [accountId, setAccountId] = useState('')
  const fileTargets = (accounts.data?.items ?? []).filter((a) => a.broker !== Broker.IBKR)
  // A TR CSV is previewed before it is imported (§9.66); PDFs are queued for extraction as before
  // (an EquatePlus confirmation of transfer is booked at once). An EquatePlus «Allocations» CSV is
  // always previewed: its day is checked by the owner (§9.75); the «Completed transactions» XLSX
  // is booked at once, the «Upcoming asset availability» CSV replaces the vest schedule.
  const [previewFirst, setPreviewFirst] = useBrokerPreviewToggle()
  const [queue, setQueue] = useState<{ file: File; eqp: boolean }[]>([])
  const [previewed, setPreviewed] = useState<{ im?: Import; err?: unknown } | null>(null)
  const nextInQueue = () => {
    setQueue((q) => q.slice(1))
    void invalidate()
  }

  return (
    <>
      <DropZone
        t={t}
        accountId={accountId}
        accounts={fileTargets.map((a) => ({ id: a.id, label: a.label }))}
        onAccount={setAccountId}
        busy={upload.isPending}
        onFiles={(files) => {
          for (const file of Array.from(files)) {
            if (isPdf(file) || isXlsx(file)) {
              upload.mutate({ file, accountId: accountId || undefined })
              continue
            }
            void sniffCsv(file).then((kind) => {
              const eqp = kind === 'allocations'
              if (kind === 'upcoming') upcoming.mutate(file)
              else if (eqp || previewFirst) setQueue((q) => [...q, { file, eqp }])
              else upload.mutate({ file, accountId: accountId || undefined })
            })
          }
        }}
      />
      <BrokerPreviewToggle on={previewFirst} onChange={setPreviewFirst} />
      {queue[0]?.eqp && (
        <EquatePlusFlow
          key={`${queue[0].file.name}-${queue.length}`}
          file={queue[0].file}
          onDone={(im) => {
            if (im) setPreviewed({ im })
            nextInQueue()
          }}
          onError={(err) => {
            setPreviewed({ err })
            nextInQueue()
          }}
        />
      )}
      {queue[0] && !queue[0].eqp && (
        <BrokerPreviewFlow
          key={`${queue[0].file.name}-${queue.length}`}
          file={queue[0].file}
          accountId={accountId || undefined}
          onDone={(im) => {
            if (im) setPreviewed({ im })
            nextInQueue()
          }}
          onError={(err) => {
            setPreviewed({ err })
            nextInQueue()
          }}
        />
      )}
      {previewed?.err !== undefined && (
        <div className="notice error" role="alert" data-testid="import-upload-error">
          {t('import.failed', { reason: errorText(previewed.err) })}
        </div>
      )}
      {previewed?.im && (
        <div className="notice" role="status" data-testid="import-upload-done">
          {t('import.done', { added: previewed.im.added, duplicates: previewed.im.duplicates })}
          {previewed.im.plan && (
            <>
              {' '}
              <PlanResult plan={previewed.im.plan} />
            </>
          )}
        </div>
      )}
      {upcoming.isError && (
        <div className="notice error" role="alert" data-testid="upcoming-upload-error">
          {t('import.failed', { reason: errorText(upcoming.error) })}
        </div>
      )}
      {upcoming.isSuccess && <UpcomingDone u={upcoming.data} />}
      {upload.isError && (
        <div className="notice error" role="alert" data-testid="import-upload-error">
          {t('import.failed', { reason: errorText(upload.error) })}
        </div>
      )}
      {upload.isSuccess && (
        <div className="notice" role="status" data-testid="import-upload-done">
          {importStatusName(upload.data.status) === 'done'
            ? t('import.done', { added: upload.data.added, duplicates: upload.data.duplicates })
            : t('import.queued')}
          {upload.data.plan && (
            <>
              {' '}
              <PlanResult plan={upload.data.plan} />
            </>
          )}
        </div>
      )}
      <section className="card" aria-labelledby="imports-title" data-testid="imports-card">
        <h2 id="imports-title">{t('import.history')}</h2>
        {imports.isPending ? (
          <p className="muted small" role="status">
            {t('import.loading')}
          </p>
        ) : imports.isError ? (
          <div className="notice error" role="alert">
            <span className="iiv-banner-text">
              {t('import.error', { reason: errorText(imports.error) })}
            </span>
            <button type="button" className="btn" onClick={() => void imports.refetch()}>
              {t('retry')}
            </button>
          </div>
        ) : imports.data.items.length === 0 ? (
          <p className="muted small" data-testid="imports-empty">
            {t('import.empty')}
          </p>
        ) : (
          <ul className="uploads" data-testid="imports-list">
            {imports.data.items.map((im) => (
              <li
                className="row"
                key={im.id}
                data-testid="import-row"
                data-status={importStatusName(im.status)}
              >
                <span className="grow">
                  {t(`source.${sourceName(im.source)}`)}
                  {im.filename && <span className="muted"> · {im.filename}</span>}
                  <span className="muted xsmall iiv-hint">
                    {im.createdAt ? fmt.dateTime(timestampDate(im.createdAt)) : ''}
                    {importStatusName(im.status) === 'done' &&
                      ` · ${t('import.counts', { added: im.added, duplicates: im.duplicates, skipped: im.skipped })}`}
                    {importStatusName(im.status) === 'failed' &&
                      ` · ${importErrorText(t, im.errorCode)}`}
                  </span>
                </span>
                <span className={`chip ${STATUS_CHIP[importStatusName(im.status)]}`}>
                  {t(`importStatus.${importStatusName(im.status)}`)}
                </span>
              </li>
            ))}
          </ul>
        )}
      </section>
    </>
  )
}

function UpcomingDone({ u }: { u: UpcomingVests }) {
  const t = useT(messages)
  return (
    <div className="notice" role="status" data-testid="upcoming-upload-done">
      {t('upcoming.imported', { n: u.items.length })}
    </div>
  )
}

function DropZone({
  t,
  accountId,
  accounts,
  onAccount,
  busy,
  onFiles,
}: {
  t: T
  accountId: string
  accounts: { id: string; label: string }[]
  onAccount: (id: string) => void
  busy: boolean
  onFiles: (files: FileList) => void
}) {
  const inputRef = useRef<HTMLInputElement>(null)
  const [over, setOver] = useState(false)
  const inputId = useId()
  const onDrop = (e: DragEvent<HTMLElement>) => {
    e.preventDefault()
    setOver(false)
    if (e.dataTransfer.files.length > 0) onFiles(e.dataTransfer.files)
  }
  return (
    <section
      className={`drop inv-drop${over ? ' over' : ''}`}
      data-testid="invest-drop"
      aria-labelledby={`${inputId}-title`}
      onDragOver={(e) => {
        e.preventDefault()
        setOver(true)
      }}
      onDragLeave={() => setOver(false)}
      onDrop={onDrop}
    >
      <Icon name="upload" size={22} />
      <div className="text">
        <b id={`${inputId}-title`}>{t('import.title')}</b>
        <div className="muted small">{t('import.hint')}</div>
      </div>
      <div className="inv-drop-account" data-testid="import-account">
        <Select<string>
          label={t('import.account')}
          options={[
            { id: '', label: t('import.accountDefault') },
            ...accounts.map((a) => ({ id: a.id, label: a.label })),
          ]}
          value={accountId}
          onChange={(v) => onAccount(v ?? '')}
        />
      </div>
      <input
        ref={inputRef}
        id={inputId}
        type="file"
        multiple
        accept={ACCEPT}
        className="visually-hidden"
        tabIndex={-1}
        aria-label={t('import.input')}
        data-testid="import-input"
        onChange={(e) => {
          if (e.target.files && e.target.files.length > 0) onFiles(e.target.files)
          e.target.value = ''
        }}
      />
      <button
        type="button"
        className="btn pri"
        disabled={busy}
        data-testid="import-choose"
        onClick={() => inputRef.current?.click()}
      >
        {busy ? t('import.uploading') : t('import.choose')}
      </button>
    </section>
  )
}
