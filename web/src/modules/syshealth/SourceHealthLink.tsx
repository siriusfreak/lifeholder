import { Link } from 'react-router'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import s from './freshness.module.css'
import { messages } from './i18n.ts'
import { sourceLink } from './links.ts'

// The one way a Settings connection card speaks of its source's health: a link to its row in
// «Источники» (PLAN §3 stage 8: one view of the sources' health, no copies of it elsewhere).
export function SourceHealthLink({ source }: { source: string }) {
  const t = useT(messages)
  return (
    <Link className={s.healthLink} to={sourceLink(source)} data-testid={`health-link-${source}`}>
      <Icon name="pulse" size={14} />
      {t('link.health')}
    </Link>
  )
}
