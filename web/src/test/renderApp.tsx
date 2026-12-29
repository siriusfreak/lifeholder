import type { Transport } from '@connectrpc/connect'
import { QueryClient } from '@tanstack/react-query'
import { render } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createMemoryRouter, type RouteObject } from 'react-router'
import { beforeAll, vi } from 'vitest'
import type { EventSourceFactory } from '../api/events.ts'
import type { Uploader } from '../api/upload.ts'
import { App } from '../app/App.tsx'
import type { ModuleManifest } from '../app/module.ts'
import { buildRoutes } from '../app/routes.tsx'
import type { Locale } from '../i18n/messages.ts'
import { modules as realModules } from '../modules/registry.ts'
import { meInEnglish } from './identity.ts'
import { createTestTransport } from './transport.ts'

export interface RenderAppOptions {
  path?: string
  modules?: readonly ModuleManifest[]
  // The RPC API; defaults to an in-memory server with no services (every call is Unimplemented).
  transport?: Transport
  // The transport of the UI language switch (App's keepaliveTransport).
  keepaliveTransport?: Transport
  locale?: Locale
  createEventSource?: EventSourceFactory
  upload?: Uploader
}

// Module pages are `lazy` route chunks. In vitest the first import of a chunk transforms the page
// and everything it imports on demand, inside the first test of a file and inside that test's
// findBy window (1 s); under CPU load (parallel workers, go test next door) that loses the race and
// the first test of a file fails with "Unable to find an element". Resolving every chunk before the
// file's tests leaves only the render itself inside the wait. Importing this file registers the hook.
async function preloadLazyRoutes(routes: readonly RouteObject[]): Promise<void> {
  await Promise.all(
    routes.map(async (r) => {
      if (typeof r.lazy === 'function') {
        await r.lazy()
      } else if (r.lazy) {
        await Promise.all(Object.values(r.lazy).map((load) => (load as () => unknown)?.()))
      }
      if (r.children) await preloadLazyRoutes(r.children)
    }),
  )
}

beforeAll(() => preloadLazyRoutes(buildRoutes(realModules)))

// Renders the real App (all providers) on a memory router; HTTP goes to MSW unless api is given,
// RPCs to createTestTransport (test/transport.ts).
export function renderApp(opts: RenderAppOptions = {}) {
  // The profile stores the language the test renders in, so the shell does not adopt another.
  if (opts.locale === 'en') meInEnglish()
  const reload = vi.fn()
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const router = createMemoryRouter(buildRoutes(opts.modules ?? realModules), {
    initialEntries: [opts.path ?? '/'],
  })
  const user = userEvent.setup()
  const view = render(
    <App
      queryClient={queryClient}
      transport={opts.transport ?? createTestTransport()}
      keepaliveTransport={opts.keepaliveTransport}
      router={router}
      initialLocale={opts.locale ?? 'ru'}
      createEventSource={opts.createEventSource}
      upload={opts.upload}
    />,
  )
  return { ...view, router, queryClient, reload, user }
}
