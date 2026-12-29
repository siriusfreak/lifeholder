import './BrokerPreview.css'
import { useMutation, useQuery } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'
import { useRpcClient } from '../../api/rpcClient.ts'
import {
  type Import,
  ImportFormat,
  PreviewEventStatus,
} from '../../gen/lifeholder/invest/v1/invest_pb.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { defineMessages } from '../../i18n/messages.ts'
import { Checkbox } from '../../ui/kit/Toggle.tsx'
import { messages } from './i18n.ts'
import {
  amt,
  eventKindName,
  forgetUpload,
  InvestService,
  investPreviewKeys,
  withUpload,
} from './queries.ts'

// Trade Republic CSV preview before the import (§9.66): new events, rows stored already, and new
// events that may repeat a trade booked from another source (an Abrechnung PDF). The file goes up
// once (POST /api/invest/imports/uploads); PreviewImport and CommitImport name the upload.

export const previewMessages = defineMessages({
  en: {
    'bp.toggle': 'Show what will be added first',
    'bp.loading': 'Reading “{file}”…',
    'bp.title': 'Preview of “{file}” → {account}',
    'bp.counts': 'New: {new} · known: {dup} · not events: {skipped}',
    'bp.possible':
      'Perhaps known from a PDF already: {n} — untick them if it is the same trade, or it counts twice.',
    'bp.include': 'Import event {n}',
    'bp.status.new': 'new',
    'bp.status.duplicate': 'known',
    'bp.status.skipped': 'skipped',
    'bp.fromPdf': 'looks like an event from a PDF',
    'bp.commit': 'Import {n}',
    'bp.cancel': 'Cancel',
  },
  lazy: import.meta.glob('./BrokerPreview.[a-z][a-z].ts', { import: 'default' }),
})

const TOGGLE_KEY = 'lh.invest.importPreview'

export function useBrokerPreviewToggle(): [boolean, (v: boolean) => void] {
  const [on, setOn] = useState(() => {
    try {
      return window.localStorage.getItem(TOGGLE_KEY) !== 'off'
    } catch {
      return true
    }
  })
  return [
    on,
    (v) => {
      setOn(v)
      try {
        window.localStorage.setItem(TOGGLE_KEY, v ? 'on' : 'off')
      } catch {
        // private window: the choice lasts for this visit
      }
    },
  ]
}

export function BrokerPreviewToggle({
  on,
  onChange,
}: {
  on: boolean
  onChange: (v: boolean) => void
}) {
  const t = useT(previewMessages)
  return (
    <Checkbox isSelected={on} onChange={onChange} data-testid="broker-preview-toggle">
      {t('bp.toggle')}
    </Checkbox>
  )
}

// One TR CSV through preview → import. onDone gets the import, or null when cancelled.
export function BrokerPreviewFlow({
  file,
  accountId,
  onDone,
  onError,
}: {
  file: File
  accountId?: string | undefined
  onDone: (im: Import | null) => void
  onError: (err: unknown) => void
}) {
  const t = useT(previewMessages)
  const ti = useT(messages)
  const { fmt } = useLocale()
  const client = useRpcClient(InvestService)
  const preview = useQuery({
    queryKey: investPreviewKeys.tr(file, accountId ?? ''),
    queryFn: async () => {
      const res = await withUpload(file, (uploadId) =>
        client.previewImport({
          uploadId,
          format: ImportFormat.TRADE_REPUBLIC_CSV,
          options: accountId ? { accountId } : {},
        }),
      )
      if (res.preview.case !== 'tradeRepublic') throw new Error('unexpected preview')
      return res.preview.value
    },
    retry: false,
    staleTime: Number.POSITIVE_INFINITY,
  })
  const [skip, setSkip] = useState<Set<number> | null>(null)
  const commit = useMutation({
    mutationFn: async (rows: number[]) => {
      const res = await withUpload(file, (uploadId) =>
        client.commitImport({
          uploadId,
          format: ImportFormat.TRADE_REPUBLIC_CSV,
          options: { ...(accountId ? { accountId } : {}), skipRows: rows },
        }),
      )
      forgetUpload(file)
      if (!res.import) throw new Error('no import')
      return res.import
    },
    onSuccess: (im) => onDone(im),
    onError,
  })
  const reported = useRef(false)
  const failed = preview.isError ? preview.error : null
  useEffect(() => {
    if (failed && !reported.current) {
      reported.current = true
      onError(failed)
    }
  }, [failed, onError])
  if (failed) return null
  const p = preview.data
  if (!p) {
    return (
      <p className="muted xsmall" role="status">
        {t('bp.loading', { file: file.name })}
      </p>
    )
  }
  const skipped =
    skip ??
    new Set(
      p.events.filter((e) => e.status === PreviewEventStatus.NEW && e.matchId).map((e) => e.index),
    )
  const n = p.events.filter(
    (e) => e.status === PreviewEventStatus.NEW && !skipped.has(e.index),
  ).length
  const toggle = (i: number) => {
    const next = new Set(skipped)
    if (next.has(i)) next.delete(i)
    else next.add(i)
    setSkip(next)
  }
  return (
    <section className="card" data-testid="broker-preview">
      <h2>{t('bp.title', { file: file.name, account: p.accountLabel })}</h2>
      <p className="small" data-testid="bp-counts">
        {t('bp.counts', { new: p.new, dup: p.duplicate, skipped: p.skipped })}
      </p>
      {p.possible > 0 && (
        <p className="small" data-testid="bp-possible">
          {t('bp.possible', { n: p.possible })}
        </p>
      )}
      <ul className="uploads ibp-uploads">
        {p.events.map((e) => {
          const isNew = e.status === PreviewEventStatus.NEW
          const status = isNew
            ? 'new'
            : e.status === PreviewEventStatus.DUPLICATE
              ? 'duplicate'
              : 'skipped'
          return (
            <li key={e.index} className="row" data-testid="bp-row" data-status={status}>
              {isNew ? (
                <Checkbox
                  aria-label={t('bp.include', { n: e.index + 1 })}
                  isSelected={!skipped.has(e.index)}
                  data-testid="bp-include"
                  onChange={() => toggle(e.index)}
                />
              ) : (
                <span className="bp-include-none" />
              )}
              <span className="grow ibp-file-name">
                {fmt.date(e.tradeDate)} · {ti(`event.${eventKindName(e.kind)}`)} ·{' '}
                {e.name || e.isin}
                {e.matchId && isNew && (
                  <span className="chip amber xsmall ibp-pdf-chip">{t('bp.fromPdf')}</span>
                )}
              </span>
              <span className="num">{fmt.money(amt(e.amountEur))}</span>
              <span className={`chip ${isNew ? 'teal' : 'gray'}`}>{t(`bp.status.${status}`)}</span>
            </li>
          )
        })}
      </ul>
      <div className="ibp-actions">
        <button
          type="button"
          className="btn pri"
          disabled={commit.isPending || n === 0}
          data-testid="bp-commit"
          onClick={() => commit.mutate([...skipped].sort((a, b) => a - b))}
        >
          {t('bp.commit', { n })}
        </button>
        <button
          type="button"
          className="btn"
          disabled={commit.isPending}
          onClick={() => onDone(null)}
        >
          {t('bp.cancel')}
        </button>
      </div>
    </section>
  )
}
