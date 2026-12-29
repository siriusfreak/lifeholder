import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// German of messages (i18n.ts), loaded with the page.
export default {
  'page.title': 'Das niederländische Paket',
  'page.lead':
    'Was lifeholder für diesen Haushalt über die Niederlande weiß und was es noch nicht weiß.',
  household: 'Dieser Haushalt: Land {country}, Region {region}, Zeitzone {zone}.',
  'disclaimer.title': 'Keine Beratung',
  disclaimer:
    'lifeholder hilft Ihnen, die Unterlagen Ihres eigenen Haushalts zu führen. Es ist keine Steuer-, Rechts- oder Finanzberatung, und kein Berater hat geprüft, was es zeigt. Niederländische Werte mit „zu prüfen“ hat noch kein zweiter Prüfer kontrolliert. Prüfen Sie die amtlichen Quellen (Belastingdienst, Rijksoverheid), bevor Sie handeln.',
  'disclaimer.original': 'Auf Niederländisch',
  'covers.title': 'Was das Paket abdeckt',
  'covers.deadlines':
    'Fristen nach der Algemene termijnenwet: Eine Frist, die an einem Samstag, Sonntag, allgemeinen Feiertag oder einem gleichgestellten Tag endet, verschiebt sich auf den nächsten Werktag; ein bezwaar läuft sechs Wochen.',
  'covers.contracts':
    'Verbraucherverträge nach der Wet van Dam: Nach der ersten Laufzeit läuft ein Vertrag unbefristet weiter und ist jederzeit mit höchstens einem Monat Frist kündbar.',
  'covers.banks':
    'Kontoauszüge: ING (CSV), ABN AMRO (TAB und MT940), Rabobank (CSV); CAMT.053 jeder Bank. Die Bankanbindung über Enable Banking listet niederländische Banken.',
  'covers.search': 'Die Suche versteht Niederländisch: „aanslagen“ findet einen „aanslag“.',
  'covers.data':
    'Niederländische Kategorien, Händler, Gebühren, Aufgabenvorlagen, Fallschritte, erste Schritte im Notfall und Aufbewahrungsfristen.',
  'gaps.title': 'Noch nicht',
  'gaps.tax':
    'Niederländische Einkommensteuer: Die Steuerseiten antworten, dass für diesen Haushalt kein Steuersystem gilt, bis das niederländische Steuermodul kommt.',
  'gaps.more':
    'Niederländische Gehaltsabrechnungen, Zuschüsse (toeslagen), Krankenversicherung, Miet- und Mahnrecht, PostNL-Sendungsverfolgung und eine niederländische Oberfläche.',
  'verify.title': 'Zu prüfen',
  'verify.body':
    'Jeder niederländische Wert (Feiertage, Bankformate, Fristen) nennt seine Quelle und ist „zu prüfen“ markiert, bis ein zweiter Prüfer ihn kontrolliert hat.',
} satisfies LocaleMessages<typeof messages>
