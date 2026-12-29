import type { LocaleMessages } from '../i18n/messages.ts'
import type { hubMessages } from './hubs.ts'

// Russian of hubMessages (hubs.ts), in the main bundle.
export default {
  'hub.home': 'Главная',
  'hub.inbox': 'Входящие',
  'hub.money': 'Деньги',
  'hub.plan': 'План и капитал',
  'hub.obligations': 'Обязательства',
  'hub.papers': 'Бумаги и дела',
  'hub.assistant': 'Помощник',
  'hub.system': 'Система',
  'group.review': 'На проверке',
  'group.accounts': 'Счета',
  'group.analysis': 'Анализ',
  'group.work': 'Дела и сроки',
  'group.data': 'Экспорт и хранение',
} satisfies LocaleMessages<typeof hubMessages>
