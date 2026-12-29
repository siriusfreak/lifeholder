import { defineMessages } from '../../../i18n/messages.ts'

// Calm mode in the notifications card: muted kinds, suggestions, the one-tap mute from a push.
export const mutesMessages = defineMessages({
  en: {
    'mutes.title': 'Calmer',
    'mutes.intro':
      'Notifications about one cause (say, one failed debit) arrive as one message. Muted kinds are not pushed any more — the to-dos stay in the lists, the digest and the calendar.',
    'mutes.none': 'Nothing is muted.',
    'mutes.suggest': 'You dismissed the last {n} of these without doing them — stop pushing them?',
    'mutes.mute': 'Mute',
    'mutes.decline': 'Keep',
    'mutes.unmute': 'Push again',
    'mutes.forget': 'Forget the choice',
    'mutes.muted': 'muted',
    'mutes.declined': 'kept',
    'mutes.example': 'e.g. {label}',
    'mutes.confirm': 'Stop pushing “{kind}”?',
    'mutes.cancel': 'Cancel',
    'mutes.done': 'Done: “{kind}” is muted.',
    'kind.task': 'New to-dos',
    'kind.task.user': 'To-dos your spouse added',
    'kind.task.action': 'To-dos from rules and chat',
    'kind.taskOf': 'To-dos: {name}',
    'kind.tax.deadline_upcoming': 'Tax deadlines',
    'kind.finance.consent_expiring': 'Bank consent expires',
    'kind.subscription.cancellation_due': 'Last day to cancel a subscription',
    'kind.subscription.price_changed': 'Subscription price went up',
    'kind.subscription.charge_missing': 'Expected charge missing',
    'kind.subscription.charged_twice': 'Charged twice',
    'log.merged': 'merged',
    'log.muted': 'muted',
  },
  lazy: import.meta.glob('./mutesI18n.[a-z][a-z].ts', { import: 'default' }),
})
