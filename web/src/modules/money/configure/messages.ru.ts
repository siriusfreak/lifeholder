import type { LocaleMessages } from '../../../i18n/messages.ts'
import type { configureMessages } from './messages.ts'

// Russian of configureMessages (messages.ts), loaded when Russian is first used.
export default {
  title: 'Настроить Деньги',
  'tabs.label': 'Что настроить',
  'tab.rules': 'Правила',
  'tab.views': 'Виды',
  'tab.noauto': 'Без автокатегорий',
  'tab.report': 'Обзор месяца',
  'views.hint': 'Сохранённые фильтры транзакций и документов. Закреплённые видны на Главной.',
  'views.none': 'Сохранённых видов пока нет — сохраните фильтр в «Видах».',
  'views.bookings': 'Транзакции',
  'views.documents': 'Документы',
  'views.shared': 'общий',
  'views.open': 'Открыть',
  'views.pin': 'Закрепить',
  'views.unpin': 'Открепить',
  'views.delete': 'Удалить',
  'views.deleteTitle': 'Удалить вид «{name}»?',
  'views.deleteText': 'Транзакции и документы останутся, пропадёт только фильтр.',
  'views.all': 'Все виды и поиск',
  'report.hint': 'Обзор месяца — во вкладке «Анализ».',
  'report.task': 'Напоминать 1-го числа: задача «Обзор месяца» (в январе — и обзор года)',
  'report.saved': 'Сохранено',
} satisfies LocaleMessages<typeof configureMessages>
