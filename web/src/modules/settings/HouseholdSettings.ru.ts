import type { LocaleMessages } from '../../i18n/messages.ts'
import type { householdMessages } from './HouseholdSettings.tsx'

// Russian of householdMessages (HouseholdSettings.tsx), loaded when Russian is first used.
export default {
  'where.title': 'Где живёт домохозяйство',
  'where.hint':
    'Страна и регион задают праздники и сроки, часовой пояс — календарный день, адрес — место в письмах. Модули переходят на эти настройки постепенно, а до того следуют настройкам установки.',
  'where.ownerOnly': 'Изменить их может только владелец.',
  'where.edit': 'Изменить',
  'where.save': 'Сохранить',
  'where.cancel': 'Отмена',
  'where.saved': 'Сохранено.',
  'field.country': 'Страна',
  'field.region': 'Регион',
  'field.regionHint':
    'Код ISO 3166-2, например DE-BY для Баварии; у страны без регионов — код страны.',
  'field.regionInvalid': 'Регион страны {country}: {country} или {country}-…',
  'field.timezone': 'Часовой пояс',
  'field.currency': 'Валюта',
  'field.locale': 'Язык по умолчанию',
  'field.localeHint': 'для участников, которые не выбрали свой',
  'field.address': 'Адрес',
  'field.street': 'Улица и дом',
  'field.postalCode': 'Индекс',
  'field.postalCodeInvalid': 'Только буквы, цифры, пробелы и дефисы',
  'field.locality': 'Город',
  'value.none': 'не указан',
} satisfies LocaleMessages<typeof householdMessages>
