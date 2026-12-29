import { svcKey } from '../../api/rpcKeys.ts'
import { defineModule } from '../../app/module.ts'
import { IdentityService } from '../../gen/lifeholder/identity/v1/identity_pb.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'

export default defineModule({
  id: 'settings',
  requires: ['identity'],
  messages,
  navLabelKey: 'nav.title',
  icon: 'gear',
  hub: 'system',
  order: 10,
  path: '/system/settings',
  scope: 'household',
  routes: [
    {
      path: 'system/settings',
      lazy: async () => ({ Component: (await import('./SettingsPage.tsx')).SettingsPage }),
    },
    // Old links to a section as a path (/settings/notifications): its deep link.
    {
      path: 'system/settings/:section',
      lazy: async () => ({ Component: (await import('./SettingsPage.tsx')).SectionPathRedirect }),
    },
  ],
  // The cards belong to their modules (mail, finance, invest, …), which refresh them on their own
  // event kinds. The household card reads the current user (identity), which changes when either
  // member edits a household setting.
  eventKinds: { 'identity.household_updated': [svcKey(IdentityService)] },
  // Invites (H5, ADR 0008 §8) on Settings → Household, after the household panel.
  settings: [
    {
      id: 'invite',
      section: 'household',
      order: 10,
      load: async () => ({ default: (await import('./InviteMember.tsx')).InviteMember }),
    },
  ],
  // The names «Система → Источники» gives this module's units and jobs (syshealth/labels.ts).
  health: defineMessages({
    ru: {
      'area.history': 'История изменений',
      'area.notify': 'Уведомления',
    },
    en: {
      'area.history': 'Change history',
      'area.notify': 'Notifications',
    },
  }),
})
