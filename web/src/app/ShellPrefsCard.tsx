import { useId } from 'react'
import { useLocale, useT } from '../i18n/I18nProvider.tsx'
import { Icon } from '../ui/icons.tsx'
import { calmMessages } from './calmMessages.ts'
import { buildHubs, type Hub, hubLabel, moduleLabel } from './hubs.ts'
import type { ModuleManifest } from './module.ts'
import { useNav } from './nav.tsx'
import { UNHIDEABLE } from './prefs.ts'
import { usePrivacy } from './privacy.tsx'

// Settings → «Мой экран»: which modules the hubs show and which are pinned to «Избранное» (⌘K),
// stored per member on the server (app/prefs.ts), and privacy mode on this device.
// embedded: the body only, inside a page section that already carries the title (Settings).
export function ShellPrefsCard({ embedded = false }: { embedded?: boolean }) {
  const t = useT(calmMessages)
  const { locale } = useLocale()
  const nav = useNav()
  const privacy = usePrivacy()
  const titleId = useId()
  const groups = buildHubs(nav.modules)
  return (
    <section
      className={embedded ? undefined : 'card'}
      aria-labelledby={embedded ? undefined : titleId}
      data-testid="shell-prefs"
    >
      {!embedded && <h2 id={titleId}>{t('prefs.title')}</h2>}
      <p className="muted small shell-prefs-intro">{t('prefs.intro')}</p>
      <label className="shell-prefs-opt">
        <span className="shell-prefs-grow">
          {t('prefs.privacy')}
          <span className="muted small shell-prefs-hint">{t('prefs.privacyHint')}</span>
        </span>
        <input
          type="checkbox"
          checked={privacy.on}
          onChange={(e) => privacy.set(e.target.checked)}
          data-testid="shell-privacy"
        />
      </label>
      <h3 className="shell-prefs-sec">{t('prefs.modules')}</h3>
      {groups.map((g) => (
        <div key={g.id}>
          <div className="shell-prefs-sec">{hubLabel(g.id, locale)}</div>
          <ul className="shell-prefs-list">
            {hubModules(g).map((m) => {
              const name = moduleLabel(m, locale)
              const locked = UNHIDEABLE.includes(m.id)
              const pinned = nav.isFavorite(m.id)
              return (
                <li key={m.id} className="shell-prefs-item">
                  <label title={locked ? t('prefs.locked') : undefined}>
                    <input
                      type="checkbox"
                      checked={!nav.isHidden(m.id)}
                      disabled={locked || !nav.prefsReady}
                      aria-label={t('prefs.show', { name })}
                      onChange={() => nav.toggleHidden(m.id)}
                      data-testid={`shell-show-${m.id}`}
                    />
                    <Icon name={m.icon} size={16} />
                    {name}
                  </label>
                  <button
                    type="button"
                    className={pinned ? 'nav-pin on' : 'nav-pin'}
                    aria-pressed={pinned}
                    aria-label={t('prefs.pin', { name })}
                    title={t('prefs.pin', { name })}
                    disabled={!nav.prefsReady}
                    onClick={() => nav.toggleFavorite(m.id)}
                    data-testid={`shell-pin-${m.id}`}
                  >
                    <Icon name="star" size={14} />
                  </button>
                </li>
              )
            })}
          </ul>
        </div>
      ))}
    </section>
  )
}

// The modules that live in a hub, once each, in tab order (money's forecast tab in «План и
// капитал» does not list Money there again).
function hubModules(hub: Hub): ModuleManifest[] {
  const out: ModuleManifest[] = []
  for (const tab of hub.tabs)
    for (const leaf of tab.leaves)
      if (leaf.module.hub === hub.id && !out.includes(leaf.module)) out.push(leaf.module)
  return out
}
