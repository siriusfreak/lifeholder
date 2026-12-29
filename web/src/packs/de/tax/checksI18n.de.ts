import type { LocaleMessages } from '../../../i18n/messages.ts'
import type { checksMessages } from './checksI18n.ts'

// German of checksMessages (checksI18n.ts), loaded when German is first used.
export default {
  'ck.error': 'Die Prüfungen konnten nicht geladen werden: {reason}',
  'ck.shared': 'geteilt',
  'ck.private': 'privat',
  'ck.section': 'Prüfungen des Jahres',
  'ck.bav.title': 'bAV: Zuschuss des Arbeitgebers',
  'ck.bav.intro':
    'Bei einer Entgeltumwandlung in eine Direktversicherung, Pensionskasse oder einen Pensionsfonds legt der Arbeitgeber 15 % dazu, soweit er dabei Sozialversicherung spart (§1a Abs. 1a BetrAVG; nicht für eine Unterstützungskasse oder Direktzusage). Unter etwa 20 % hält die Verbraucherzentrale eine bAV selten für lohnend.',
  'ck.bav.empty': 'Die Gehaltsabrechnungen dieses Jahres zeigen keine Entgeltumwandlung.',
  'ck.bav.conversion': 'Entgeltumwandlung',
  'ck.bav.employer': 'Arbeitgeber',
  'ck.bav.due': 'Gesetzliches Minimum',
  'ck.bav.ratio': 'Anteil des Arbeitgebers',
  'ck.bav.months': '{n} Monate',
  'ck.bav.status.ok': 'in Ordnung',
  'ck.bav.status.low': 'unter 20 %',
  'ck.bav.status.below': 'unter 15 %',
  'ck.bav.status.none': 'kein Zuschuss in den Abrechnungen',
  'ck.bav.status.no_savings': 'über der BBG: keine Pflicht',
  'ck.fb.title': 'Lohnsteuer-Ermäßigung (Freibetrag §39a)',
  'ck.fb.intro.current':
    'Nach den Zahlen von {base} ein Freibetrag für {target}: auf die restlichen Monate verteilt, wenn bis {deadline} beantragt.',
  'ck.fb.intro.next':
    'Sieht {target} aus wie {base}: Der Freibetrag für {target} kann vom {opens} bis {deadline} beantragt werden; ein im Januar beantragter gilt ab dem 1. Januar.',
  'ck.fb.none':
    'Derzeit kein Freibetrag hochgerechnet: Ab dem 1. November zeigt das hier das nächste Jahr, bis zum 30. November das laufende.',
  'ck.fb.person': 'Person',
  'ck.fb.wk': 'Werbungskosten über dem Pauschbetrag',
  'ck.fb.share': 'Anteil an gemeinsamen Posten',
  'ck.fb.total': 'Freibetrag',
  'ck.fb.net': '≈ netto im Monat',
  'ck.fb.parts': 'Gemeinsam: Sonderausgaben {sa}, agB {agb}, 4 × §35a {c35a}',
  'ck.fb.test': 'Antragsgrenze: {sum} von {limit}',
  'ck.fb.eligible': 'erreicht',
  'ck.fb.notEligible': 'nicht erreicht',
  'ck.fb.mandatory':
    'Ein Freibetrag macht die Erklärung für dieses Jahr zur Pflicht (§46 Abs. 2 Nr. 4 EStG).',
  'ck.fsa.title': 'Freistellungsaufträge',
  'ck.fsa.intro.joint':
    'Sparer-Pauschbetrag {limit} für das Paar: Ein gemeinsamer Freistellungsauftrag je Bank deckt die Konten beider Ehegatten. Vorschlag nach den Erträgen dieses Jahres.',
  'ck.fsa.intro.single':
    'Sparer-Pauschbetrag {limit}: Vorschlag nach den Erträgen dieses Jahres bei jeder Bank.',
  'ck.fsa.empty': 'Keine Kapitalerträge bei deutschen Banken.',
  'ck.fsa.broker': 'Bank / Broker',
  'ck.fsa.income': 'Erträge',
  'ck.fsa.used': 'Genutzt',
  'ck.fsa.withheld': 'Einbehalten',
  'ck.fsa.proposed': 'Vorschlag',
  'ck.fsa.change':
    'Eine Neuverteilung lohnt sich: Eine Bank hat Steuer einbehalten, obwohl die Grenze nicht ausgeschöpft ist.',
  'ck.fsa.foreign':
    'Erträge bei ausländischen Brokern ({amount}) deckt kein Freistellungsauftrag: Sie gehören in die Anlage KAP.',
  'ck.kist.title': 'Kirchensteuer',
  'ck.kist.withheld':
    '{person}: {wage} vom Lohn und {capital} von Kapitalerträgen einbehalten, obwohl die Konfession {set} ist. Prüfen Sie den Eintrag beim Bürgeramt (ELStAM) oder setzen Sie die Konfession.',
  'ck.kist.notWithheld':
    '{person}: Eine Konfession ist gesetzt, aber vom Lohn wird keine Kirchensteuer einbehalten: Das Finanzamt setzt sie im Bescheid fest.',
  'ck.kist.set': 'auf „keine“ gesetzt',
  'ck.kist.unset': 'nicht gesetzt',
  'ck.kist.ok': 'Die Kirchensteuer passt zu den Einstellungen der Konfession.',
  'ck.elster.title': 'ELSTER-Postfach',
  'ck.elster.intro':
    'Ein Bescheid in ELSTER gilt am vierten Tag nach der Bereitstellung als bekannt gegeben (§122a Abs. 4 AO), geöffnet oder nicht. Hier erscheint nur Ihre eigene Post.',
  'ck.elster.empty': 'In den letzten Wochen keine ELSTER-Post über einen neuen Bescheid.',
  'ck.elster.provided': 'Bereitgestellt am {date}',
  'ck.elster.year': 'für {year}',
  'ck.elster.bekanntgabe': 'Bekanntgabe',
  'ck.elster.appeal': 'Einspruch bis',
  'ck.elster.matched': 'PDF hochgeladen: siehe „Bescheid“',
  'ck.elster.missing': 'Laden Sie das PDF herunter und unter Dokumente hoch',
  'ck.elster.closed': 'Frist abgelaufen',
} satisfies LocaleMessages<typeof checksMessages>
