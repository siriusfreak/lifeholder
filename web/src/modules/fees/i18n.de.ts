import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// German of messages (i18n.ts), loaded when German is first used.
export default {
  'page.title': 'Gebühren und versteckte Kosten',
  'page.lead':
    'Was der Haushalt in den letzten 12 Monaten an Banken, Karten, PayPal/Klarna, den Broker und Gläubiger gezahlt hat, aus Kontoauszügen, Schreiben und Abos. Währungsaufschläge werden mit dem EZB-Referenzkurs des Valutatags verglichen. Jede Zeile ist so sichtbar wie ihre Quelle: ein geteiltes Konto für beide, ein privates nur für seinen Inhaber.',
  'page.window': '{from} – {to}',
  'page.checked': 'Geprüft am {date}',
  loading: 'Wird geladen…',
  error: 'Konnte nicht geladen werden: {reason}',
  retry: 'Erneut versuchen',
  failed: 'Fehlgeschlagen: {reason}',
  'check.now': 'Jetzt prüfen',
  'check.queued': 'Prüfung eingereiht',
  'kpi.paid': 'In 12 Monaten gezahlt',
  'kpi.paidSub.one': '{count} Belastung',
  'kpi.paidSub.few': '{count} Belastungen',
  'kpi.paidSub.many': '{count} Belastungen',
  'kpi.estimated': 'Versteckte Kosten (Schätzung)',
  'kpi.estimatedSub': 'Preiserhöhungen und Ratenzuschlag',
  'kpi.claimed': 'In Mahnungen gefordert',
  'kpi.claimedSub': 'noch nicht bezahlt',
  'kpi.perMonth': 'Pro Monat',
  'hints.title': 'Was zu tun ist',
  'hints.empty': 'Noch nichts vorzuschlagen: keine nennenswerten Gebühren gefunden.',
  'hints.hidden': 'Ausgeblendete Hinweise ({count})',
  'hints.hide': 'Ausblenden',
  'hints.show': 'Wiederherstellen',
  'hints.task': 'Aufgabe erstellt',
  'hints.saving': 'Spart ≈ {amount} im Jahr',
  'hint.free_account':
    '{label}: {paid} Kontoführung: Wechseln Sie zu einem kostenlosen Konto oder einem günstigeren Kontomodell.',
  'hint.card_fee':
    '{label}: {paid} Kartengebühren: Lohnt sich die Karte? Es gibt kostenlose Karten.',
  'hint.fx_card':
    '{label}: {paid} für Fremdwährung (Auslandseinsatzentgelt und Aufschlag auf den EZB-Kurs): Zahlen Sie im Ausland mit einer Karte ohne Gebühren.',
  'hint.fx_card.alt':
    '{label}: {paid} für Fremdwährung: Zahlen Sie im Ausland mit „{alt}“, sie rechnet zum EZB-Kurs um.',
  'hint.paypal_fx':
    'PayPal: {paid} für Umrechnungen: Zahlen Sie in der Währung des Verkäufers und lassen Sie den Kartenherausgeber umrechnen.',
  'hint.atm':
    '{label}: {paid} für Bargeldabhebungen: Nutzen Sie die Automaten Ihrer Bank oder ihres Verbunds oder Bargeld an der Kasse.',
  'hint.payment':
    '{label}: {paid} Gebühren für PayPal/Klarna: Zahlen Sie per Überweisung oder Karte, Klarna-Rechnungen vor dem Fälligkeitstag.',
  'hint.return_debit':
    '{label}: {paid} Gebühren für Rücklastschriften: Halten Sie Geld für die Lastschriften bereit (siehe Prognose).',
  'hint.dunning':
    'Mahngebühren und Inkassokosten: {paid}: Prüfen Sie die Schreiben (schon bezahlt? überhöht?) und zahlen Sie pünktlich.',
  'hint.broker':
    '{label}: {paid} Brokergebühren: weniger, größere Orders, ein Sparplan oder ein günstigerer Broker.',
  'hint.price_rise':
    '{label} wurde teurer: +{saving} im Jahr: Prüfen Sie das Sonderkündigungsrecht und vergleichen Sie Angebote.',
  'hint.pay_yearly':
    '{label}: jährlich statt in Raten zahlen: Ratenzuschlag ≈ {saving} im Jahr (Schätzung).',
  'link.tax': 'Kontoführungspauschale in der Steuer',
  'link.dunning': 'Mahnungen',
  'link.subscription': 'Abo',
  'link.money': 'Umsätze',
  'link.invest': 'Geldanlagen',
  'tax.note':
    'Die Kontoführungspauschale von 16 € ist in der Steuererklärung bereits als Werbungskosten berücksichtigt (ohne Nachweis): Hier ist nichts hinzuzufügen.',
  'tax.link': '„Steuern“ öffnen',
  'cat.title': 'Nach Art',
  'acc.title': 'Nach Konto',
  'acc.shared': 'geteilt',
  'acc.dunning': 'Mahnungen und Inkasso',
  'items.title': 'Alle Gebühren',
  'items.empty': 'In den letzten 12 Monaten keine Gebühren gefunden.',
  'items.filtered': 'Nur „{kind}“',
  'items.clear': 'Alle anzeigen',
  'items.date': 'Datum',
  'items.broker.trade': 'Ordergebühr',
  'items.broker.fee': 'Brokergebühr',
  'items.kind': 'Art',
  'items.account': 'Konto',
  'items.who': 'An / wofür',
  'items.amount': 'Betrag',
  'items.estimated': 'Schätzung',
  'items.claimed': 'gefordert',
  'items.dismissed': 'keine Gebühr',
  'items.dismiss': 'Keine Gebühr',
  'items.restore': 'Wiederherstellen',
  'items.open': 'Öffnen',
  'items.fx': '{amount} {currency} · EZB {rate} ({date})',
  'items.fxBank': ' · Bank {rate}',
  'items.more': 'Mehr anzeigen ({count})',
  private: 'privat',
  'kind.account': 'Kontogebühren',
  'kind.card': 'Kartengebühren',
  'kind.fx': 'Auslandseinsatzentgelt',
  'kind.fx_markup': 'Aufschlag auf den EZB-Kurs',
  'kind.atm': 'Bargeldabhebungen',
  'kind.payment': 'PayPal / Klarna',
  'kind.return_debit': 'Rücklastschrift',
  'kind.dunning': 'Mahngebühren',
  'kind.broker': 'Broker',
  'kind.price_rise': 'Preiserhöhungen von Abos',
  'kind.instalment': 'Ratenzuschlag',
  'kind.other': 'Sonstige Belastungen',
} satisfies LocaleMessages<typeof messages>
