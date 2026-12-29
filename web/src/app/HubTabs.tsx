import { lazy, Suspense } from 'react'
import { useLocation } from 'react-router'
import { useLocale, useT } from '../i18n/I18nProvider.tsx'
import { shellMessages } from '../i18n/shell.ts'
import { SectionTabs } from '../ui/kit/SectionTabs.tsx'
import {
  type Hub,
  hubLabel,
  leafCount,
  leafLabel,
  type NavCountValue,
  tabCount,
  tabLabel,
} from './hubs.ts'
import { configureHref } from './ModuleSheet.tsx'
import { useNav } from './nav.tsx'
import s from './Shell.module.css'
import { scopeSearch, useScope } from './scope.tsx'

// The «Настроить» menu (React Aria's menu) loads with the hub that has one.
const ConfigureMenu = lazy(() =>
  import('./ConfigureMenu.tsx').then((m) => ({ default: m.ConfigureMenu })),
)
const ConfigureLink = lazy(() =>
  import('./ConfigureMenu.tsx').then((m) => ({ default: m.ConfigureLink })),
)

const countProp = (v: NavCountValue) => (v === undefined || v === 0 || v === '' ? {} : { count: v })

// The tabs of the current hub (PLAN §2.2, shell/shell-home.html .tabs): one link per tab, each its
// own route, the current one aria-current; a tab that groups several modules (Анализ, Дела и
// сроки) gets a second, smaller row of its sections; the hub's configuration pages (money's rules
// and saved views) are its «Настроить» menu. The pages inside stay as they were (stage 2 changes
// only the shell), so a page keeps its own title below the tabs. Nothing shows for a hub of one
// tab: there is nothing to switch to.

export function HubTabs() {
  const t = useT(shellMessages)
  const { locale } = useLocale()
  const { scope } = useScope()
  const nav = useNav()
  const here = useLocation()
  const loc = nav.location
  if (!loc) return null
  // The member's own tabs (hidden modules left out); a hidden module's page still shows its hub.
  const hub: Hub = nav.hubs.find((h) => h.id === loc.hub.id) ?? loc.hub
  const search = scopeSearch(scope)
  const tab = loc.tab ? hub.tabs.find((x) => x.key === loc.tab?.key) : undefined
  // A hub whose own module draws «Настроить» as a drawer (money, plan) gets a button that opens
  // it; a tab another hub's module lends (money's forecast in «План и капитал») does not count.
  const drawer = [...hub.tabs.flatMap((x) => x.leaves), ...hub.settings]
    .map((l) => l.module)
    .find((m) => m.configure && m.hub === hub.id)?.configure
  // The part this page's button opens; none on a page the drawer does not configure.
  const part = drawer?.pages ? drawer.pages[here.pathname] : (drawer?.part ?? 'rules')
  const showTabs = hub.tabs.length > 1 || hub.settings.length > 0 || drawer !== undefined
  const sections = tab?.group && tab.leaves.length > 1 ? tab.leaves : []
  if (!showTabs && sections.length === 0) return null
  return (
    <div className={s.hubTabs} data-testid="hub-tabs">
      {showTabs && (
        <SectionTabs
          label={t('hub.sections', { hub: hubLabel(hub.id, locale) })}
          items={hub.tabs.map((x) => ({
            id: x.key,
            label: tabLabel(x, locale),
            to: { pathname: x.path, search },
            current: x.key === tab?.key,
            ...countProp(tabCount(x, nav.counts)),
            attn: true,
            testId: `hub-tab-${x.key}`,
          }))}
          end={
            drawer
              ? part !== undefined && (
                  <Suspense fallback={null}>
                    <ConfigureLink
                      label={t('hub.configure')}
                      href={configureHref(here.pathname, here.search, part)}
                    />
                  </Suspense>
                )
              : hub.settings.length > 0 && (
                  <Suspense fallback={null}>
                    <ConfigureMenu
                      label={t('hub.configure')}
                      items={hub.settings.map((leaf) => ({
                        id: leaf.key,
                        label: leafLabel(leaf, locale),
                        href: `${leaf.path}${search}`,
                      }))}
                    />
                  </Suspense>
                )
          }
        />
      )}
      {sections.length > 0 && (
        <SectionTabs
          size="sm"
          label={tab ? tabLabel(tab, locale) : ''}
          items={sections.map((leaf) => ({
            id: leaf.key,
            label: leafLabel(leaf, locale),
            to: { pathname: leaf.path, search },
            current: leaf.key === loc.leaf.key,
            ...countProp(leafCount(leaf, nav.counts)),
            testId: `hub-section-${leaf.key}`,
          }))}
        />
      )}
    </div>
  )
}
