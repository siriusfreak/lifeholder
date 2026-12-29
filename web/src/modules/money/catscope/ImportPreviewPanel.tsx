import './catscope.css'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useState } from 'react'
import { enumName } from '../../../api/restShape.ts'
import { AccountSourceSchema } from '../../../gen/lifeholder/finance/v1/finance_pb.ts'
import {
  PreviewMatchReasonSchema,
  PreviewRowStatusSchema,
} from '../../../gen/lifeholder/finance/v1/imports_pb.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import type { ImportPreview, PreviewMatch, PreviewRow } from './api.ts'

const rowStatus = (r: PreviewRow) => enumName(PreviewRowStatusSchema, r.status)
const reasonKey = (m: PreviewMatch) =>
  `pv.reason.${enumName(PreviewMatchReasonSchema, m.reason)}` as const

import { catMessages } from './i18n.ts'

// Rows a person would rather not import by default: possible duplicates and rows left out when
// the file was imported before start unticked.
export function defaultSkips(p: ImportPreview): Set<number> {
  return new Set(
    p.rows.filter((r) => rowStatus(r) === 'new' && (r.possible || r.excluded)).map((r) => r.index),
  )
}

// The import preview (§9.66): what the file adds, what is known already and why, possible
// duplicates to untick, pairs with own accounts, and another own account the file looks like.
export function ImportPreviewPanel({
  preview,
  busy,
  onCommit,
  onCancel,
  onUseAccount,
}: {
  preview: ImportPreview
  busy: boolean
  onCommit: (skipRows: number[]) => void
  onCancel: () => void
  onUseAccount: (accountId: string) => void
}) {
  const t = useT(catMessages)
  const { fmt } = useLocale()
  const [skip, setSkip] = useState<Set<number>>(() => defaultSkips(preview))
  const c = preview.counts ?? {
    new: 0,
    excluded: 0,
    duplicate: 0,
    otherSource: 0,
    tooOld: 0,
    possible: 0,
    pairs: 0,
  }
  const importable = preview.rows.filter((r) => rowStatus(r) === 'new')
  // Rows past the listed ones are imported as the server decides (never unticked here); the ones
  // left out at an earlier import of the file stay out.
  const listedExcluded = importable.filter((r) => r.excluded).length
  const unlisted = c.new - importable.length - (c.excluded - listedExcluded)
  const n = importable.filter((r) => !skip.has(r.index)).length + Math.max(unlisted, 0)
  const toggle = (i: number) =>
    setSkip((prev) => {
      const next = new Set(prev)
      if (next.has(i)) next.delete(i)
      else next.add(i)
      return next
    })
  const why = (m: PreviewMatch | undefined) =>
    m
      ? t('pv.matched', {
          reason: t(reasonKey(m) as Parameters<typeof t>[0]),
          name: m.name ?? '',
          date: m.bookingDate ? fmt.date(m.bookingDate) : '',
          account: m.accountName ?? '',
        })
      : ''
  const rowWhy = (r: PreviewRow) =>
    r.match?.id ? why(r.match) : r.match ? t(reasonKey(r.match) as Parameters<typeof t>[0]) : ''
  return (
    <section
      className="pv notice"
      data-testid="import-preview"
      aria-label={t('pv.title', { file: preview.filename })}
    >
      <strong>{t('pv.title', { file: preview.filename })}</strong>
      <div className="pv-head small">
        <span data-testid="pv-account">
          {preview.account?.new
            ? t('pv.accountNew', { name: preview.account.name })
            : t('pv.account', { name: preview.account?.name ?? '' })}
        </span>
        {preview.cards.length > 1 && (
          <span>{t('pv.cards', { cards: preview.cards.map((x) => `…${x}`).join(', ') })}</span>
        )}
        {preview.from && preview.to && (
          <span>{t('pv.period', { from: fmt.date(preview.from), to: fmt.date(preview.to) })}</span>
        )}
      </div>
      {preview.again && (
        <p className="small pv-flush">
          {t('pv.again', {
            date: preview.again.createdAt
              ? fmt.date(timestampDate(preview.again.createdAt).toISOString())
              : '',
          })}
        </p>
      )}
      <p className="small pv-flush" data-testid="pv-counts">
        {t('pv.counts', { new: c.new, dup: c.duplicate, other: c.otherSource, old: c.tooOld })}
      </p>
      {c.excluded > 0 && (
        <p className="small pv-flush" data-testid="pv-excluded">
          {t('pv.excluded', { n: c.excluded })}
        </p>
      )}
      {c.possible > 0 && (
        <p className="small pv-flush" data-testid="pv-possible">
          {t('pv.possible', { n: c.possible })}
        </p>
      )}
      {c.pairs > 0 && (
        <p className="small muted pv-flush" data-testid="pv-pairs">
          {t('pv.pairs', { n: c.pairs })}
        </p>
      )}
      {preview.overlaps.map((o) => (
        <div key={o.accountId} className="notice" data-testid="pv-overlap">
          <span className="pv-overlap-text">
            {t('pv.overlap', {
              name: o.accountName,
              source: t(
                `pv.source.${enumName(AccountSourceSchema, o.source)}` as Parameters<typeof t>[0],
              ),
              n: o.matches,
            })}
          </span>
          <button
            type="button"
            className="btn"
            disabled={busy}
            data-testid="pv-use-account"
            onClick={() => onUseAccount(o.accountId)}
          >
            {t('pv.overlapUse', { name: o.accountName })}
          </button>
        </div>
      ))}
      <div className="pv-table-wrap">
        <table className="pv-table" data-testid="pv-rows">
          <thead>
            <tr>
              <th scope="col">
                <span className="visually-hidden">{t('pv.include', { n: '' })}</span>
              </th>
              <th scope="col">{t('pv.col.date')}</th>
              <th scope="col">{t('pv.col.name')}</th>
              <th scope="col" className="num">
                {t('pv.col.amount')}
              </th>
              <th scope="col" className="pv-col-status">
                {t('pv.col.status')}
              </th>
            </tr>
          </thead>
          <tbody>
            {preview.rows.map((r) => {
              const status = rowStatus(r)
              const isNew = status === 'new'
              const skipped = isNew && skip.has(r.index)
              return (
                <tr
                  key={r.index}
                  data-testid="pv-row"
                  data-status={status}
                  className={!isNew || skipped ? 'pv-row-skip' : undefined}
                >
                  <td>
                    {isNew && (
                      <input
                        type="checkbox"
                        aria-label={t('pv.include', { n: r.index + 1 })}
                        checked={!skipped}
                        data-testid="pv-include"
                        onChange={() => toggle(r.index)}
                      />
                    )}
                  </td>
                  <td className="num">{fmt.date(r.bookingDate)}</td>
                  <td>
                    {r.counterparty || r.purpose}
                    {r.possible && (
                      <span className="chip amber xsmall pv-why" data-testid="pv-possible-why">
                        {why(r.possible)}
                      </span>
                    )}
                    {r.pair && <span className="muted xsmall pv-why">{why(r.pair)}</span>}
                    {r.excluded && (
                      <span className="chip gray xsmall pv-why" data-testid="pv-excluded-why">
                        {t('pv.excludedRow')}
                      </span>
                    )}
                    {!isNew && <span className="muted xsmall pv-why">{rowWhy(r)}</span>}
                  </td>
                  <td className="num">
                    {r.amount ? fmt.money(r.amount.amount, r.amount.currency) : ''}
                  </td>
                  <td className="pv-col-status">
                    <span className={`chip ${isNew ? 'teal' : 'gray'}`}>
                      {t(`pv.status.${status}` as Parameters<typeof t>[0])}
                    </span>
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>
      {preview.total > preview.rows.length && (
        <p className="muted xsmall">
          {t('pv.more', { shown: preview.rows.length, total: preview.total })}
        </p>
      )}
      <div className="pv-actions">
        <button
          type="button"
          className="btn pri"
          disabled={busy || n === 0}
          data-testid="pv-commit"
          onClick={() => onCommit([...skip].sort((a, b) => a - b))}
        >
          {t('pv.commit', { n })}
        </button>
        <button
          type="button"
          className="btn"
          disabled={busy}
          data-testid="pv-cancel"
          onClick={onCancel}
        >
          {t('pv.cancel')}
        </button>
      </div>
    </section>
  )
}
