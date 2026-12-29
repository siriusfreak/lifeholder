import type { LocaleMessages } from '../../i18n/messages.ts'
import type { versionMessages } from './versionsI18n.ts'

// Russian of versionMessages (versionsI18n.ts), loaded when Russian is first used.
export default {
  'ver.title': 'Версии',
  'ver.none': 'Других версий нет.',
  'ver.current': 'актуальная',
  'ver.this': 'этот документ',
  'ver.auto': 'найдено автоматически',
  'ver.manual': 'связано вручную',
  'ver.newer': 'Есть более новая версия этого документа.',
  'ver.openNewer': 'Открыть актуальную',
  'ver.link': 'Это новая версия документа…',
  'ver.linkChoose': 'Выберите прежнюю версию',
  'ver.linkSave': 'Связать',
  'ver.unlink': 'Отвязать от прежней версии',
  'ver.failed': 'Не получилось: {reason}',
  'orig.title': 'Бумажный оригинал',
  'orig.label': 'Где лежит оригинал',
  'orig.placeholder': 'например, «Папка Versicherungen, раздел 3»',
  'orig.save': 'Сохранить',
  'orig.saved': 'Сохранено',
  'orig.none': 'Место не указано.',
  'orig.keep.testament':
    'Рукописное завещание — это сам подписанный от руки оригинал; копия его не заменяет.',
  'orig.keep.will_notarial':
    'Нотариальное завещание и Erbvertrag хранятся у суда; держите Hinterlegungsschein и копию.',
  'orig.keep.residence': 'Паспорт и Aufenthaltstitel предъявляются в оригинале по требованию.',
  'orig.keep.civil_status':
    'Свидетельства (рождение, брак) Ausländerbehörde и Einbürgerung просят в оригинале.',
  'orig.keep.pension': 'Нужен как доказательство при выяснении пенсионного счёта (Kontenklärung).',
  'orig.keep.signed_contract':
    'Полную доказательную силу имеет подписанный оригинал; скан — лишь копия.',
} satisfies LocaleMessages<typeof versionMessages>
