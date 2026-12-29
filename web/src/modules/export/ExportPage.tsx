import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useMemo } from 'react'
import { param, useUrlState } from '../../app/useUrlState.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Icon } from '../../ui/icons.tsx'
import { Button, ButtonLink } from '../../ui/kit/Button.tsx'
import { StatusChip, type StatusTone } from '../../ui/kit/Chip.tsx'
import { question, useConfirm } from '../../ui/kit/Dialog.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordDrawer } from '../../ui/kit/RecordDrawer.tsx'
import { type RecordColumn, RecordList } from '../../ui/kit/RecordTracker.tsx'
import { DataHeader } from './DataHeader.tsx'
import { ExportForm } from './ExportForm.tsx'
import s from './export.module.css'
import { messages } from './i18n.ts'
import {
  downloadUrl,
  ExportService,
  isActive,
  Preset,
  type Run,
  Status,
  statusName,
  tsIso,
  useInvalidateExport,
} from './queries.ts'

type T = TFunction<MessageKey<typeof messages>>
type Fmt = ReturnType<typeof useLocale>['fmt']

const schema = {
  run: param.string({ max: 64 }),
  add: param.optionalOneOf(['export'] as const),
}

const TONES: Record<Status, StatusTone> = {
  [Status.UNSPECIFIED]: 'neutral',
  [Status.QUEUED]: 'info',
  [Status.RUNNING]: 'info',
  [Status.DONE]: 'ok',
  [Status.FAILED]: 'danger',
  [Status.EXPIRED]: 'neutral',
}

// «Система → Экспорт и хранение → Экспорт архива» (§9.61) on lifeholder.export.v1: «Новый экспорт»
// opens the form, the caller's own runs are listed with their state, size and dates, a run opens in
// a drawer with its details. The ZIP itself is a plain link to the HTTP download (ARCH-V2 §2.5).
// The server answers with this member's runs only; the spouse's archives never reach the page.
export function ExportPage() {
  const t = useT(messages)
  const { fmt } = useLocale()
  const [p, set] = useUrlState(schema)
  const q = useQuery(
    ExportService.method.getExportOverview,
    {},
    // While an archive is being built, look again every few seconds (the event also refreshes it).
    { refetchInterval: (query) => (query.state.data?.runs.some(isActive) ? 3000 : false) },
  )
  const del = useMutation(ExportService.method.deleteExportRun)
  const invalidate = useInvalidateExport()
  const { confirm, dialog } = useConfirm()
  const o = q.data
  const runs = o?.runs ?? []
  const busy = runs.some(isActive)
  const open = p.run ? runs.find((r) => r.id === p.run) : undefined
  const ids = runs.map((r) => r.id)
  const at = open ? ids.indexOf(open.id) : -1

  const remove = (r: Run) =>
    void confirm({
      ...question(t('run.deleteConfirm')),
      confirmLabel: t('run.yes'),
      tone: 'danger',
      onConfirm: async () => {
        await del.mutateAsync({ id: r.id })
        if (p.run === r.id) set({ run: '' })
        await invalidate()
      },
    })

  const columns = useMemo(() => runColumns(t, fmt), [t, fmt])
  const status = q.isPending ? (
    <Skeleton rows={3} label={t('loading')} />
  ) : q.isError ? (
    <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  ) : runs.length === 0 ? (
    <p className={s.empty}>{t('runs.empty')}</p>
  ) : undefined

  return (
    <div className={s.page} data-testid="export-page">
      <DataHeader title={t('page.title')} lead={t('page.lead')}>
        <Button
          variant="pri"
          isDisabled={!o || busy}
          onPress={() => set({ add: 'export' })}
          data-testid="export-new"
        >
          <Icon name="plus" size={16} />
          {t('act.new')}
        </Button>
      </DataHeader>
      {busy && (
        <p className={s.note} role="status">
          {t('new.busy')}
        </p>
      )}
      <RecordList<Run>
        label={t('runs.title')}
        testId="export-runs"
        rowTestId="export-run"
        rows={runs}
        rowKey={(r) => r.id}
        titleLabel={t('runs.title')}
        title={(r) => runTitle(t, r)}
        sub={(r) => runSub(t, r)}
        rowName={(r) => runTitle(t, r)}
        columns={columns}
        openId={open?.id ?? null}
        onOpen={(id) => set({ run: id })}
        decisions={(r) =>
          r.status === Status.RUNNING
            ? undefined
            : [{ label: t('run.delete'), onPress: () => remove(r), testId: 'export-delete' }]
        }
        menu={(r) => (r.status === Status.DONE ? <DownloadLink t={t} r={r} size="sm" /> : null)}
        status={status}
        foot={o ? t('runs.expiry', { days: o.expiryDays }) : undefined}
      />
      <RecordDrawer
        open={open !== undefined}
        onClose={() => set({ run: '' })}
        kind={t('run.kind')}
        icon="folder"
        testId="export-drawer"
        {...(open
          ? {
              title: runTitle(t, open),
              meta: <RunMeta t={t} r={open} />,
              ...(open.status === Status.FAILED
                ? { notice: <p className={s.fail}>{failureText(t, open.errorClass)}</p> }
                : {}),
              tabs: [
                {
                  id: 'details',
                  label: t('run.details'),
                  render: () => <RunDetails t={t} fmt={fmt} r={open} />,
                },
              ],
              footer: (
                <div className={s.drawerFoot}>
                  {open.status !== Status.RUNNING && (
                    <Button variant="danger-soft" onPress={() => remove(open)}>
                      {t('run.delete')}
                    </Button>
                  )}
                  {open.status === Status.DONE && <DownloadLink t={t} r={open} />}
                </div>
              ),
              nav: {
                onPrev: at > 0 ? () => set({ run: ids[at - 1] ?? '' }) : undefined,
                onNext: at < ids.length - 1 ? () => set({ run: ids[at + 1] ?? '' }) : undefined,
                index: at,
                total: ids.length,
              },
            }
          : {})}
      />
      {o && (
        <ExportForm
          open={p.add === 'export'}
          overview={o}
          errors={messages}
          onClose={() => set({ add: undefined })}
        />
      )}
      {dialog}
    </div>
  )
}

// The archive is a plain HTTP download: the browser streams the ZIP straight to disk.
function DownloadLink({ t, r, size = 'md' }: { t: T; r: Run; size?: 'sm' | 'md' }) {
  return (
    <ButtonLink
      variant="pri"
      size={size}
      href={downloadUrl(r.id)}
      download
      data-testid="export-download"
    >
      {t('run.download')}
    </ButtonLink>
  )
}

function runTitle(t: T, r: Run): string {
  return r.preset === Preset.TAX_ADVISOR && r.taxYear
    ? t('run.tax', { year: r.taxYear })
    : t('run.full')
}

function langName(r: Run): string {
  return ['', 'DE', 'EN', 'RU'][r.lang] ?? ''
}

function tags(t: T, r: Run): string {
  return [
    r.includeHousehold ? t('run.scope.household') : t('run.scope.own'),
    r.includeMail ? t('run.mail') : '',
    langName(r),
  ]
    .filter(Boolean)
    .join(' · ')
}

function runSub(t: T, r: Run) {
  if (r.status === Status.FAILED) {
    return (
      <span className={s.failLine} data-testid="export-run-failure">
        {failureText(t, r.errorClass)}
      </span>
    )
  }
  return tags(t, r)
}

function failureText(t: T, code: string | undefined): string {
  switch (code) {
    case 'timeout':
      return t('run.error.timeout')
    case 'interrupted':
      return t('run.error.interrupted')
    case 'storage':
      return t('run.error.storage')
  }
  return t('run.error.other', { code: code ?? '?' })
}

function StateChip({ t, r }: { t: T; r: Run }) {
  return (
    <span data-testid="export-run-status">
      <StatusChip tone={TONES[r.status]}>{t(`run.status.${statusName(r.status)}`)}</StatusChip>
    </span>
  )
}

function dateTime(fmt: Fmt, v: Run['createdAt']): string {
  const iso = tsIso(v)
  return iso ? fmt.dateTime(iso) : '—'
}

function runColumns(t: T, fmt: Fmt): RecordColumn<Run>[] {
  return [
    { id: 'state', label: t('col.state'), width: 'sm', render: (r) => <StateChip t={t} r={r} /> },
    {
      id: 'size',
      label: t('col.size'),
      width: 'xs',
      align: 'end',
      render: (r) => (
        <span className={s.num}>
          {r.status === Status.DONE ? fmt.bytes(Number(r.sizeBytes)) : '—'}
        </span>
      ),
    },
    {
      id: 'created',
      label: t('col.created'),
      width: 'sm',
      render: (r) => dateTime(fmt, r.createdAt),
    },
    {
      id: 'finished',
      label: t('col.finished'),
      width: 'sm',
      priority: 'low',
      render: (r) => dateTime(fmt, r.finishedAt),
    },
    {
      id: 'expires',
      label: t('col.expires'),
      width: 'sm',
      priority: 'low',
      render: (r) => (r.status === Status.DONE ? dateTime(fmt, r.expiresAt) : '—'),
    },
  ]
}

function RunMeta({ t, r }: { t: T; r: Run }) {
  return (
    <span className={s.meta}>
      <StateChip t={t} r={r} />
      <span>{tags(t, r)}</span>
    </span>
  )
}

function RunDetails({ t, fmt, r }: { t: T; fmt: Fmt; r: Run }) {
  const rows: [string, string][] = [
    [t('col.created'), dateTime(fmt, r.createdAt)],
    [t('run.startedAt'), dateTime(fmt, r.startedAt)],
    [t('run.finishedAt'), dateTime(fmt, r.finishedAt)],
  ]
  if (r.status === Status.DONE) {
    rows.push(
      [
        t('run.contents'),
        t('run.stats', {
          size: fmt.bytes(Number(r.sizeBytes)),
          tables: r.tableCount,
          rows: r.rowCount,
          files: r.fileCount,
        }),
      ],
      [t('run.expiresAt'), dateTime(fmt, r.expiresAt)],
    )
    if (r.skippedCount > 0) rows.push(['', t('run.skipped', { count: r.skippedCount })])
    if (r.downloads > 0)
      rows.push(
        [t('run.lastDownload'), dateTime(fmt, r.lastDownloadAt)],
        ['', t('run.downloads', { count: r.downloads })],
      )
  }
  return (
    <dl className={s.details} data-testid="export-run-details">
      {rows.map(([k, v], i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: a fixed list of lines per render.
        <div key={i} className={s.detail}>
          <dt>{k}</dt>
          <dd>{v}</dd>
        </div>
      ))}
    </dl>
  )
}
