import { serviceKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'

// «Поделиться» (share bundles with expiry, ARCHITECTURE.md §9.45): documents and summaries for one
// external party behind a read-only link with expiry, optional PIN, watermark and access log. Not a
// tab of its own (PLAN §2.2): «Поделиться…» is an action of a document, of the documents' selection
// and of the Notfallordner, and the links made are a subpage of «Документы»
// (/papers/documents/links, which the documents tab owns by its path).
// lifeholder.share.v1 by name: the manifest is in the main bundle, the generated code loads with
// the page and the drawer.
const shareRpcKey = serviceKey('lifeholder.share.v1.ShareService')

export default defineModule({
  id: 'share',
  requires: ['share'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'link',
  hub: 'papers',
  order: 11,
  path: '/papers/documents/links',
  scope: 'household',
  tabs: [],
  routes: [
    {
      path: 'papers/documents/links',
      lazy: async () => ({ Component: (await import('./SharePage.tsx')).SharePage }),
    },
  ],
  // share.* covers bundles and their access (counters, log); documents change the picker and availability.
  eventKinds: {
    'share.*': [shareRpcKey],
    'document.*': [shareRpcKey],
  },
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: { 'area.share': 'Ссылки' },
    en: { 'area.share': 'Shared links' },
  }),
})
