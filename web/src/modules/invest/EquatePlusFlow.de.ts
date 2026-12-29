import type { LocaleMessages } from '../../i18n/messages.ts'
import type { eqpMessages } from './EquatePlusFlow.tsx'

// German of eqpMessages (EquatePlusFlow.tsx), loaded when German is first used.
export default {
  'eqp.loading': '„{file}“ wird gelesen…',
  'eqp.vestTitle': 'EquatePlus-Vesting · „{file}“',
  'eqp.transferTitle': 'Übertrag aus EquatePlus · „{file}“',
  'eqp.vestShares':
    '{shares} Aktien zu {price} {ccy}, Steuer laut Plan {tax} {ccy} ({grants} Zuteilungen)',
  'eqp.match': 'Passt zur Gehaltsabrechnung von {month}: Wert {value}.',
  'eqp.matchStc': 'Laut Gehaltsabrechnung für die Steuer verkauft: {stc}.',
  'eqp.noMatch':
    'Kein Vesting in Ihren Gehaltsabrechnungen passt. Geben Sie das Datum, die ISIN und an, wie die Steuer bezahlt wurde.',
  'eqp.ambiguous':
    'Mehrere Vestings in Gehaltsabrechnungen passen: Geben Sie das Vesting-Datum an.',
  'eqp.candidate': '{month}: {value} ({off} % Abweichung)',
  'eqp.date': 'Vesting-Datum',
  'eqp.transferDate': 'Datum des Übertrags',
  'eqp.source.given': 'Ihre Angabe',
  'eqp.source.plan': 'aus dem Plan',
  'eqp.source.lots': 'aus Ihren Posten dieses Vestings',
  'eqp.source.pattern': 'wie bei einem anderen Vesting, bitte prüfen',
  'eqp.source.broker': 'aus dem IBKR-Übertrag',
  'eqp.source.none': 'unbekannt, bitte angeben',
  'eqp.isin': 'ISIN',
  'eqp.taxPaid': 'Steuer',
  'eqp.taxPaid.sold': 'durch Verkauf von Aktien (Sell to Cover)',
  'eqp.taxPaid.payroll': 'aus dem Lohn, alle Aktien blieben',
  'eqp.sold': 'Für die Steuer verkauft: {n} Aktien',
  'eqp.value': 'Wert am Vesting-Tag: {value}, Steuer laut Plan {tax}',
  'eqp.note.vest_value_differs':
    'Die Gehaltsabrechnung bewertet die Aktien um mehr als 2 % anders als der Plan: Die Anschaffungskosten sind der Wert der Gehaltsabrechnung.',
  'eqp.note.basis_plan_price':
    'Für dieses Vesting wurde keine Gehaltsabrechnung gefunden: Die Anschaffungskosten sind der Preis des Plans, ohne Gehaltsabrechnung (EZB-Kurs des Vesting-Tags).',
  'eqp.note.vest_ambiguous':
    'Mehrere Gehaltsabrechnungen passen zu diesem Vesting: zum Preis des Plans gebucht, ohne Gehaltsabrechnung.',
  'eqp.note.vest_date_moved':
    'Ein früher aus einer anderen Datei gebuchtes Vesting wurde auf das Datum des Plans verschoben.',
  'eqp.note.vest_booked_elsewhere':
    'Das Vesting dieser Gehaltsabrechnung ist bereits aus einer anderen Datei mit anderen Aktien gebucht: übersprungen.',
  'eqp.note.vest_not_booked': 'Ein Vesting ohne Datum oder ISIN wurde übersprungen.',
  'eqp.note.currency_assumed': 'Der Export nennt keine Währung: als US-Dollar gelesen.',
  'eqp.note.no_rate': 'Kein EZB-Kurs für den Tag einer Order: Sie wurde übersprungen.',
  'eqp.basis': 'Anschaffungskosten: der Wert der Gehaltsabrechnung, {value}.',
  'eqp.basisPlan': 'Anschaffungskosten: der Preis des Plans, ohne Gehaltsabrechnung, {value}.',
  'eqp.saleEur': 'Für die Steuer zum Preis des Plans verkauft: {value}.',
  'eqp.bookedFrom':
    'Dieses Vesting ist bereits aus „{file}“ gebucht ({date}, {shares} Aktien): Es kann nicht doppelt gebucht werden.',
  'eqp.done.vestRow': '{date}: {shares} Aktien, Anschaffungskosten {basis}',
  'eqp.done.vestPlan': ' (Preis des Plans, ohne Gehaltsabrechnung)',
  'eqp.done.soldRow': ', {sold} für die Steuer verkauft für {sale}',
  'eqp.done.moved': ', Datum verschoben vom {from}',
  'eqp.done.transferRow': 'Übertrag {date}: {shares} Aktien',
  'eqp.done.transferDup': ' · bereits gebucht',
  'eqp.done.skipped': '{date}: {shares} Aktien, nicht gebucht',
  'eqp.error.booked': 'Dieses Vesting ist bereits aus „{file}“ gebucht',
  'eqp.note.tax_differs':
    'Die Steuer des Plans weicht um mehr als 2 % vom Sell to Cover der Gehaltsabrechnung ab.',
  'eqp.note.tax_from_payroll':
    'Die Gehaltsabrechnung hat die Steuer vom Lohn einbehalten: Dafür wurden keine Aktien verkauft, alle bleiben im Plan.',
  'eqp.note.tax_paid_overridden':
    'Sie haben entgegen der Gehaltsabrechnung gewählt, wie die Steuer bezahlt wurde.',
  'eqp.note.transfer_already_booked': 'Dieser Übertrag ist bereits gebucht (aus der Bestätigung).',
  'eqp.note.transfer_not_received':
    'Noch kein IBKR-Übertrag dieser Aktien: Er wird nach einer Synchronisierung verknüpft.',
  'eqp.transferShares': '{shares} Aktien · {name}',
  'eqp.receiving':
    'Eingegangen in {account} am {date}: eine Umbuchung zwischen Ihren Konten; die Posten stammen aus den Vestings.',
  'eqp.duplicate': 'Dieser Übertrag ist bereits gebucht: nichts Neues.',
  'eqp.book': 'Buchen',
  'eqp.cancel': 'Abbrechen',
  'eqp.done.vest': 'Vesting {date}: {shares} Aktien.',
  'eqp.done.sold': 'Für die Steuer verkauft: {sold}.',
  'eqp.done.transfer': 'Übertrag {date}: {shares} Aktien.',
  'eqp.done.linked': 'Mit dem IBKR-Übertrag verknüpft.',
} satisfies LocaleMessages<typeof eqpMessages>
