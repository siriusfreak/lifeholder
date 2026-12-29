import { defineMessages } from '../../../i18n/messages.ts'

// The words of Деньги's «⚙ Настроить» drawer: rules, saved views, merchants never guessed, the
// monthly review.
export const configureMessages = defineMessages({
  en: {
    title: 'Configure Money',
    'tabs.label': 'What to configure',
    'tab.rules': 'Rules',
    'tab.views': 'Views',
    'tab.noauto': 'No automatic categories',
    'tab.report': 'Monthly review',
    'views.hint': 'Saved filters of transactions and documents. Pinned ones show on Home.',
    'views.none': 'No saved views yet — save a filter under “Views”.',
    'views.bookings': 'Transactions',
    'views.documents': 'Documents',
    'views.shared': 'shared',
    'views.open': 'Open',
    'views.pin': 'Pin',
    'views.unpin': 'Unpin',
    'views.delete': 'Delete',
    'views.deleteTitle': 'Delete the view “{name}”?',
    'views.deleteText': 'The transactions and documents stay; only the filter goes.',
    'views.all': 'All views and search',
    'report.hint': 'The monthly review is under “Analysis”.',
    'report.task': 'Remind me on the 1st: a “Monthly review” task (in January, the year’s too)',
    'report.saved': 'Saved',
  },
  lazy: import.meta.glob('./messages.[a-z][a-z].ts', { import: 'default' }),
})
