import { useLocale } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Button } from '../../ui/kit/Button.tsx'
import { StatusChip } from '../../ui/kit/Chip.tsx'
import { holderLabel } from './forms.tsx'
import type { messages } from './i18n.ts'
import type { T } from './parts.tsx'
import s from './permits.module.css'
import { type Check, type Holder, kindName, trackName } from './queries.ts'

// «ВНЖ и гражданство»: per person the current title, the Niederlassungserlaubnis and Einbürgerung
// estimates with their checks, and the days abroad against the limits; «Изменить данные» opens what
// the estimates read.
export function Readiness({
  t,
  holders,
  docCount,
  onEdit,
}: {
  t: T
  holders: readonly Holder[]
  docCount: (holderId: string) => number
  onEdit: (holderId: string) => void
}) {
  return (
    <div className={s.cards} data-testid="permits-ready">
      {holders.map((h) => (
        <HolderCard key={h.id} t={t} h={h} docs={docCount(h.id)} onEdit={() => onEdit(h.id)} />
      ))}
    </div>
  )
}

function HolderCard({ t, h, docs, onEdit }: { t: T; h: Holder; docs: number; onEdit: () => void }) {
  const { fmt } = useLocale()
  const r = h.readiness
  const ne = r?.ne
  const nat = r?.naturalisation
  const a = r?.abroad
  return (
    <section className={s.card} data-testid="permits-holder" data-holder={h.id}>
      <header className={s.cardHead}>
        <h2 className={s.cardTitle}>{holderLabel(t, h)}</h2>
        <span className={s.muted}>{t('ready.docs', { n: docs })}</span>
        <span className={s.grow} />
        <Button size="sm" variant="ghost" onPress={onEdit} data-testid="permits-holder-edit">
          {t('ready.edit')}
        </Button>
      </header>
      <p className={s.line} data-testid="permits-status">
        {r?.currentKind
          ? `${t('status.current', { kind: t(`kind.${kindName(r.currentKind)}`) })} · ${
              r.currentValidUntil
                ? t('status.until', { date: fmt.date(r.currentValidUntil) })
                : t('status.unlimited')
            }`
          : t('status.none')}
      </p>
      <div className={s.blocks}>
        <div className={s.block} data-testid="permits-ne">
          <h3 className={s.secTitle}>{t('ne.title')}</h3>
          {r?.settled ? (
            <p className={s.line}>{t('ne.settled')}</p>
          ) : ne ? (
            <>
              <p className={s.line}>
                <StatusChip tone={ne.ready ? 'ok' : 'neutral'}>
                  {ne.ready ? t('ne.ready') : t('ne.notReady')}
                </StatusChip>{' '}
                {t(`ne.track.${trackName(ne.track)}`, { basis: ne.basis })}
                {ne.since && ` · ${t('ne.since', { date: fmt.date(ne.since) })}`}
                {ne.readyOn && ` · ${t('ne.readyOn', { date: fmt.date(ne.readyOn) })}`}
              </p>
              <CheckList t={t} checks={ne.checks} />
              {ne.rvFromPayslips > 0 && (
                <p className={s.muted}>{t('ne.payslips', { n: ne.rvFromPayslips })}</p>
              )}
              {trackName(ne.track) === 'general' && <p className={s.muted}>{t('ne.spouse')}</p>}
            </>
          ) : (
            <p className={s.muted}>{t('ne.unknown')}</p>
          )}
        </div>
        {nat && (
          <div className={s.block} data-testid="permits-nat">
            <h3 className={s.secTitle}>{t('nat.title')}</h3>
            <p className={s.line}>
              <StatusChip tone={nat.ready ? 'ok' : 'neutral'}>
                {nat.ready ? t('ne.ready') : t('ne.notReady')}
              </StatusChip>{' '}
              {nat.residenceStart
                ? `${t('nat.start', { date: fmt.date(nat.residenceStart) })}${
                    nat.readyOn ? ` · ${t('nat.readyOn', { date: fmt.date(nat.readyOn) })}` : ''
                  }`
                : t('nat.noStart')}
            </p>
            {nat.interruptedBy && <p className={s.warn}>{t('nat.interrupted')}</p>}
            <CheckList t={t} checks={nat.checks} />
          </div>
        )}
        {a && (
          <div className={s.block} data-testid="permits-abroad">
            <h3 className={s.secTitle}>{t('abroad.title')}</h3>
            <dl className={s.kv}>
              <div>
                <dt>{t('abroad.last12')}</dt>
                <dd className={s.num}>{t('abroad.days', { n: a.daysLast12Months })}</dd>
              </div>
              <div>
                <dt>{t('abroad.total')}</dt>
                <dd className={s.num}>{t('abroad.days', { n: a.daysSinceStart })}</dd>
              </div>
              <div>
                <dt>{t('abroad.longest')}</dt>
                <dd className={s.num}>{t('abroad.days', { n: a.longestDays })}</dd>
              </div>
            </dl>
            {a.returnBy && (
              <p className={s.warn} data-testid="permits-abroad-now">
                {t('abroad.now', { date: fmt.date(a.returnBy) })}
              </p>
            )}
            {a.proposed > 0 && <p className={s.muted}>{t('abroad.proposed', { n: a.proposed })}</p>}
            <p className={s.muted}>
              {t('abroad.limit', { n: a.limitMonths, basis: a.limitBasis })}
            </p>
          </div>
        )}
      </div>
    </section>
  )
}

function CheckList({ t, checks }: { t: T; checks: readonly Check[] }) {
  return (
    <ul className={s.checks}>
      {checks.map((c) => (
        <li key={c.key} data-ok={c.ok || undefined} data-testid={`permits-check-${c.key}`}>
          <span aria-hidden="true">{c.ok ? '✓' : '○'}</span>{' '}
          {c.key === 'language'
            ? t('check.language', { level: (c.level ?? '').toUpperCase() })
            : t(`check.${c.key}` as MessageKey<typeof messages>)}
          {c.have !== undefined && c.need !== undefined && (
            <span className={s.muted}> · {t('check.of', { have: c.have, need: c.need })}</span>
          )}
        </li>
      ))}
    </ul>
  )
}
