import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// Russian of messages (i18n.ts), loaded when Russian is first used.
export default {
  'page.title': 'Хранить до: бумаги и шредер',
  'page.lead':
    'Какие бумажные оригиналы уже можно уничтожить, какие — никогда, и до какого дня хранить остальные. Правило выбирается по типу документа и связям, у каждого — ссылка на закон. Уничтожить предлагаем только то, у чего есть цифровая копия и записано, где лежит бумага; цифровая копия остаётся.',
  loading: 'Загрузка…',
  error: 'Не загрузилось: {reason}',
  retry: 'Повторить',
  failed: 'Не получилось: {reason}',

  'kpi.label': 'Бумажные оригиналы',
  'kpi.shredded': 'Уничтожено',
  'col.document': 'Документ',
  'col.rule': 'Правило',
  'col.until': 'Хранить',
  'col.where': 'Где лежит',
  'col.shredded': 'Когда и кто',
  'kpi.may': 'Можно уничтожить',
  'kpi.never': 'Никогда не уничтожать',
  'kpi.keep': 'Хранить',

  'may.title': 'Можно уничтожить сейчас',
  'may.empty': 'Сейчас уничтожать нечего.',
  'may.shred': 'Уничтожил(а)',
  'may.confirm': 'Бумага «{title}» уничтожена? Место хранения очистится, цифровая копия останется.',
  'may.yes': 'Да, уничтожена',
  'never.title': 'Никогда не уничтожать',
  'never.empty': 'Таких документов пока нет.',
  'never.noPaper': 'бумага не записана',
  'keep.title': 'Хранить',
  'keep.empty': 'Нет бумаг со сроком хранения.',
  'keep.until': 'до {date}',
  'keep.untilLatest': 'не позже {date}',
  'shredded.title': 'Уничтожено',
  'shredded.by': '{date} · {name}',
  'shredded.byMe': '{date} · вы',
  'shredded.undo': 'Отменить',
  'item.shared': 'общий',
  'item.year': '{year} г.',
  'notes.noRule': 'Бумаг без правила: {count} — для них срок не определён, решайте сами.',
  'notes.noCopy':
    'Бумаг без цифровой копии: {count} — их не предлагаем уничтожить (сначала загрузите скан).',
  'notes.noPaper':
    'Документов с правилом хранения без записанного места бумаги: {count}. Они не попадают ни в «Можно уничтожить», ни в «Хранить». Электронным документам (из почты, порталов) место не нужно; если же вы храните бумажный оригинал, отметьте, где он лежит, в карточке документа, в блоке «Бумажный оригинал».',
  'may.emptyNoPaper': 'Сейчас уничтожать нечего среди бумаг с записанным местом.',
  'keep.emptyNoPaper': 'Нет бумаг со сроком хранения и записанным местом.',
  'rules.title': 'Правила и законы',

  'rule.never_permit': 'Паспорт, ВНЖ, документы о гражданстве (Einbürgerung), водительские права',
  'rule.never_civil':
    'Свидетельства (Urkunden), аттестаты и дипломы (Zeugnisse), завещание, выписка из Grundbuch',
  'rule.payslip': 'Расчётные листки — до Kontenklärung',
  'rule.lease': 'Договор аренды и Kaution — 6 месяцев после возврата Kaution',
  'rule.handwerker': 'Счёт Handwerker — 2 года после конца года',
  'rule.tax_evidence': 'Налоговые Belege и Bescheid — до конца Festsetzungsfrist',
  'rule.invoice': 'Прочие счета — срок исковой давности 3 года',
  'rule.receipt': 'Чеки — гарантия 2 года',

  'cond.kontenklaerung':
    'ждём Kontenklärung: Versicherungsverlauf ещё не покрывает этот год без пробелов',
  'cond.owner_pension': 'решает владелец (его пенсионные данные)',
  'cond.kaution_open': 'Kaution ещё не вернули',
  'cond.kaution_untracked':
    'Kaution этого арендодателя не записана в «Нам должны» — нечем подтвердить возврат',
  'cond.bescheid_missing': 'Bescheid за {year} ещё не найден',
  'cond.vorbehalt': 'Bescheid под Vorbehalt der Nachprüfung',
} satisfies LocaleMessages<typeof messages>
