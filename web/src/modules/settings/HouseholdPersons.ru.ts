import type { LocaleMessages } from '../../i18n/messages.ts'
import type { personsMessages } from './HouseholdPersons.tsx'

// Russian of personsMessages (HouseholdPersons.tsx), loaded when Russian is first used.
export default {
  'persons.title': 'Люди',
  'persons.hint':
    'Все, о ком записи семьи: участники и люди без входа (дети). Налоговый расчёт опирается на отношения между ними.',
  'persons.child': 'ребёнок',
  'persons.adult': 'взрослый',
  'rel.married': '{a} и {b}: в браке',
  'rel.registered_partner': '{a} и {b}: зарегистрированное партнёрство',
  'rel.cohabiting': '{a} и {b}: живут вместе, не в браке',
  'rel.parent_of': '{a} и {b}: родитель и ребёнок',
  'rel.since': 'с {date}',
  'confirm.title': 'Подтвердите семейное положение',
  'confirm.text':
    'Налоговый расчёт считает вас ({a} и {b}) супружеской парой (совместная оценка), поэтому lifeholder записал, что вы в браке. Это так?',
  'confirm.married': 'Да, в браке',
  'confirm.partner': 'Зарегистрированное партнёрство',
  'confirm.cohabiting': 'Нет, не в браке',
  'confirm.cohabitingHint':
    'Тогда налоговый расчёт перестанет считать вас вместе: каждый декларирует отдельно.',
  'confirm.failed': 'Не получилось: {reason}',
  someone: 'кто-то',
} satisfies LocaleMessages<typeof personsMessages>
