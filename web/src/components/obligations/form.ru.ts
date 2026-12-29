import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './form.tsx'

// Russian of messages (form.tsx), loaded when Russian is first used.
export default {
  required: 'Заполните поле',
  invalid: 'Проверьте значение',
  number: 'Введите число',
  money: 'Введите сумму, например 12,50',
  date: 'Укажите дату',
  tooLong: 'Слишком длинно',
  failed: 'Не получилось: {reason}',
} satisfies LocaleMessages<typeof messages>
