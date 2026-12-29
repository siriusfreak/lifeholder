import type { Transport } from '@connectrpc/connect'
import type { ReactElement } from 'react'
import { defineModule } from '../../../app/module.ts'
import type { Locale } from '../../../i18n/messages.ts'
import { renderApp } from '../../../test/renderApp.tsx'
import { messages } from '../i18n.ts'

// The settings sections belong on pages other modules own (Settings, Система → Агенты), which are
// rewritten on their own; a test mounts one section on a route of its own inside the real app
// shell, at the Settings page's address.
export function renderSection(
  element: ReactElement,
  opts: { transport: Transport; path?: string; locale?: Locale },
) {
  const section = defineModule({
    id: 'settings',
    messages,
    navLabelKey: 'nav.title',
    icon: 'gear',
    hub: 'system',
    order: 10,
    path: '/system/settings',
    scope: 'household',
    routes: [{ path: 'system/settings', element }],
    eventKinds: {},
  })
  return renderApp({
    path: opts.path ?? '/system/settings',
    modules: [section],
    transport: opts.transport,
    ...(opts.locale ? { locale: opts.locale } : {}),
  })
}
