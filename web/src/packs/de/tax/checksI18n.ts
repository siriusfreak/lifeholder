import { defineMessages } from '../../../i18n/messages.ts'

// Texts of the «Проверки» tab (§9.64). German legal terms stay German in both languages.
export const checksMessages = defineMessages({
  en: {
    'ck.error': 'Could not load the checks: {reason}',
    'ck.shared': 'shared',
    'ck.private': 'private',
    'ck.section': 'Checks of the year',
    'ck.bav.title': 'bAV: employer subsidy',
    'ck.bav.intro':
      'With an Entgeltumwandlung into a Direktversicherung, Pensionskasse or Pensionsfonds the employer adds 15 % while it saves social insurance on it (§1a Abs. 1a BetrAVG; not for an Unterstützungskasse or Direktzusage). Below about 20 % the Verbraucherzentrale finds a bAV rarely worth it.',
    'ck.bav.empty': "This year's payslips show no Entgeltumwandlung.",
    'ck.bav.conversion': 'Entgeltumwandlung',
    'ck.bav.employer': 'Employer',
    'ck.bav.due': 'Legal minimum',
    'ck.bav.ratio': "Employer's share",
    'ck.bav.months': '{n} months',
    'ck.bav.status.ok': 'fine',
    'ck.bav.status.low': 'below 20 %',
    'ck.bav.status.below': 'below 15 %',
    'ck.bav.status.none': 'no subsidy on the payslips',
    'ck.bav.status.no_savings': 'above the BBG — no duty',
    'ck.fb.title': 'Lohnsteuer-Ermäßigung (Freibetrag §39a)',
    'ck.fb.intro.current':
      'On the {base} figures, a Freibetrag for {target}: spread over the remaining months when filed by {deadline}.',
    'ck.fb.intro.next':
      'If {target} looks like {base}: the Freibetrag for {target} can be filed from {opens} to {deadline}; one filed in January applies from 1 January.',
    'ck.fb.none':
      'No Freibetrag projected now: from 1 November this shows next year, until 30 November the running year.',
    'ck.fb.person': 'Person',
    'ck.fb.wk': 'Werbungskosten above the Pauschbetrag',
    'ck.fb.share': 'Share of joint items',
    'ck.fb.total': 'Freibetrag',
    'ck.fb.net': '≈ net a month',
    'ck.fb.parts': 'Joint: Sonderausgaben {sa}, agB {agb}, 4 × §35a {c35a}',
    'ck.fb.test': 'Antragsgrenze: {sum} of {limit}',
    'ck.fb.eligible': 'passed',
    'ck.fb.notEligible': 'not passed',
    'ck.fb.mandatory':
      'A Freibetrag makes the return for that year mandatory (§46 Abs. 2 Nr. 4 EStG).',
    'ck.fsa.title': 'Freistellungsaufträge',
    'ck.fsa.intro.joint':
      "Sparer-Pauschbetrag {limit} for the couple: one gemeinsamer Freistellungsauftrag per bank covers both spouses' accounts. Proposal by this year's income.",
    'ck.fsa.intro.single':
      "Sparer-Pauschbetrag {limit}: proposal by this year's income at each bank.",
    'ck.fsa.empty': 'No capital income at German banks.',
    'ck.fsa.broker': 'Bank / broker',
    'ck.fsa.income': 'Income',
    'ck.fsa.used': 'Used',
    'ck.fsa.withheld': 'Withheld',
    'ck.fsa.proposed': 'Proposal',
    'ck.fsa.change': 'Worth rearranging: a bank withheld tax although the limit is not used up.',
    'ck.fsa.foreign':
      'Income at foreign brokers ({amount}) is not covered by a Freistellungsauftrag — it goes to Anlage KAP.',
    'ck.kist.title': 'Kirchensteuer',
    'ck.kist.withheld':
      '{person}: {wage} withheld from wages and {capital} from capital income although the denomination is {set}. Check the Bürgeramt record (ELStAM) or set the denomination.',
    'ck.kist.notWithheld':
      '{person}: a denomination is set but no Kirchensteuer is withheld from wages — the Finanzamt adds it in the Bescheid.',
    'ck.kist.set': 'set to «none»',
    'ck.kist.unset': 'not set',
    'ck.kist.ok': 'Kirchensteuer matches the denomination settings.',
    'ck.elster.title': 'ELSTER postbox',
    'ck.elster.intro':
      'A Bescheid in ELSTER counts as received on the fourth day after it was made available (§122a Abs. 4 AO), opened or not. Only your own mail shows here.',
    'ck.elster.empty': 'No ELSTER mail about a new Bescheid in the last weeks.',
    'ck.elster.provided': 'Made available {date}',
    'ck.elster.year': 'for {year}',
    'ck.elster.bekanntgabe': 'Bekanntgabe',
    'ck.elster.appeal': 'Einspruch until',
    'ck.elster.matched': 'PDF uploaded — see «Bescheid»',
    'ck.elster.missing': 'download the PDF and upload it to Documents',
    'ck.elster.closed': 'deadline passed',
  },
  lazy: import.meta.glob('./checksI18n.[a-z][a-z].ts', { import: 'default' }),
})
