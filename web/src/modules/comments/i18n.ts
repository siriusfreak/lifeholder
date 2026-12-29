import { defineMessages } from '../../i18n/messages.ts'

// «Обсуждения» (ARCHITECTURE.md §9.63): every thread on bookings, documents and contracts, unread first.
export const messages = defineMessages({
  en: {
    'nav.title': 'Discussions',
    'page.title': 'Discussions',
    'page.lead':
      'Questions and comments on payments, documents and contracts. You discuss shared records together, private notes are yours alone; once a record is private again, your partner no longer sees its discussion.',
    'page.law':
      'A transaction either spouse concludes for the appropriate covering of the family’s everyday needs usually entitles and binds both, unless the circumstances indicate otherwise, and not while they live apart (§1357 Abs. 1, 3 BGB). This is context, not legal advice — but “what is this charge?” is worth settling together.',
    'filter.label': 'Show',
    'filter.all': 'All',
    'filter.forMe': 'For me',
    'filter.unread': 'Unread',
    'filter.mine': 'My questions',
    loading: 'Loading…',
    error: 'Could not load: {reason}',
    empty: 'No discussions yet. Open a payment, document or contract and leave a comment.',
    emptyFilter: 'Nothing here.',
    you: 'You',
    partner: 'Your partner',
    unread: 'new: {n}',
    count: 'comments: {n}',
    mentioned: 'you were mentioned',
    'forMe.question': '{asker} asks you',
    'forMe.review': '{asker} asks you to review',
    'byMe.question': 'waiting for {assignee}',
    'byMe.review': 'in review: {assignee}',
    resolved: 'sorted out',
    private: 'private',
    'kind.transaction': 'Payment',
    'kind.document': 'Document',
    'kind.subscription': 'Contract',
    open: 'Open',
  },
  // Navigation and tab labels, in the main bundle in every locale; the rest loads on use.
  eager: import.meta.glob('./i18n.nav.[a-z][a-z].ts', { eager: true, import: 'default' }),
  lazy: import.meta.glob('./i18n.[a-z][a-z].ts', { import: 'default' }),
})
