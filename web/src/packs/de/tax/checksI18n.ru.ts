import type { LocaleMessages } from '../../../i18n/messages.ts'
import type { checksMessages } from './checksI18n.ts'

// Russian of checksMessages (checksI18n.ts), loaded when Russian is first used.
export default {
  'ck.error': 'Не удалось загрузить проверки: {reason}',
  'ck.shared': 'общий',
  'ck.private': 'личный',
  'ck.section': 'Проверки года',
  'ck.bav.title': 'bAV: Arbeitgeberzuschuss',
  'ck.bav.intro':
    'При Entgeltumwandlung в Direktversicherung, Pensionskasse или Pensionsfonds работодатель доплачивает 15 % от суммы, пока экономит на ней соцвзносы (§1a Abs. 1a BetrAVG; для Unterstützungskasse и Direktzusage — нет). Ниже ~20 % Verbraucherzentrale считает bAV редко выгодной.',
  'ck.bav.empty': 'В расчётных листках этого года нет Entgeltumwandlung.',
  'ck.bav.conversion': 'Entgeltumwandlung',
  'ck.bav.employer': 'Работодатель',
  'ck.bav.due': 'Минимум по закону',
  'ck.bav.ratio': 'Доля работодателя',
  'ck.bav.months': '{n} мес.',
  'ck.bav.status.ok': 'в порядке',
  'ck.bav.status.low': 'ниже 20 %',
  'ck.bav.status.below': 'ниже 15 %',
  'ck.bav.status.none': 'нет Zuschuss в листках',
  'ck.bav.status.no_savings': 'выше BBG — без обязанности',
  'ck.fb.title': 'Lohnsteuer-Ermäßigung (Freibetrag §39a)',
  'ck.fb.intro.current':
    'По цифрам {base} года — Freibetrag на {target}: разносится на оставшиеся месяцы, если подать до {deadline}.',
  'ck.fb.intro.next':
    'Если {target} будет похож на {base}: Freibetrag на {target} можно подать с {opens} до {deadline}; поданный в январе действует с 1 января.',
  'ck.fb.none':
    'Сейчас Freibetrag не прогнозируется: с 1 ноября здесь появится прогноз на следующий год, до 30 ноября — на текущий.',
  'ck.fb.person': 'Человек',
  'ck.fb.wk': 'Werbungskosten сверх Pauschbetrag',
  'ck.fb.share': 'Доля общих',
  'ck.fb.total': 'Freibetrag',
  'ck.fb.net': '≈ нетто в месяц',
  'ck.fb.parts': 'Общие: Sonderausgaben {sa}, agB {agb}, 4 × §35a {c35a}',
  'ck.fb.test': 'Antragsgrenze: {sum} из {limit}',
  'ck.fb.eligible': 'пройдена',
  'ck.fb.notEligible': 'не пройдена',
  'ck.fb.mandatory': 'С Freibetrag декларация за этот год обязательна (§46 Abs. 2 Nr. 4 EStG).',
  'ck.fsa.title': 'Freistellungsaufträge',
  'ck.fsa.intro.joint':
    'Sparer-Pauschbetrag {limit} на двоих: один gemeinsamer Freistellungsauftrag на банк покрывает счета обоих. Предложение — по доходу этого года.',
  'ck.fsa.intro.single':
    'Sparer-Pauschbetrag {limit}: предложение по доходу этого года в каждом банке.',
  'ck.fsa.empty': 'Нет данных о капитальном доходе в немецких банках.',
  'ck.fsa.broker': 'Банк / брокер',
  'ck.fsa.income': 'Доход',
  'ck.fsa.used': 'Использовано',
  'ck.fsa.withheld': 'Удержано',
  'ck.fsa.proposed': 'Предложение',
  'ck.fsa.change': 'Стоит перераспределить: банк удержал налог, хотя лимит не исчерпан.',
  'ck.fsa.foreign':
    'Доход у иностранных брокеров ({amount}) Freistellungsauftrag не покрывает — он идёт в Anlage KAP.',
  'ck.kist.title': 'Kirchensteuer',
  'ck.kist.withheld':
    '{person}: удержано {wage} с зарплаты и {capital} с капитала, хотя конфессия {set}. Проверьте запись в Bürgeramt (ELStAM) или укажите конфессию.',
  'ck.kist.notWithheld':
    '{person}: указана конфессия, но Kirchensteuer с зарплаты не удерживается — Finanzamt доначислит её в Bescheid.',
  'ck.kist.set': 'указана как «нет»',
  'ck.kist.unset': 'не указана',
  'ck.kist.ok': 'Kirchensteuer совпадает с настройками конфессии.',
  'ck.elster.title': 'ELSTER-Postfach',
  'ck.elster.intro':
    'Bescheid в ELSTER считается полученным на четвёртый день после выкладки (§122a Abs. 4 AO), даже если его не открыть. Видны только ваши письма.',
  'ck.elster.empty': 'Писем ELSTER о новом Bescheid за последние недели нет.',
  'ck.elster.provided': 'Выложен {date}',
  'ck.elster.year': 'за {year}',
  'ck.elster.bekanntgabe': 'Bekanntgabe',
  'ck.elster.appeal': 'Einspruch до',
  'ck.elster.matched': 'PDF загружен — см. «Bescheid»',
  'ck.elster.missing': 'скачайте PDF и загрузите в «Документы»',
  'ck.elster.closed': 'срок прошёл',
} satisfies LocaleMessages<typeof checksMessages>
