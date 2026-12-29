import { defineModule } from '../../app/module.ts'
import { documentsRpcKey } from '../documents/keys.ts'
import { messages } from './i18n.ts'
import { registerShareWorker } from './register.ts'

// The phone's share target needs the worker before anything is shared: register it as soon as the
// app loads (production builds only; it caches nothing).
void registerShareWorker()

// «Снять и отправить» (ARCHITECTURE.md §9.59): files shared from the phone, camera captures with an
// edge crop, and the offline upload outbox.
export default defineModule({
  id: 'capture',
  requires: ['documents'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'camera',
  hub: 'inbox',
  order: 20,
  path: '/inbox/capture',
  scope: 'household',
  tabs: [{ id: 'capture', labelKey: 'hub.tab', path: '/inbox/capture' }],
  routes: [
    {
      path: 'inbox/capture',
      lazy: async () => ({ Component: (await import('./CapturePage.tsx')).CapturePage }),
    },
    // Reached only without the worker (the server redirects the share POST to /capture).
    {
      path: 'inbox/capture/share',
      lazy: async () => ({ Component: (await import('./CapturePage.tsx')).CapturePage }),
    },
  ],
  // Filed captures become documents; the page itself keeps no server state.
  eventKinds: {
    'document.*': [documentsRpcKey],
  },
})
