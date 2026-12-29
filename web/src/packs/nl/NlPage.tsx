import { useMe } from '../../app/me.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Card } from '../../ui/kit/Card.tsx'
import { PageHeader } from '../../ui/PageHeader.tsx'
import { DISCLAIMER_NL, messages } from './i18n.ts'
import s from './nl.module.css'

// «Система → Нидерланды»: the household's country, region and zone, the Dutch pack's disclaimer (in the interface's language and in
// Dutch, the pack's legal language), then what the pack covers, what it does not yet, and that
// every Dutch value is "to verify" (owner decision 4).
export function NlPage() {
  const t = useT(messages)
  const household = useMe().data?.household
  return (
    <div className={s.page} data-testid="nl-page">
      <PageHeader title={t('page.title')} />
      <p className={s.lead}>{t('page.lead')}</p>
      {household && (
        <p className={s.lead} data-testid="nl-household">
          {t('household', {
            country: household.country,
            region: household.region || '—',
            zone: household.timezone,
          })}
        </p>
      )}
      <div className={s.banner} role="note" data-testid="nl-disclaimer">
        <strong>{t('disclaimer.title')}</strong>
        <p>{t('disclaimer')}</p>
        <details>
          <summary>{t('disclaimer.original')}</summary>
          <p lang="nl" data-testid="nl-disclaimer-nl">
            {DISCLAIMER_NL}
          </p>
        </details>
      </div>
      <Card title={t('covers.title')}>
        <ul className={s.list}>
          <li>{t('covers.deadlines')}</li>
          <li>{t('covers.contracts')}</li>
          <li>{t('covers.banks')}</li>
          <li>{t('covers.search')}</li>
          <li>{t('covers.data')}</li>
        </ul>
      </Card>
      <Card title={t('gaps.title')}>
        <ul className={s.list}>
          <li>{t('gaps.tax')}</li>
          <li>{t('gaps.more')}</li>
        </ul>
      </Card>
      <Card title={t('verify.title')}>
        <p>{t('verify.body')}</p>
      </Card>
    </div>
  )
}
