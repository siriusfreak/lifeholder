import type { ReactNode } from 'react'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../icons.tsx'
import './DiffView.css'
import { kitMessages } from './messages.ts'

export interface DiffRow {
  field: string
  // null or undefined: the field had no value («нет»).
  before?: ReactNode
  after: ReactNode
  // Free text (a rule, a note): shown in full, mono, line breaks kept, never truncated.
  text?: boolean
}

export interface DiffRecord {
  key: string
  // The record the rows change («REWE Markt · 03.10.»), with its amount at the right.
  title: ReactNode
  amount?: ReactNode
  rows: readonly DiffRow[]
}

export interface DiffViewProps {
  // The diff the server built, one row per changed field, grouped by record when there are
  // several records.
  records: readonly DiffRecord[]
  // How many changes are left out, with a way to see them («ещё 11 изменений · Показать все»).
  more?: ReactNode
  // The table's name («Что изменится»).
  label?: string
}

function Before({ value }: { value: ReactNode }) {
  const t = useT(kitMessages)
  if (value === null || value === undefined || value === '') {
    return <span className="kit-diff-view-none">{t('kit.diff.none')}</span>
  }
  return <del className="kit-diff-view-old">{value}</del>
}

// Before → after per field (ds.css .diff): a table so each value is read with its field and
// column; the old value is <del>, the new one <ins>.
export function DiffView({ records, more, label }: DiffViewProps) {
  const t = useT(kitMessages)
  const grouped = records.length > 1 || records.some((r) => r.title)
  return (
    <div className="kit-diff-view-wrap">
      <table className="kit-diff-view-table" aria-label={label}>
        <colgroup className="kit-diff-view-colgroup">
          <col className="kit-diff-view-field-col" />
          <col />
          <col />
        </colgroup>
        <thead className="kit-diff-view-thead">
          <tr className="kit-diff-view-tr">
            <th scope="col" className="kit-diff-view-th">
              {t('kit.diff.field')}
            </th>
            <th scope="col" className="kit-diff-view-th">
              {t('kit.diff.before')}
            </th>
            <th scope="col" className="kit-diff-view-th">
              {t('kit.diff.after')}
            </th>
          </tr>
        </thead>
        {records.map((r) => (
          <tbody key={r.key} className="kit-diff-view-tbody">
            {grouped && r.title && (
              <tr className="kit-diff-view-tr">
                <th scope="rowgroup" colSpan={3} className="kit-diff-view-record">
                  <span className="kit-diff-view-record-inner">
                    {r.title}
                    {r.amount && <span className="kit-diff-view-record-amount">{r.amount}</span>}
                  </span>
                </th>
              </tr>
            )}
            {r.rows.map((row) => (
              <tr key={row.field} className="kit-diff-view-tr">
                <th scope="row" className={`kit-diff-view-cell kit-diff-view-field`}>
                  {row.field}
                </th>
                <td className="kit-diff-view-cell">
                  <Before value={row.before} />
                </td>
                <td className="kit-diff-view-cell">
                  <span className="kit-diff-view-after">
                    <span className="kit-diff-view-arrow" aria-hidden="true">
                      <Icon name="arrowRight" size={14} />
                    </span>
                    <ins className="kit-diff-view-new" data-text={row.text ? '' : undefined}>
                      {row.after}
                    </ins>
                  </span>
                </td>
              </tr>
            ))}
          </tbody>
        ))}
        {more && (
          <tfoot>
            <tr className="kit-diff-view-tr">
              <td colSpan={3} className="kit-diff-view-more">
                {more}
              </td>
            </tr>
          </tfoot>
        )}
      </table>
    </div>
  )
}
