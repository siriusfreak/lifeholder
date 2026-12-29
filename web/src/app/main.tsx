import '../styles/tokens.css'
import '../styles/base.css'
import '../styles/components.css'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { createBrowserRouter } from 'react-router'
import { loadAuthConfig } from '../api/authConfig.ts'
import { browserEventSource } from '../api/events.ts'
import { createTransport } from '../api/transport.ts'
import { browserUploader } from '../api/upload.ts'
import { detectLocale } from '../i18n/I18nProvider.tsx'
import { modules } from '../modules/registry.ts'
import { App } from './App.tsx'
import { createQueryClient } from './queryClient.ts'
import { buildRoutes } from './routes.tsx'
import { queryUnitGate } from './units.tsx'

// Composition root of the SPA: the only place that touches real browser globals.
const rootEl = document.getElementById('root')
if (!rootEl) {
  throw new Error('#root element missing in index.html')
}

const locale = detectLocale()
document.documentElement.lang = locale
// How people sign in (proxy, the app's own login, dev): the 401 handling and «Sign out» read it.
void loadAuthConfig()

const queryClient = createQueryClient()
const transport = createTransport()
// The router is built at once, with every module's routes; a module route asks GetMe (the shell's
// own query) whether its module is enabled before it fetches its chunk (app/units.tsx).
const router = createBrowserRouter(
  buildRoutes(modules, { gate: queryUnitGate(queryClient, transport) }),
)

createRoot(rootEl).render(
  <StrictMode>
    <App
      queryClient={queryClient}
      transport={transport}
      keepaliveTransport={createTransport({ keepalive: true })}
      router={router}
      initialLocale={locale}
      createEventSource={browserEventSource}
      upload={browserUploader}
    />
  </StrictMode>,
)
