import { useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../icons.tsx'
import { kitMessages } from './messages.ts'
import './RevertReport.css'

export interface RevertSkip {
  // The record left alone, as the person reads it («Spotify Family»).
  label: string
  // changed_since, deleted, locked (AGENT-FIRST §1.3); another reason shows as it is.
  reason: string
}

export interface RevertReportProps {
  reverted: number
  skipped: readonly RevertSkip[]
  // What a revert never takes back (sent notifications, a Gmail label), named.
  notUndone: readonly string[]
}

const REASONS = ['changed_since', 'deleted', 'locked'] as const

// What a revert did (shell/dialogs.html «Откат»): set back, left alone with why, and what cannot
// be undone. The server's report, never a guess: «Пропущена 1 — изменена после» tells the person
// that someone touched the record since and their change stays.
export function RevertReport({ reverted, skipped, notUndone }: RevertReportProps) {
  const t = useT(kitMessages)
  const reason = (r: string) =>
    (REASONS as readonly string[]).includes(r)
      ? t(`kit.revert.${r as (typeof REASONS)[number]}`)
      : r
  return (
    <ul className="kit-revert-report" aria-label={t('kit.revert.label')}>
      <li className="kit-revert-report-row" data-tone="ok">
        <span className="kit-revert-report-icon" aria-hidden="true">
          <Icon name="check" size={16} />
        </span>
        <span>{t('kit.revert.done', { n: reverted })}</span>
      </li>
      {skipped.length > 0 && (
        <li className="kit-revert-report-row" data-tone="warn">
          <span className="kit-revert-report-icon" aria-hidden="true">
            <Icon name="alert" size={16} />
          </span>
          <span>
            {t('kit.revert.skipped', { n: skipped.length })}
            <ul className="kit-revert-report-list">
              {skipped.map((s) => (
                <li key={`${s.label}:${s.reason}`}>
                  {s.label} — {reason(s.reason)}
                </li>
              ))}
            </ul>
          </span>
        </li>
      )}
      <li className="kit-revert-report-row" data-tone={notUndone.length > 0 ? 'danger' : 'neutral'}>
        <span className="kit-revert-report-icon" aria-hidden="true">
          <Icon name="x" size={16} />
        </span>
        <span>
          {t('kit.revert.notUndone', { n: notUndone.length })}
          {notUndone.length > 0 && (
            <ul className="kit-revert-report-list">
              {notUndone.map((x) => (
                <li key={x}>{x}</li>
              ))}
            </ul>
          )}
        </span>
      </li>
    </ul>
  )
}
