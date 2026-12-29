import { timestampDate } from '@bufbuild/protobuf/wkt'
import type { ReactNode } from 'react'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Chip, StatusChip } from '../../ui/kit/Chip.tsx'
import { Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordDrawer, type RecordNav } from '../../ui/kit/RecordDrawer.tsx'
import { classLabel, OUTCOME_TONE, type T, taskLabel } from './labels.ts'
import s from './llmlog.module.css'
import { type Call, inputTokens, KeptReason, outcomeName } from './queries.ts'

// One call of the caller's log (?call=<id>): what went to which model (the log keeps no text of
// the request or the answer, it says so), what was hidden per class and what went as it is with
// the reason, the files sent as they are, the tokens and the time it took.
export function CallDrawer({
  t,
  call,
  loading,
  nav,
  onClose,
}: {
  t: T
  call: Call | undefined
  loading: boolean
  nav: RecordNav
  onClose: () => void
}) {
  const { fmt } = useLocale()
  const common = {
    open: true,
    onClose,
    kind: t('drawer.kind'),
    icon: 'spark' as const,
    nav,
    testId: 'llmlog-drawer',
    closeTestId: 'llmlog-drawer-close',
  }
  if (!call) {
    return (
      <RecordDrawer
        {...common}
        status={loading ? <Skeleton rows={3} /> : <p className={s.muted}>{t('drawer.missing')}</p>}
      />
    )
  }
  const outcome = outcomeName(call.outcome)
  const n = (v: bigint) => fmt.number(Number(v))
  const body = (
    <div className={s.drawer} data-testid="llmlog-drawer-body">
      <Section title={t('drawer.sent')}>
        <dl className={s.facts}>
          <dt>{t('drawer.model')}</dt>
          <dd>
            {call.provider} · {call.model}
          </dd>
          <dt>{t('drawer.when')}</dt>
          <dd>{call.startedAt ? fmt.dateTime(timestampDate(call.startedAt)) : '—'}</dd>
          <dt>{t('drawer.duration')}</dt>
          <dd>{t('calls.duration', { s: fmt.number(call.durationMs / 1000, 1) })}</dd>
          {call.attachments > 0 && (
            <>
              <dt>{t('drawer.files')}</dt>
              <dd>{call.attachments}</dd>
            </>
          )}
        </dl>
        <p className={s.muted}>{t('drawer.notStored')}</p>
      </Section>
      <Section title={t('drawer.masked')}>
        {call.masked.length === 0 ? (
          <p className={s.muted}>{t('drawer.none')}</p>
        ) : (
          <div className={s.chips} data-testid="llmlog-drawer-masked">
            {call.masked.map((m) => (
              <Chip key={m.class} tone="ok">
                {classLabel(t, m.class)} × {m.n}
              </Chip>
            ))}
          </div>
        )}
      </Section>
      <Section title={t('drawer.kept')}>
        {call.kept.length === 0 ? (
          <p className={s.muted}>{t('drawer.none')}</p>
        ) : (
          <ul className={s.list} data-testid="llmlog-drawer-kept">
            {call.kept.map((k) => (
              <li key={`${k.class}/${k.reason}`}>
                {classLabel(t, k.class)} × {k.n} —{' '}
                {k.reason === KeptReason.SETTING ? t('calls.keptSetting') : t('calls.keptTask')}
              </li>
            ))}
          </ul>
        )}
      </Section>
      <Section title={t('drawer.tokens')}>
        <dl className={s.facts} data-testid="llmlog-drawer-tokens">
          <dt>{t('drawer.input')}</dt>
          <dd className={s.num}>{n(inputTokens(call))}</dd>
          <dt>{t('drawer.output')}</dt>
          <dd className={s.num}>{n(call.outputTokens)}</dd>
          {call.cacheReadTokens > 0n && (
            <>
              <dt>{t('drawer.cacheRead')}</dt>
              <dd className={s.num}>{n(call.cacheReadTokens)}</dd>
            </>
          )}
          {call.cacheWriteTokens > 0n && (
            <>
              <dt>{t('drawer.cacheWrite')}</dt>
              <dd className={s.num}>{n(call.cacheWriteTokens)}</dd>
            </>
          )}
        </dl>
      </Section>
    </div>
  )
  return (
    <RecordDrawer
      {...common}
      title={taskLabel(t, call.task)}
      meta={
        <span className={s.chips}>
          <StatusChip tone={OUTCOME_TONE[outcome]}>{t(`outcome.${outcome}`)}</StatusChip>
          <Chip tone="outline">{call.model}</Chip>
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
