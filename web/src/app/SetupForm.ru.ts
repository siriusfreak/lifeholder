import type { LocaleMessages } from '../i18n/messages.ts'
import type { setupMessages } from './SetupForm.tsx'

// Russian of setupMessages (SetupForm.tsx), loaded with the form.
export default {
  'setup.title': 'Настройка lifeholder',
  'setup.intro':
    'Выберите страну, в которой живёт ваша семья. Пакет страны добавляет её налоги, сроки, праздники, письма и формы. Выбор делается один раз; после него сервер перезапускается.',
  'setup.packs': 'Страна',
  'setup.pack': '{country} ({id})',
  'setup.packHint': '{timezone}, {currency}',
  'setup.running': 'работает сейчас',
  'setup.none': 'Без пакета страны',
  'setup.noneHint':
    'Записи, бюджеты и документы без правил какой-либо страны. Налоги и юридические сроки не считаются.',
  'setup.country': 'Код страны (ISO 3166-1, например FR)',
  'setup.timezone': 'Часовой пояс (IANA, например Europe/Paris)',
  'setup.currency': 'Валюта (ISO 4217)',
  'setup.submit': 'Продолжить',
  'setup.restarting': 'Сервер перезапускается с вашим выбором. Страница обновится сама.',
  'setup.slow': 'Перезапуск занимает дольше обычного. Обновите страницу чуть позже.',
  'setup.manual':
    'Сохранено. Сервер применит выбор при следующем запуске: попросите того, кто его обслуживает, перезапустить его, затем обновите страницу.',
  'setup.reload': 'Обновить',
  'setup.failed': 'Не получилось: {reason}',
} satisfies LocaleMessages<typeof setupMessages>
