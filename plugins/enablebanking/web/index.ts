import { definePlugin } from '../../app/module.ts'

// The enablebanking plugin's web folder (ADR 0001 §10; the build copies plugins/enablebanking/web
// to web/src/plugins/enablebanking): its card on Settings → Connections, the caller's bank logins
// with their consents. It shows while the plugin is on, i.e. configured (ENABLEBANKING_APP_ID);
// without it statements come from file imports, which the accounts page says. The linking itself,
// its texts and the accounts page stay money's (modules/money/pluginApi.ts).
export default definePlugin({
  id: 'enablebanking',
  requires: ['enablebanking'],
  settings: [
    {
      id: 'banks',
      section: 'connections',
      order: 50,
      load: async () => ({ default: (await import('./BankSettingsCard.tsx')).BankSettingsCard }),
    },
  ],
})
