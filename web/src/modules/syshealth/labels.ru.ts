import type { LocaleMessages } from '../../i18n/messages.ts'
import type { jobLabels } from './labels.ts'

// Russian of jobLabels (labels.ts), loaded when Russian is first used.
export default {
  'area.actions': 'Действия',
  'area.events': 'События',
  'area.search': 'Поиск',
  'area.tax': 'Налоги',
  'job.generic': '{area}: фоновая задача',

  'job.search.embed': 'Поиск: индексация записи',
  'job.search.embed_sweep': 'Поиск: доиндексация',
  'job.search.index': 'Поиск: индексация',
  'job.tax.evaluate': 'Налоги: пересчёт года',
  'job.tax.purchases_classify': 'Налоги: разбор покупок',
  'job.tax.purchases_refresh': 'Налоги: обновление покупок',
  'job.tax.trips_refresh': 'Налоги: обновление поездок',

  'err.cancelled': 'задача отменена и не будет повторяться',
  'err.timeout': 'не уложилась во время',
  'err.rateLimit': 'сервис ограничил число запросов',
  'err.auth': 'нет доступа: нужно переподключить источник',
  'err.network': 'сервис недоступен',
  'err.upstream': 'ошибка на стороне сервиса',
  'err.carrier': 'служба доставки не отдала статус посылки',
  'err.account': 'счёт не подключён или банк закрыл к нему доступ',
  'err.calendarSetup': 'календарь не настроен',
  'err.extract': 'документ не удалось распознать',
  'err.other': 'задача завершилась с ошибкой',
  'err.details': 'Подробности',
} satisfies LocaleMessages<typeof jobLabels>
