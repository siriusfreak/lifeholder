import type { LocaleMessages } from '../../i18n/messages.ts'
import type { inviteMessages } from './InviteMember.tsx'

// German of inviteMessages (InviteMember.tsx), loaded when German is first used.
export default {
  'invite.title': 'In den Haushalt einladen',
  'invite.hint':
    'Die eingeladene Person meldet sich mit dieser Adresse an (der Anmeldeanbieter muss sie bestätigen) und wird Mitglied. Hat der Haushalt andere Erwachsene, genehmigen sie die Einladung zuerst.',
  'invite.ownerOnly': 'Ein Mitglied mit der Rolle Eigentümer lädt ein.',
  'invite.email': 'E-Mail-Adresse',
  'invite.name': 'Name (optional)',
  'invite.send': 'Einladen',
  'invite.link': 'Einladungslink (wird einmal gezeigt): {link}',
  'invite.planned':
    'Die Einladung wartet auf die Genehmigung der anderen Mitglieder ({n}). Sie gilt, sobald sie zugestimmt haben.',
  'invite.done': 'Die Einladung ist bereit.',
  'invite.copy': 'Link kopieren',
  'invite.list': 'Einladungen',
  'invite.pending': '{email}: wartet auf Genehmigung',
  'invite.status.open': '{email}: offen bis {date}',
  'invite.status.accepted': '{email}: angenommen',
  'invite.status.revoked': '{email}: widerrufen',
  'invite.status.expired': '{email}: abgelaufen',
  'invite.revoke': 'Widerrufen',
  'invite.failed': 'Das hat nicht geklappt: {reason}',
} satisfies LocaleMessages<typeof inviteMessages>
