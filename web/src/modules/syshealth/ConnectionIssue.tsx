import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import s from './freshness.module.css'
import { messages } from './i18n.ts'
import { errorText } from './labels.ts'

// ConnectionIssue is a connection's one problem line on its Settings card (and its row in
// «Источники»): the last error in words, or that it has not synced yet; nothing when it is fine
// (the times and the rest of the health are in «Источники», PLAN §3 stage 8). error is the raw
// error of the connection (classified like a job's error; the raw text is the line's title);
// text is an error already put in words by its module (IBKR's import error codes).
export function ConnectionIssue({
  error,
  text,
  synced,
  testId,
}: {
  error?: string | undefined
  text?: string | undefined
  synced: boolean
  testId?: string
}) {
  const t = useT(messages)
  const { locale } = useLocale()
  if (text || error) {
    return (
      <span className={s.issue} role="status" title={error || undefined} data-testid={testId}>
        {t('issue.error', { error: text || errorText(locale, error ?? '') })}
      </span>
    )
  }
  if (!synced) {
    return (
      <span className={`${s.issue} ${s.issueQuiet}`} data-testid={testId}>
        {t('issue.never')}
      </span>
    )
  }
  return null
}
