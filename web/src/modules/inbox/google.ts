import { enumName } from '../../api/restShape.ts'
import { Capability, CapabilitySchema } from '../../gen/lifeholder/mail/v1/mail_pb.ts'

// The Google connection of «Система → Настройки» (lifeholder.mail.v1, the caller's own): what it
// may be granted, by the names the consent link and the messages use.

export type CapabilityName = 'gmail' | 'drive' | 'calendar'

export const CAPABILITIES: readonly CapabilityName[] = ['gmail', 'drive', 'calendar']

export const capabilityName = (c: Capability) =>
  (enumName(CapabilitySchema, c) || 'gmail') as CapabilityName

export { Capability }

// The consent flow is a top-level navigation (Google's screen, then /api/google/callback), not a
// fetch; the server answers with a redirect.
export function connectGoogleHref(caps: readonly CapabilityName[]): string {
  return `/api/google/connect?scopes=${caps.join(',')}`
}
