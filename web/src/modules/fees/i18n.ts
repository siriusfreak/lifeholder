import { defineMessages } from '../../i18n/messages.ts'

// «Комиссии»: the fee audit of the last 12 months (§9.46). German banking terms (Kontoführung,
// Auslandseinsatzentgelt, Rücklastschrift, Mahngebühren, Ratenzuschlag, Sonderkündigungsrecht,
// Kontoführungspauschale, Werbungskosten) stay German in both languages (§9.8).
export const messages = defineMessages({
  en: {
    'nav.title': 'Fees',
    'page.title': 'Fees and hidden costs',
    'page.lead':
      'What the household paid banks, cards, PayPal/Klarna, the broker and creditors over the last 12 months — from statements, letters and subscriptions. Currency markups are compared with the ECB reference rate of the value day. Each row is visible like its source: a shared account to both, a private one to its owner only.',
    'page.window': '{from} — {to}',
    'page.checked': 'Checked {date}',
    loading: 'Loading…',
    error: 'Could not load: {reason}',
    retry: 'Retry',
    failed: 'Failed: {reason}',
    'check.now': 'Check now',
    'check.queued': 'Check queued',

    'kpi.paid': 'Paid in 12 months',
    'kpi.paidSub.one': '{count} charge',
    'kpi.paidSub.few': '{count} charges',
    'kpi.paidSub.many': '{count} charges',
    'kpi.estimated': 'Hidden costs (estimate)',
    'kpi.estimatedSub': 'price rises and Ratenzuschlag',
    'kpi.claimed': 'Claimed in Mahnungen',
    'kpi.claimedSub': 'not paid yet',
    'kpi.perMonth': 'Per month',

    'hints.title': 'What to do',
    'hints.empty': 'Nothing to suggest yet — no sizeable fees found.',
    'hints.hidden': 'Hidden hints ({count})',
    'hints.hide': 'Hide',
    'hints.show': 'Restore',
    'hints.task': 'To-do created',
    'hints.saving': 'Saves ≈ {amount} a year',
    'hint.free_account':
      '{label}: {paid} Kontoführung — switch to a free account or a cheaper Kontomodell.',
    'hint.card_fee': '{label}: {paid} card fees — is the card worth it? Free cards exist.',
    'hint.fx_card':
      '{label}: {paid} for foreign currency (Auslandseinsatzentgelt and markup on the ECB rate) — pay abroad with a card without fees.',
    'hint.fx_card.alt':
      '{label}: {paid} for foreign currency — pay abroad with «{alt}»: it converts at the ECB rate.',
    'hint.paypal_fx':
      "PayPal: {paid} on conversions — pay in the seller's currency and let the card issuer convert.",
    'hint.atm':
      "{label}: {paid} for cash withdrawals — use your bank's or its group's ATMs or cash at the till.",
    'hint.payment':
      '{label}: {paid} PayPal/Klarna fees — pay by transfer or card, Klarna invoices before the due day.',
    'hint.return_debit':
      '{label}: {paid} in Rücklastschrift fees — keep money for the direct debits (see the forecast).',
    'hint.dunning':
      'Mahngebühren and Inkassokosten: {paid} — check the letters (paid already? excessive?) and pay on time.',
    'hint.broker':
      '{label}: {paid} broker fees — fewer, larger orders, a Sparplan or a cheaper broker.',
    'hint.price_rise':
      '{label} got dearer: +{saving} a year — check the Sonderkündigungsrecht and compare offers.',
    'hint.pay_yearly':
      '{label}: pay yearly instead of in instalments — Ratenzuschlag ≈ {saving} a year (estimate).',
    'link.tax': 'Kontoführungspauschale in tax',
    'link.dunning': 'Mahnungen',
    'link.subscription': 'Subscription',
    'link.money': 'Transactions',
    'link.invest': 'Investments',
    'tax.note':
      'The 16 € Kontoführungspauschale is already counted in the tax return as Werbungskosten (no proof needed) — nothing to add here.',
    'tax.link': 'Open «Tax»',

    'cat.title': 'By kind',
    'acc.title': 'By account',
    'acc.shared': 'shared',
    'acc.dunning': 'Mahnungen and Inkasso',
    'items.title': 'All fees',
    'items.empty': 'No fees found in the last 12 months.',
    'items.filtered': 'Only «{kind}»',
    'items.clear': 'Show all',
    'items.date': 'Date',
    'items.broker.trade': 'Trade fee',
    'items.broker.fee': 'Broker fee',
    'items.kind': 'Kind',
    'items.account': 'Account',
    'items.who': 'To / what',
    'items.amount': 'Amount',
    'items.estimated': 'estimate',
    'items.claimed': 'claimed',
    'items.dismissed': 'not a fee',
    'items.dismiss': 'Not a fee',
    'items.restore': 'Restore',
    'items.open': 'Open',
    'items.fx': '{amount} {currency} · ECB {rate} ({date})',
    'items.fxBank': ' · bank {rate}',
    'items.more': 'Show more ({count})',
    private: 'private',

    'kind.account': 'Account fees',
    'kind.card': 'Card fees',
    'kind.fx': 'Auslandseinsatzentgelt',
    'kind.fx_markup': 'Markup on the ECB rate',
    'kind.atm': 'Cash withdrawals',
    'kind.payment': 'PayPal / Klarna',
    'kind.return_debit': 'Rücklastschrift',
    'kind.dunning': 'Mahngebühren',
    'kind.broker': 'Broker',
    'kind.price_rise': 'Subscription price rises',
    'kind.instalment': 'Ratenzuschlag',
    'kind.other': 'Other charges',
  },
  // Navigation and tab labels, in the main bundle in every locale; the rest loads on use.
  eager: import.meta.glob('./i18n.nav.[a-z][a-z].ts', { eager: true, import: 'default' }),
  lazy: import.meta.glob('./i18n.[a-z][a-z].ts', { import: 'default' }),
})
