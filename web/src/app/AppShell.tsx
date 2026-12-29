import { createClient } from '@connectrpc/connect'
import { useTransport } from '@connectrpc/connect-query'
import { useCallback, useEffect } from 'react'
import { Outlet, useLocation, useNavigate } from 'react-router'
import { useLiveEvents } from '../api/events.ts'
import { IdentityService } from '../gen/lifeholder/identity/v1/identity_pb.ts'
import { useLocale, useT } from '../i18n/I18nProvider.tsx'
import { shellMessages } from '../i18n/shell.ts'
import { SearchPaletteProvider } from '../modules/search/SearchPalette.tsx'
import { KitRoot } from '../ui/kit/KitRoot.tsx'
import { AgentRunsProvider } from './agentRuns.tsx'
import { AssistantProvider } from './assistant.tsx'
import { DemoBanner } from './DemoBanner.tsx'
import { useShellDeps } from './deps.tsx'
import { HubTabs } from './HubTabs.tsx'
import { translateOpen } from './links.ts'
import { MobileNav } from './MobileNav.tsx'
import { ModuleSheet } from './ModuleSheet.tsx'
import { meLocale, useMe } from './me.ts'
import type { ModuleManifest } from './module.ts'
import { NavProvider } from './nav.tsx'
import { SetupGate } from './SetupGate.tsx'
import s from './Shell.module.css'
import { ShellHeader } from './ShellHeader.tsx'
import { Sidebar } from './Sidebar.tsx'
import { ScopeProvider } from './scope.tsx'
import { useEnabledModules } from './units.tsx'

// The shell v2 (design mock-up «shell-home»): the sidebar of hubs, the header,
// the current hub's tabs and the page; on a phone the one-row header and the bottom bar. Only the
// modules the server enables for the household are navigated to, counted and offered as sheets
// (app/units.tsx); the live events still map every module's kinds. A fresh installation's owner gets
// the first-run setup form instead until they chose the country pack (app/SetupGate.tsx).
export function AppShell({ modules }: { modules: readonly ModuleManifest[] }) {
  const enabled = useEnabledModules(modules)
  return (
    <ScopeProvider>
      <KitRoot>
        <SetupGate>
          <NavProvider modules={enabled}>
            <AssistantProvider>
              <AgentRunsProvider>
                <SearchPaletteProvider>
                  <div className={`app ${s.shell}`} data-testid="app-root">
                    <SkipLink />
                    <Sidebar />
                    <div className={s.column} data-shell-column="">
                      <DemoBanner />
                      <ShellHeader />
                      <main id="main" className="main" tabIndex={-1}>
                        <LiveStatusNotice modules={modules} />
                        <OpenParamAdapter />
                        <HubTabs />
                        <Outlet />
                      </main>
                    </div>
                    <MobileNav />
                    <ModuleSheet modules={enabled} />
                  </div>
                </SearchPaletteProvider>
              </AgentRunsProvider>
            </AssistantProvider>
          </NavProvider>
        </SetupGate>
      </KitRoot>
      <UserLocaleSync />
    </ScopeProvider>
  )
}

// ?open=<kind>:<id> (app/links.ts) on a page that does not read it yet becomes the page's own
// parameter (?tx=, ?task=), in place, so the link format is one for every record from today.
function OpenParamAdapter() {
  const { search, hash, state } = useLocation()
  const navigate = useNavigate()
  useEffect(() => {
    const target = translateOpen(search)
    if (target !== null) navigate(`${target}${hash}`, { replace: true, state })
  }, [search, hash, state, navigate])
  return null
}

function SkipLink() {
  const t = useT(shellMessages)
  return (
    <a className="skip-link" href="#main">
      {t('skip.toMain')}
    </a>
  )
}

// Applies users.locale once /api/identity/me answers (unless the user already switched in this session).
function UserLocaleSync() {
  const me = useMe()
  const { adoptUserLocale } = useLocale()
  const serverLocale = meLocale(me.data)
  useEffect(() => {
    if (serverLocale) adoptUserLocale(serverLocale)
  }, [serverLocale, adoptUserLocale])
  return null
}

function LiveStatusNotice({ modules }: { modules: readonly ModuleManifest[] }) {
  const t = useT(shellMessages)
  const transport = useTransport()
  const { createEventSource } = useShellDeps()
  const checkAuth = useCallback(
    () => createClient(IdentityService, transport).getMe({}),
    [transport],
  )
  const status = useLiveEvents({ sources: modules, createEventSource, checkAuth })
  if (status !== 'retrying') return null
  return (
    <div className="notice" role="status" data-testid="live-offline">
      {t('live.offline')}
    </div>
  )
}
