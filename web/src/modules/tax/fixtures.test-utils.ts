import { type DescMessage, type MessageInitShape, toJson } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import type { ConnectRouter, HandlerContext, ServiceImpl } from '@connectrpc/connect'
import { beforeAll } from 'vitest'
import { AppError } from '../../gen/lifeholder/common/v1/errors_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  Assessment,
  AssessmentChoice,
  Church,
  CitationKind,
  CommuteMode,
  DeadlineKind,
  ItemStatus,
  Severity,
  type SheetLineSchema,
  SourceStatusName,
  SourceStatusState,
  type TaxCatalogueSchema,
  type TaxFindingSchema,
  TaxFindingStatus,
  type TaxItemSchema,
  type TaxOverviewSchema,
  TaxPersonRole,
  TaxService,
  type TaxYearSchema,
  type VariantSchema,
  YearStatus,
} from '../../gen/lifeholder/tax/v1/tax_pb.ts'
import { NoticeService } from '../../gen/lifeholder/taxbescheid/v1/taxbescheid_pb.ts'
import {
  MedicalService,
  NebenkostenService,
} from '../../gen/lifeholder/taxextras/v1/taxextras_pb.ts'
import { InsuranceService } from '../../gen/lifeholder/taxinsurance/v1/taxinsurance_pb.ts'
import { PurchaseService } from '../../gen/lifeholder/taxpurchases/v1/taxpurchases_pb.ts'
import { TripService } from '../../gen/lifeholder/taxtrips/v1/taxtrips_pb.ts'
import { UnterhaltService } from '../../gen/lifeholder/taxunterhalt/v1/taxunterhalt_pb.ts'
import { ArbeitszimmerService } from '../../gen/lifeholder/taxworkroom/v1/taxworkroom_pb.ts'
import { testMe } from '../../test/msw.ts'
import { createTestTransport, rpcError } from '../../test/transport.ts'

// The in-memory tax services of the page tests (ARCH-V2 §5.1): proto fixtures of a household with
// two persons (Anna, the caller, and Boris), and a recorder of the requests that change something.

export const ME = testMe.id
export const SPOUSE = '00000000-0000-4000-8000-000000000002'

// The page's views load on first use (React.lazy): resolve them before a file's tests, so the
// first test's findBy does not race the transform.
export function preloadViews() {
  beforeAll(async () => {
    await Promise.all([
      import('./SummaryView.tsx'),
      import('./ExpensesView.tsx'),
      import('./DeclarationView.tsx'),
      import('./YearView.tsx'),
      import('./TripsSection.tsx'),
      import('./UnterhaltSection.tsx'),
      import('./WorkroomSection.tsx'),
      import('./InsurancesSection.tsx'),
      import('./MedicalSection.tsx'),
      import('./NebenkostenSection.tsx'),
      import('./PurchasesSection.tsx'),
      // The German pack's sections and cards (packSlot.tsx).
      import('../../packs/de/tax/NoticesSection.tsx'),
      import('../../packs/de/tax/SimulatorSection.tsx'),
      import('../../packs/de/tax/SmallChecks.tsx'),
    ])
  })
}

export const eur = (amount: string) => ({ amount, currency: 'EUR' })

export type YearInit = MessageInitShape<typeof TaxYearSchema>
export type OverviewInit = MessageInitShape<typeof TaxOverviewSchema>
export type FindingInit = MessageInitShape<typeof TaxFindingSchema>
export type ItemInit = MessageInitShape<typeof TaxItemSchema>
export type LineInit = MessageInitShape<typeof SheetLineSchema>

export const years: YearInit[] = [
  {
    year: 2026,
    status: YearStatus.OPEN,
    assessment: AssessmentChoice.AUTO,
    choices: { assessment: 'auto' },
  },
  {
    year: 2025,
    status: YearStatus.OPEN,
    assessment: AssessmentChoice.AUTO,
    stored: true,
    choices: { assessment: 'auto' },
  },
]

export function variant(kind: Assessment, refund: string): MessageInitShape<typeof VariantSchema> {
  const amounts: [string, string][] = [
    ['de:zve', '79928.00'],
    ['de:est', '14600.00'],
    ['de:credit_35a', '80.00'],
    ['de:soli', '0.00'],
    ['de:kist', '0.00'],
    ['de:capital_tax', '0.00'],
  ]
  return {
    kind,
    zve: eur('79928.00'),
    est: eur('14600.00'),
    credit35a: eur('80.00'),
    soli: eur('0.00'),
    kist: eur('0.00'),
    capitalTax: eur('0.00'),
    total: eur('14600.00'),
    withheld: eur('15862.00'),
    refund: eur(refund),
    marginalRate: '0.3000',
    key: kind === Assessment.JOINT ? 'de:joint' : 'de:separate',
    lines: amounts.map(([key, amount]) => ({
      key,
      labelKey: `line.${key.slice(3)}`,
      amount: eur(amount),
    })),
  }
}

// The German catalogue of a year as the server declares it (internal/tax/catalogue.go), with its
// Russian labels: the lists and labels the tax pages read.
type EntryInit = {
  key: string
  label: string
  parent?: string
  flags?: string[]
  children?: EntryInit[]
}
const entry = (list: string, e: EntryInit): Record<string, unknown> => ({
  key: e.key,
  labelKey: `${list}.${e.key}`,
  label: e.label,
  ...(e.parent ? { parent: e.parent } : {}),
  flags: e.flags ?? [],
  children: (e.children ?? []).map((c) => entry('subcategory', c)),
})
const entries = (list: string, es: (EntryInit | [string, string])[]) =>
  es.map((e) => entry(list, Array.isArray(e) ? { key: e[0], label: e[1] } : e))
const PP = ['per_person']
const QP = ['qualifying_part']
const sub = (...ks: [string, string][]) => ks.map(([key, label]) => ({ key, label }))

// A choice of the catalogue: its options' label keys are choice.<key>.<option>.
const choice = (
  key: string,
  scope: 'year' | 'person',
  label: string,
  defaultKey: string,
  options: ([string, string] | [string, string, string])[],
  labelLang = '',
) => ({
  key,
  scope,
  labelKey: `choice.${key}`,
  label,
  labelLang,
  defaultKey,
  options: options.map(([k, l, hint]) => ({
    key: k,
    labelKey: `choice.${key}.${k}`,
    label: l,
    ...(hint ? { hint } : {}),
  })),
})

export function catalogue(year: number): MessageInitShape<typeof TaxCatalogueSchema> {
  return {
    year,
    jurisdiction: 'DE',
    paramsVersion: 'de-2026-11-19',
    choices: [
      choice('assessment', 'year', 'Вид оценки', 'auto', [
        ['auto', 'автоматически (что дешевле)'],
        ['joint', 'совместная (Zusammenveranlagung)'],
        ['separate', 'раздельная (Einzelveranlagung)'],
      ]),
      choice(
        'tax_class',
        'person',
        'Steuerklasse',
        '',
        [
          ['I', 'I'],
          ['II', 'II'],
          ['III', 'III'],
          ['IV', 'IV'],
          ['IV_F', 'IV mit Faktor'],
          ['V', 'V'],
          ['VI', 'VI'],
        ],
        'de',
      ),
      choice(
        'church',
        'person',
        'Kirchensteuer',
        'none',
        [
          ['none', 'нет'],
          ['ev', 'evangelisch'],
          ['rk', 'römisch-katholisch'],
          ['other', 'другая'],
        ],
        'de',
      ),
      choice(
        'state',
        'person',
        'Bundesland',
        '',
        [
          ['BE', 'Berlin'],
          ['HH', 'Hamburg'],
        ],
        'de',
      ),
      choice('commute_mode', 'person', 'Дорога на работу', 'auto', [
        [
          'auto',
          'Авто: проездные, если выгоднее',
          'Фактические расходы на проездные из банковских списаний заменяют Entfernungspauschale, если за год они выше (§9 Abs. 2 S. 2 EStG).',
        ],
        [
          'pauschale',
          'Только Entfernungspauschale',
          'Только Entfernungspauschale: дни в офисе × км. Проездные не заявляются.',
        ],
      ]),
    ],
    params: [
      ['grundfreibetrag', 'Grundfreibetrag'],
      ['entfernung_km_1_20', 'Entfernungspauschale km 1–20'],
      ['verpflegung_months', 'Verpflegung: Dreimonatsfrist'],
      ['unterhalt_opfer_max', 'Unterhalt §33a: Opfergrenze höchstens'],
    ].map(([key, label]) => ({ key, labelKey: `param.${key}`, label, labelLang: 'de' })),
    registers: entries('register', [
      ['purchases', 'Покупки'],
      ['insurances', 'Страховки'],
      ['trips', 'Поездки'],
      ['donations', 'Spenden'],
      ['notices', 'Steuerbescheide'],
    ]),
    categories: entries('category', [
      { key: 'wk.arbeitsmittel', label: 'Arbeitsmittel', parent: 'N', flags: PP },
      { key: 'wk.fortbildung', label: 'Fortbildungskosten', parent: 'N', flags: PP },
      { key: 'wk.gewerkschaft', label: 'Gewerkschaftsbeiträge', parent: 'N', flags: PP },
      { key: 'wk.other', label: 'Weitere Werbungskosten', parent: 'N', flags: PP },
      { key: 'sa.spende', label: 'Spende', parent: 'Sonderausgaben' },
      { key: 'vors.ruerup', label: 'Basisrente (Rürup)', parent: 'Vorsorgeaufwand', flags: PP },
      {
        key: 'vors.versicherung',
        label: 'Weitere Versicherungen',
        parent: 'Vorsorgeaufwand',
        flags: PP,
      },
      {
        key: 'vors.pkv_basis',
        label: 'PKV Basisabsicherung',
        parent: 'Vorsorgeaufwand',
        flags: PP,
      },
      {
        key: 'vors.ppv_basis',
        label: 'Private Pflege-Pflicht',
        parent: 'Vorsorgeaufwand',
        flags: PP,
      },
      {
        key: 'vors.gkv_basis_self',
        label: 'GKV/PV (nicht in der LStB)',
        parent: 'Vorsorgeaufwand',
        flags: PP,
      },
      {
        key: 'vors.kv_refund',
        label: 'Beitragsrückerstattung KV/PV',
        parent: 'Vorsorgeaufwand',
        flags: PP,
      },
      { key: 'vors.kv_zusatz', label: 'Zusatz-KV', parent: 'Vorsorgeaufwand', flags: PP },
      { key: 'vors.pflege_zusatz', label: 'Pflegezusatz', parent: 'Vorsorgeaufwand', flags: PP },
      { key: 'vors.bu', label: 'Berufsunfähigkeit', parent: 'Vorsorgeaufwand', flags: PP },
      {
        key: 'vors.kapital_lv_alt',
        label: 'Kapital-LV (vor 2005)',
        parent: 'Vorsorgeaufwand',
        flags: PP,
      },
      {
        key: 'vors.rente_alt',
        label: 'Rentenversicherung (vor 2005)',
        parent: 'Vorsorgeaufwand',
        flags: PP,
      },
      {
        key: '35a.haushaltsnah',
        label: 'Haushaltsnahe Dienstleistung',
        parent: 'Haushaltsnahe',
        flags: QP,
      },
      { key: '35a.handwerker', label: 'Handwerkerleistung', parent: 'Haushaltsnahe', flags: QP },
      { key: '35a.minijob', label: 'Minijob im Haushalt', parent: 'Haushaltsnahe', flags: QP },
      { key: 'ag.unterhalt', label: 'Unterhalt (§33a)', parent: 'Unterhalt' },
      { key: 'agb.krankheit', label: 'Krankheitskosten', parent: 'AgB' },
      { key: 'agb.pflege', label: 'Pflege-Pauschbetrag', parent: 'AgB' },
    ]),
    forms: entries('form', [
      ['main', 'Mantelbogen'],
      ['N', 'Anlage N'],
      ['KAP', 'Anlage KAP'],
      ['KAP-INV', 'Anlage KAP-INV'],
      ['Vorsorgeaufwand', 'Vorsorgeaufwand'],
      ['Sonderausgaben', 'Sonderausgaben'],
      ['Haushaltsnahe', 'Haushaltsnahe Aufwendungen'],
      ['AV', 'Anlage AV'],
      ['Unterhalt', 'Anlage Unterhalt'],
      ['AgB', 'Außergewöhnliche Belastungen'],
    ]),
    lineCategories: entries('line_category', [
      {
        key: 'wk.arbeitsmittel',
        label: 'Arbeitsmittel',
        flags: ['deductible'],
        children: sub(
          ['computer', 'компьютер'],
          ['peripheral', 'периферия'],
          ['software_cloud', 'облако / SaaS'],
          ['software_licence', 'лицензия ПО'],
          ['phone', 'телефон'],
          ['furniture', 'мебель'],
          ['literature', 'литература'],
          ['clothing', 'спецодежда'],
          ['tools', 'инструменты'],
          ['other', 'другое'],
        ),
      },
      {
        key: 'wk.fortbildung',
        label: 'Fortbildungskosten',
        flags: ['deductible'],
        children: sub(
          ['course', 'курс'],
          ['exam', 'экзамен'],
          ['literature', 'литература'],
          ['other', 'другое'],
        ),
      },
      {
        key: 'wk.gewerkschaft',
        label: 'Gewerkschaftsbeiträge',
        flags: ['deductible'],
        children: sub(['union', 'профсоюз']),
      },
      {
        key: 'wk.other',
        label: 'Weitere Werbungskosten',
        flags: ['deductible'],
        children: sub(
          ['steuerberatung', 'налоговая помощь'],
          ['telekommunikation_20', 'телефон и интернет (20 %)'],
          ['application', 'поиск работы'],
          ['moving', 'переезд'],
          ['other', 'другое'],
        ),
      },
      { key: 'sa.spende', label: 'Spende', flags: ['deductible'] },
      {
        key: '35a.handwerker',
        label: 'Handwerkerleistung',
        flags: ['deductible'],
        children: sub(['service_labour', 'работа мастера'], ['other', 'другое']),
      },
      {
        key: '35a.haushaltsnah',
        label: 'Haushaltsnahe Dienstleistung',
        flags: ['deductible'],
        children: sub(['cleaning', 'уборка'], ['gardening', 'сад'], ['other', 'другое']),
      },
      { key: 'agb.krankheit', label: 'Krankheitskosten (§33, личное)', flags: ['deductible'] },
      { key: 'none', label: 'Не вычитается' },
      { key: 'unclassified', label: 'Ещё не классифицировано', flags: ['rule_only'] },
      { key: 'insurance', label: 'Страховки', flags: ['rule_only'] },
    ]),
    depreciations: entries('depreciation', [
      ['immediate', 'сразу'],
      ['gwg', 'GWG'],
      ['one_year', 'AfA 1 Jahr'],
      ['linear', 'AfA linear'],
    ]),
    insuranceTypes: entries('insurance', [
      ['haftpflicht', 'Privathaftpflicht'],
      ['kfz', 'Kfz-Versicherung'],
      ['unfall', 'Unfallversicherung'],
      ['bu', 'Berufsunfähigkeit (BU)'],
      ['rechtsschutz', 'Rechtsschutz'],
      ['berufshaftpflicht', 'Berufshaftpflicht'],
      ['tierhalter_hp', 'Tierhalterhaftpflicht'],
      ['haus_grund_hp', 'Haus- und Grundbesitzerhaftpflicht'],
      ['risiko_lv', 'Risikolebensversicherung'],
      ['kv_zusatz', 'Zusatz-KV (Zahn, Klinik)'],
      ['pflege_zusatz', 'Pflegezusatz'],
      ['reise_kv', 'Auslandsreise-KV'],
      ['kv_pkv_basis', 'PKV (Basisabsicherung)'],
      ['pv_ppv', 'Private Pflege-Pflicht'],
      ['kv_gkv_voluntary', 'GKV добровольно, сам'],
      ['gkv_statutory', 'GKV через зарплату'],
      ['kapital_lv_alt', 'Kapital-LV до 2005'],
      ['rente_alt_kapitalwahl', 'Rentenvers. до 2005 с Kapitalwahl'],
      ['rente_alt', 'Rentenvers. до 2005 без Kapitalwahl'],
      ['kapital_lv_neu', 'Kapital-LV с 2005'],
      ['ruerup', 'Rürup (Basisrente)'],
      ['riester', 'Riester'],
      ['bav', 'bAV (Entgeltumwandlung)'],
      ['hausrat', 'Hausrat'],
      ['wohngebaeude', 'Wohngebäude'],
      ['reise', 'Reiserücktritt'],
      ['geraete', 'Geräteversicherung'],
      ['unknown', 'неизвестно'],
    ]),
    sections: (
      [
        ['expenses', 'purchases', 'Покупки'],
        ['expenses', 'workroom', 'Кабинет'],
        ['expenses', 'trips', 'Поездки'],
        ['expenses', 'insurances', 'Страховки'],
        ['expenses', 'medical', 'Медицина'],
        ['expenses', 'unterhalt', 'Unterhalt'],
        ['expenses', 'nebenkosten', 'Nebenkosten'],
        ['declaration', 'items', 'Позиции'],
        ['declaration', 'sheet', 'Лист'],
        ['declaration', 'checks', 'Проверки'],
        ['year', 'params', 'Параметры'],
        ['year', 'bescheid', 'Bescheid'],
        ['year', 'simulator', 'Симулятор'],
      ] as const
    ).map(([page, key, label]) => ({ ...entry(`section.${page}`, { key, label }), parent: page })),
    deadlineKinds: entries('deadline', [
      { key: 'filing', label: 'Подача без консультанта', flags: ['listed'] },
      { key: 'advisor', label: 'Подача с консультантом', flags: ['listed'] },
      { key: 'voluntary', label: 'Antragsveranlagung до', flags: ['listed'] },
      { key: 'verlustbesch', label: 'Verlustbescheinigung', flags: ['listed'] },
      ['lst_ermaessigung', 'Antrag auf Lohnsteuer-Ermäßigung (§39a EStG)'],
      ['vz_q1', 'Vorauszahlung 1. Quartal'],
      ['vz_q2', 'Vorauszahlung 2. Quartal'],
      ['vz_q3', 'Vorauszahlung 3. Quartal'],
      ['vz_q4', 'Vorauszahlung 4. Quartal'],
      ['basisrente', 'Взнос Basisrente до'],
    ]),
    summaryLines: entries('line', [
      { key: 'de:zve', label: 'zu versteuerndes Einkommen' },
      { key: 'de:est', label: 'Einkommensteuer' },
      { key: 'de:credit_35a', label: '§35a EStG', flags: ['credit', 'hide_zero'] },
      { key: 'de:soli', label: 'Solidaritätszuschlag', flags: ['hide_zero'] },
      { key: 'de:kist', label: 'Kirchensteuer', flags: ['hide_zero'] },
      { key: 'de:capital_tax', label: 'Abgeltungsteuer', flags: ['hide_zero'] },
      {
        key: 'de:capital_withheld',
        label: 'Kapitalertragsteuer (einbehalten)',
        flags: ['person_only', 'hide_zero'],
      },
    ]).map((e) => ({ ...e, labelKey: `line.${String(e.key).slice(3)}` })),
  } as MessageInitShape<typeof TaxCatalogueSchema>
}

const src = {
  label: '§149 AO',
  url: 'https://www.gesetze-im-internet.de/ao_1977/__149.html',
  verified: true,
}

export function overview(over: Partial<OverviewInit> = {}): OverviewInit {
  return {
    year: years[1],
    paramsVersion: '2026-11-19',
    rulesVersion: '2026.11.1',
    today: '2026-11-20',
    shared: true,
    persons: [
      {
        userId: ME,
        role: TaxPersonRole.OWNER,
        displayName: 'Anna',
        isMe: true,
        church: Church.NONE,
        employed: true,
        taxClass: 'IV',
        commuteKm: 11,
        commuteMode: CommuteMode.AUTO,
        choices: { tax_class: 'IV', church: 'none', commute_mode: 'auto' },
      },
      {
        userId: SPOUSE,
        role: TaxPersonRole.SPOUSE,
        displayName: 'Boris',
        church: Church.NONE,
        employed: true,
        commuteMode: CommuteMode.AUTO,
        choices: { church: 'none', commute_mode: 'auto' },
      },
    ],
    incomes: [],
    joint: variant(Assessment.JOINT, '1262.00'),
    separate: variant(Assessment.SEPARATE, '318.00'),
    chosen: Assessment.JOINT,
    recommended: Assessment.JOINT,
    sources: [
      { name: SourceStatusName.WAGES, sourceKey: 'wages', state: SourceStatusState.OK, count: 2 },
      {
        name: SourceStatusName.WORKDAYS,
        sourceKey: 'workdays',
        state: SourceStatusState.NOT_CONNECTED,
      },
      { name: SourceStatusName.CAPITAL, sourceKey: 'capital', state: SourceStatusState.FAILED },
      { name: SourceStatusName.PURCHASES, sourceKey: 'purchases', state: SourceStatusState.EMPTY },
      {
        name: SourceStatusName.DOCUMENTS,
        sourceKey: 'documents',
        state: SourceStatusState.OK,
        count: 3,
      },
    ],
    deadlines: [
      { kind: DeadlineKind.VERLUSTBESCH, kindKey: 'verlustbesch', due: '2025-12-15', source: src },
      { kind: DeadlineKind.FILING, kindKey: 'filing', due: '2026-07-31', source: src },
      { kind: DeadlineKind.ADVISOR, kindKey: 'advisor', due: '2027-03-01', source: src },
      { kind: DeadlineKind.VOLUNTARY, kindKey: 'voluntary', due: '2029-12-31', source: src },
    ],
    forms: [
      { form: 'main', filled: 3, total: 3 },
      { form: 'N', personUserId: ME, filled: 2, total: 3, pending: 2 },
      { form: 'KAP', personUserId: ME, filled: 1, total: 2 },
    ],
    items: { total: 41, confirmed: 29, suggested: 12, withoutEvidence: 3 },
    findings: { open: 6, urgent: 2, effectTotal: eur('540.00') },
    ...over,
  } as OverviewInit
}

export const finding: FindingInit = {
  id: 'f1',
  ruleId: 'R021',
  ruleVersion: '2026.11.1',
  severity: Severity.ACTION,
  form: 'KAP',
  personUserId: ME,
  title: 'Anna: Verlustbescheinigung у TR до 15.12.2026',
  detail: 'Убыток по акциям 1 140,00 € застрял у TR.',
  effect: eur('301.00'),
  deadline: '2026-12-15',
  status: TaxFindingStatus.OPEN,
  citations: [
    {
      kind: CitationKind.LAW,
      label: '§43a Abs. 3 Satz 4 EStG',
      url: 'https://www.gesetze-im-internet.de/estg/__43a.html',
    },
    {
      kind: CitationKind.EVIDENCE,
      label: 'TR',
      ref: 'broker_event:00000000-0000-0000-0000-00000000be01',
    },
  ],
  visibility: Visibility.PRIVATE,
  isMine: true,
  firstSeenAt: timestampFromDate(new Date('2026-11-20T08:00:00Z')),
}

export const monitor: ItemInit = {
  id: 'i1',
  personUserId: ME,
  category: 'wk.arbeitsmittel',
  form: 'N',
  description: 'Amazon: Monitor 27"',
  amount: eur('279.00'),
  deductibleShare: '1.0000',
  deductible: eur('279.00'),
  status: ItemStatus.SUGGESTED,
  origin: 'rule:R013',
  visibility: Visibility.HOUSEHOLD,
  isMine: true,
  evidence: [
    {
      id: 'e1',
      subjectKind: 'transaction',
      subjectId: '00000000-0000-0000-0000-0000000000c1',
      role: 'payment',
    },
  ],
  createdAt: timestampFromDate(new Date('2026-11-20T08:00:00Z')),
}

const acme = (ref: string) => ({ kind: CitationKind.EVIDENCE, label: 'ACME GmbH', ref })

export const sheetLines: LineInit[] = [
  {
    form: 'main',
    field: 'veranlagungsart',
    label: 'Veranlagungsart',
    unit: 'text',
    value: 'Zusammenveranlagung',
    required: true,
  },
  {
    form: 'N',
    personUserId: ME,
    field: 'brutto',
    kz: '110',
    label: 'Bruttoarbeitslohn (LStB Zeile 3)',
    unit: 'EUR',
    value: '60000.00',
    required: true,
    sources: [acme('document:00000000-0000-0000-0000-0000000000d1')],
  },
  {
    form: 'N',
    personUserId: ME,
    field: 'homeoffice_tage',
    label: 'Tage mit Tagespauschale (Homeoffice)',
    unit: 'days',
    value: '148',
    sources: [{ kind: CitationKind.SOURCE, label: 'calendar' }],
  },
  {
    form: 'N',
    personUserId: ME,
    field: 'lohnsteuer',
    kz: '140',
    kzVerified: true,
    label: 'Lohnsteuer',
    unit: 'EUR',
    value: '9000.00',
    required: true,
    // An employer's payslips and two of its documents: one source.
    sources: [
      acme('document:00000000-0000-0000-0000-0000000000d1'),
      acme('document:00000000-0000-0000-0000-0000000000d2'),
      acme('payslip:00000000-0000-0000-0000-0000000000a1'),
      acme('payslip:00000000-0000-0000-0000-0000000000a2'),
    ],
  },
  {
    form: 'KAP',
    personUserId: ME,
    field: 'ertraege_inland',
    label: 'Kapitalerträge, die dem inländischen Steuerabzug unterlegen haben',
    unit: 'EUR',
    value: '1480.00',
  },
]

export const params = {
  year: 2025,
  version: '2026-11-19',
  params: [
    {
      key: 'grundfreibetrag',
      value: '12096',
      unit: 'EUR',
      source: { label: '§32a EStG', url: 'https://www.gesetze-im-internet.de/estg/__32a.html' },
    },
    {
      key: 'entfernung_km_1_20',
      value: '0.30',
      unit: 'EUR/km',
      source: {
        label: '§9 Abs. 2 EStG',
        url: 'https://www.gesetze-im-internet.de/estg/__9.html',
        verified: true,
      },
    },
    {
      key: 'verpflegung_months',
      value: '3',
      unit: 'months',
      source: { label: '§9 Abs. 4a EStG', url: 'https://example.org/9', verified: true },
    },
    {
      key: 'unterhalt_opfer_max',
      value: '50',
      unit: 'percent',
      source: { label: 'BMF', url: 'https://example.org/bmf', verified: true },
    },
  ],
}

export interface Backend {
  years?: YearInit[]
  overview?: OverviewInit | (() => OverviewInit)
  findings?: FindingInit[] | (() => FindingInit[])
  items?: ItemInit[]
  lines?: LineInit[]
  // An error the overview answers with instead (until cleared).
  overviewError?: { current: boolean }
  tax?: Partial<ServiceImpl<typeof TaxService>>
  notices?: Partial<ServiceImpl<typeof NoticeService>>
  // The module services of «Расходы» (T7.4); the methods left out answer an empty year.
  trips?: Partial<ServiceImpl<typeof TripService>>
  purchases?: Partial<ServiceImpl<typeof PurchaseService>>
  workroom?: Partial<ServiceImpl<typeof ArbeitszimmerService>>
  insurances?: Partial<ServiceImpl<typeof InsuranceService>>
  medical?: Partial<ServiceImpl<typeof MedicalService>>
  nebenkosten?: Partial<ServiceImpl<typeof NebenkostenService>>
  unterhalt?: Partial<ServiceImpl<typeof UnterhaltService>>
}

export interface Call {
  method: string
  // The request as JSON (camelCase, enums by name).
  req: Record<string, unknown>
}

// serve: the routes of the tax services for createTestTransport, and the calls that change data.
export function taxRoutes(b: Backend = {}) {
  const calls: Call[] = []
  const rec = (req: object, ctx: HandlerContext) => {
    const input = ctx.method.input as DescMessage
    calls.push({
      method: ctx.method.localName,
      req: toJson(input, req as never) as Record<string, unknown>,
    })
  }
  const value = <T>(v: T | (() => T)): T => (typeof v === 'function' ? (v as () => T)() : v)
  const routes = (r: ConnectRouter) => {
    r.service(TaxService, {
      listTaxYears: () => ({ years: b.years ?? years }),
      getTaxOverview: (req) => {
        if (b.overviewError?.current) {
          throw rpcError(AppError.TAX_YEAR_UNSUPPORTED, 'tax_year_unsupported')
        }
        const ov = value(b.overview ?? overview())
        return { overview: { ...ov, year: { ...(ov.year ?? {}), year: req.year } } as OverviewInit }
      },
      listTaxFindings: () => ({ findings: value(b.findings ?? [finding]) }),
      listTaxItems: () => ({ items: b.items ?? [monitor] }),
      getTaxSheet: (req) => ({
        sheet: { year: req.year, assessment: Assessment.JOINT, lines: b.lines ?? sheetLines },
      }),
      listTaxParams: () => ({ params }),
      getTaxCatalogue: (req) => ({ catalogue: catalogue(req.year) }),
      evaluateTaxYear: (req, ctx) => {
        rec(req, ctx)
        return { evaluation: { created: 2, updated: 4, resolved: 1, suggested: 1 } }
      },
      updateTaxFinding: (req, ctx) => {
        rec(req, ctx)
        return { finding: { ...finding, status: TaxFindingStatus.DISMISSED } }
      },
      updateTaxItem: (req, ctx) => {
        rec(req, ctx)
        return { item: { ...monitor, status: ItemStatus.CONFIRMED } }
      },
      createTaxItem: (req, ctx) => {
        rec(req, ctx)
        return { item: { ...monitor, id: 'i2', status: ItemStatus.CONFIRMED } }
      },
      updateTaxPerson: (req, ctx) => {
        rec(req, ctx)
        return { person: overview().persons?.[0] }
      },
      updateTaxYear: (req, ctx) => {
        rec(req, ctx)
        return { taxYear: years[1] }
      },
      ...b.tax,
    })
    r.service(NoticeService, {
      listTaxNotices: (req) => ({ list: { year: req.year, notices: [] } }),
      ...b.notices,
    })
    r.service(TripService, {
      listTaxTrips: (req) => ({ overview: { year: req.year } }),
      ...b.trips,
    })
    r.service(PurchaseService, {
      listTaxPurchases: (req) => ({ overview: { year: req.year } }),
      ...b.purchases,
    })
    r.service(ArbeitszimmerService, {
      getTaxArbeitszimmer: () => ({ status: {} }),
      ...b.workroom,
    })
    r.service(InsuranceService, {
      listTaxInsurances: (req) => ({ overview: { year: req.year } }),
      ...b.insurances,
    })
    r.service(MedicalService, {
      getTaxMedical: (req) => ({ overview: { year: req.year } }),
      ...b.medical,
    })
    r.service(NebenkostenService, { listTaxNebenkosten: () => ({ list: {} }), ...b.nebenkosten })
    r.service(UnterhaltService, {
      getTaxUnterhalt: (req) => ({ overview: { year: req.year } }),
      ...b.unterhalt,
    })
  }
  return { calls, routes }
}

// record: a handler that records its request (as the calls of taxRoutes) and answers fn's
// response, for the module services a test implements.
export function recorder(calls: Call[]) {
  return <Req extends object, Res>(fn: (req: Req) => Res) =>
    (req: Req, ctx: HandlerContext): Res => {
      const input = ctx.method.input as DescMessage
      calls.push({
        method: ctx.method.localName,
        req: toJson(input, req as never) as Record<string, unknown>,
      })
      return fn(req)
    }
}

export function taxTransport(b: Backend = {}) {
  const { calls, routes } = taxRoutes(b)
  return { calls, transport: createTestTransport(routes) }
}
