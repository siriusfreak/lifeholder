import { Link } from 'react-router'
import { useLocale, useT } from '../i18n/I18nProvider.tsx'
import { shellMessages } from '../i18n/shell.ts'
import { Icon } from '../ui/icons.tsx'
import { type Hub, hubCount, hubLabel } from './hubs.ts'
import { useNav } from './nav.tsx'
import s from './Shell.module.css'
import { scopeSearch, useScope } from './scope.tsx'

// Desktop navigation (shell/shell-home.html .sidebar): the seven hubs with their counters, and
// «Система» at the bottom. A hub goes to its first tab; the hub of the current page is marked
// aria-current. Phones (≤760px) hide it: the bottom bar and its «Ещё» sheet navigate there.
export function Sidebar() {
  const t = useT(shellMessages)
  const nav = useNav()
  const main = nav.hubs.filter((h) => h.id !== 'system')
  const system = nav.hubs.find((h) => h.id === 'system')
  return (
    <aside className={s.sidebar} data-testid="sidebar">
      <div className={s.brand}>
        <span className={s.logo} aria-hidden="true">
          L
        </span>
        {t('app.name')}
      </div>
      <nav className={s.hubs} aria-label={t('hubs.label')}>
        {main.map((h) => (
          <HubLink key={h.id} hub={h} />
        ))}
      </nav>
      {system && (
        <nav className={s.sideFoot} aria-label={t('profile.system')}>
          <HubLink hub={system} />
        </nav>
      )}
    </aside>
  )
}

function HubLink({ hub }: { hub: Hub }) {
  const { locale } = useLocale()
  const { scope } = useScope()
  const nav = useNav()
  const n = hubCount(hub, nav.counts)
  const current = nav.location?.hub.id === hub.id
  return (
    <Link
      to={{ pathname: hub.path, search: scopeSearch(scope) }}
      // Any page of the hub marks it, not only the first tab the link goes to.
      aria-current={current ? 'page' : undefined}
      className={s.navItem}
      data-testid={`hub-${hub.id}`}
    >
      <Icon name={hub.icon} />
      <span className={s.navLabel}>{hubLabel(hub.id, locale)}</span>
      {n !== undefined && (
        <span
          className={hub.id === 'home' ? s.navCountAttn : s.navCount}
          data-testid={`hub-count-${hub.id}`}
        >
          {n}
        </span>
      )}
    </Link>
  )
}
