import { definePlugin } from '../../app/module.ts'

// The ibkr plugin's web folder (ADR 0001 §10; the build copies plugins/ibkr/web to
// web/src/plugins/ibkr): its card on Settings → Connections, the caller's IBKR Flex logins (and,
// until traderepublic brings a card of its own, the line on how Trade Republic files get in).
// The connections, their sync and every RPC stay invest's (modules/invest/pluginApi.ts).
export default definePlugin({
  id: 'ibkr',
  requires: ['ibkr'],
  settings: [
    {
      id: 'brokers',
      section: 'connections',
      order: 60,
      load: async () => ({
        default: (await import('./BrokerSettingsCard.tsx')).BrokerSettingsCard,
      }),
    },
  ],
})
