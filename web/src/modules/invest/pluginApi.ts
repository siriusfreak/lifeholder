// The port a plugin's web folder reaches invest through (app/moduleBoundaries.ts isPluginPort): what
// the ibkr plugin's Settings card uses of the Flex connections that invest keeps (its RPC service,
// the connection states, the import errors' texts and the module's dictionary). Only this file;
// the rest of invest is invest's own.
export { importErrorText } from './ImportView.tsx'
export { messages } from './i18n.ts'
export { connectionName, InvestService, ibkrStatusName, useInvalidateInvest } from './queries.ts'
