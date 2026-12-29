import type { ReactNode } from 'react'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { ButtonLink } from '../../ui/kit/Button.tsx'
import { Chip, StatusChip } from '../../ui/kit/Chip.tsx'
import { Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordDrawer, type RecordNav } from '../../ui/kit/RecordDrawer.tsx'
import { Untrusted } from '../../ui/kit/Untrusted.tsx'
import { errorText, jobLabel } from './labels.ts'
import { STATUS_TONE, sourceIcon, type T, todo } from './parts.ts'
import { ago, type FailedJob, type Source, sourceName, statusName, tsDate } from './queries.ts'
import { SourceAccounts } from './SourceAccounts.tsx'
import s from './syshealth.module.css'

// One source (?source=<id>): its state, last success and failure, what happened in words and the
// raw error as plain text, what to do (with the way to its Settings card), its jobs and its failed
// runs. An id that is not among the caller's sources says so, never anything about whose it is.
export function SourceDrawer({
  t,
  src,
  now,
  jobs,
  loading,
  nav,
  onClose,
}: {
  t: T
  src: Source | undefined
  now: Date
  jobs: readonly FailedJob[]
  loading: boolean
  nav: RecordNav
  onClose: () => void
}) {
  const { fmt, locale } = useLocale()
  const common = {
    open: true,
    onClose,
    kind: t('drawer.kind'),
    nav,
    testId: 'syshealth-drawer',
    closeTestId: 'syshealth-drawer-close',
  }
  if (!src) {
    return (
      <RecordDrawer
        {...common}
        status={loading ? <Skeleton rows={3} /> : <p className={s.muted}>{t('drawer.missing')}</p>}
      />
    )
  }
  const name = sourceName(src.key)
  const status = statusName(src.status)
  const last = tsDate(src.lastSuccessAt)
  const lastFail = tsDate(src.lastFailureAt)
  const what = todo(src)
  const failed = jobs.filter((j) => j.source === src.key)
  const when = (d: Date | undefined) =>
    d ? `${fmt.dateTime(d)} (${ago(d, now, locale)})` : t('drawer.never')
  // One record without sections to switch between: the body stands where tabs would.
  const body = (
    <div className={s.drawer} data-testid="syshealth-drawer-body" data-source={name}>
      <Section title={t('drawer.todo')}>
        <p className={s.line} data-testid="syshealth-todo">
          {t(what.key)}
        </p>
        {what.settings && (
          <ButtonLink
            size="sm"
            href="/system/settings?section=connections"
            data-testid="syshealth-settings-link"
          >
            {t('todo.settings')}
          </ButtonLink>
        )}
      </Section>
      <dl className={s.facts}>
        <dt>{t('drawer.lastSuccess')}</dt>
        <dd>{when(last)}</dd>
        {lastFail && (
          <>
            <dt>{t('drawer.lastFailure')}</dt>
            <dd>{when(lastFail)}</dd>
          </>
        )}
        {src.failures > 0 && (
          <>
            <dt>{t('drawer.failures')}</dt>
            <dd>{src.failures}</dd>
          </>
        )}
        {name === 'bank' && src.accounts > 0 && (
          <>
            <dt>{t('drawer.accounts')}</dt>
            <dd>{t('source.accounts', { n: src.accounts, stale: src.staleAccounts })}</dd>
          </>
        )}
      </dl>
      <SourceAccounts source={name} now={now} />
      {src.lastError && (
        <Section title={t('drawer.error')}>
          <p className={s.fail}>{errorText(locale, src.lastError)}</p>
          <details className={s.details}>
            <summary>{t('drawer.raw')}</summary>
            <Untrusted text={src.lastError} testId="syshealth-raw-error" />
          </details>
        </Section>
      )}
      {src.kinds.length > 0 && (
        <Section title={t('drawer.kinds')}>
          <ul className={s.kinds}>
            {src.kinds.map((k) => {
              const ok = tsDate(k.lastSuccessAt)
              return (
                <li key={k.kind} data-testid="syshealth-kind">
                  <span title={k.kind}>{jobLabel(locale, k.kind)}</span>
                  {k.system && <span className={s.muted}> · {t('kind.system')}</span>}
                  {ok && <span className={s.muted}> · {ago(ok, now, locale)}</span>}
                  {k.failures > 0 && <span className={s.fail}> · ×{k.failures}</span>}
                </li>
              )
            })}
          </ul>
        </Section>
      )}
      {failed.length > 0 && (
        <Section title={t('jobs.title')}>
          <ul className={s.kinds}>
            {failed.map((j) => (
              <li key={String(j.id)}>
                {jobLabel(locale, j.kind)}
                {j.error && <span className={s.fail}> · {errorText(locale, j.error)}</span>}
              </li>
            ))}
          </ul>
        </Section>
      )}
    </div>
  )
  return (
    <RecordDrawer
      {...common}
      icon={sourceIcon(name)}
      title={t(`source.${name}`)}
      meta={
        <span className={s.chips}>
          <StatusChip tone={STATUS_TONE[status]}>{t(`status.${status}`)}</StatusChip>
          <Chip tone="outline">
            {src.integration ? t('drawer.integration') : t('drawer.internal')}
          </Chip>
          {src.alerted && <Chip tone="warn">{t('source.alerted')}</Chip>}
        </span>
      }
      status={body}
    />
  )
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className={s.section}>
      <h3 className={s.sectionTitle}>{title}</h3>
      {children}
    </section>
  )
}
