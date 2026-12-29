import { useAuthConfig } from '../api/authConfig.ts'
import { useT } from '../i18n/I18nProvider.tsx'
import { shellMessages } from '../i18n/shell.ts'
import s from './Shell.module.css'

// The banner of a demo installation (AUTH_MODE=demo): on every page of the shell, above the
// header, so a screenshot or a shared screen always says the data is invented. «Switch member»
// signs out, back to the page that lists the members.
export function DemoBanner() {
  const t = useT(shellMessages)
  const cfg = useAuthConfig()
  if (cfg?.mode !== 'demo') return null
  return (
    <div className={s.demoBanner} role="note" data-testid="demo-banner">
      <strong className={s.demoBannerTitle}>{t('demo.banner')}</strong>
      <span className={s.demoBannerDetail}>{t('demo.detail')}</span>
      {cfg.logout_url && (
        <a className={s.demoBannerLink} href={cfg.logout_url}>
          {t('demo.switch')}
        </a>
      )}
    </div>
  )
}
