import './NotFound.css'
import { Link } from 'react-router'
import { useT } from '../i18n/I18nProvider.tsx'
import { shellMessages } from '../i18n/shell.ts'

export function NotFound() {
  const t = useT(shellMessages)
  return (
    <section className="card" data-testid="not-found">
      <h1 className="nf-title">{t('notFound.title')}</h1>
      <p className="muted">{t('notFound.text')}</p>
      <Link className="btn pri" to="/">
        {t('notFound.home')}
      </Link>
    </section>
  )
}
