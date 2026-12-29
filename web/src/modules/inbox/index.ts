import { serviceKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'
import { mailRpcKey } from './keys.ts'
import { useTriageCount } from './navCount.ts'

const mailPage = async () => ({ Component: (await import('./MailPage.tsx')).MailPage })

// «Входящие» (PLAN §2.2: Почта · Захват · Не распознано · Решения): this module is the mail tab
// (papers/inbox-mail.html) and the hub's decisions (papers/inbox-decisions.html); «Захват» is
// capture's, «Не распознано» unparsed's. The old paths of the mail's lists (/inbox/receipts,
// /inbox/all) and of the parcels (/inbox/shipments) still answer: MailPage rewrites them.
export default defineModule({
  id: 'inbox',
  requires: ['mail'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'mail',
  hub: 'inbox',
  order: 10,
  path: '/inbox',
  // The mail lists are private; MailPage switches the header to scoped for what was found in the
  // mail (receipts, orders, offers, invoices), which its owner may share.
  scope: 'private',
  tabs: [
    { id: 'mail', labelKey: 'hub.mail', path: '/inbox', end: true, count: true, order: 10 },
    {
      id: 'decisions',
      labelKey: 'hub.decisions',
      path: '/inbox/decisions',
      order: 40,
      scope: 'household',
    },
  ],
  routes: [
    { path: 'inbox', lazy: mailPage },
    ...['receipts', 'orders', 'offers', 'invoices', 'all', 'triage', 'shipments'].map((path) => ({
      path: `inbox/${path}`,
      lazy: mailPage,
    })),
    // A link in a mail's HTML opens here in a new tab and asks first (MailBody.tsx).
    {
      path: 'inbox/link',
      lazy: async () => ({ Component: (await import('./MailLinkPage.tsx')).MailLinkPage }),
    },
    {
      path: 'inbox/decisions',
      lazy: async () => ({ Component: (await import('./DecisionsPage.tsx')).DecisionsPage }),
    },
  ],
  // mail.* covers emails, extracted entities and the Google connection (the Settings card too);
  // the bank chips of receipts follow finance.
  eventKinds: {
    'mail.*': [mailRpcKey],
    'finance.*': [serviceKey('lifeholder.finance.v1.ReceiptService')],
    'actions.*': [serviceKey('lifeholder.actions.v1.ActionsService')],
  },
  useNavCount: useTriageCount,
  // The Google connection on Settings → Connections.
  settings: [
    {
      id: 'google',
      section: 'connections',
      order: 10,
      load: async () => ({
        default: (await import('./GoogleSettingsCard.tsx')).GoogleSettingsCard,
      }),
    },
  ],
  // How the decision queue («Нужно решить») titles this module's plans.
  decisionKinds: {
    'gmail.label': { titleKey: 'decision.mailLabel', icon: 'tag' },
    'gmail.archive': { titleKey: 'decision.mailArchive', icon: 'archive' },
  },
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: {
      'area.gmail': 'Gmail',
      'area.mail': 'Почта',
      'job.gmail.label': 'Gmail: ярлыки',
      'job.mail.attachment': 'Почта: вложение',
      'job.mail.backfill': 'Почта: загрузка старых писем',
      'job.mail.classify': 'Почта: разбор письма',
      'job.mail.extend_history': 'Почта: загрузка истории',
      'job.mail.sync_account': 'Почта: синхронизация',
      'job.mail.sync_all': 'Почта: опрос всех ящиков',
    },
    en: {
      'area.gmail': 'Gmail',
      'area.mail': 'Mail',
      'job.gmail.label': 'Gmail: labels',
      'job.mail.attachment': 'Mail: attachment',
      'job.mail.backfill': 'Mail: load older mail',
      'job.mail.classify': 'Mail: read a message',
      'job.mail.extend_history': 'Mail: load history',
      'job.mail.sync_account': 'Mail: sync',
      'job.mail.sync_all': 'Mail: poll every mailbox',
    },
  }),
})
