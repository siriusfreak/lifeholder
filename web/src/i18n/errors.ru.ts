import type { errorMessages } from './errors.ts'
import type { LocaleMessages } from './messages.ts'

// Russian of errorMessages (errors.ts), in the main bundle.
export default {
  'error.unauthenticated': 'сессия истекла, войдите снова',
  'error.forbidden': 'нет доступа',
  'error.not_a_member': 'этот аккаунт не участник семьи',
  'error.not_found': 'не найдено (возможно, уже удалено или не общее)',
  'error.not_owner': 'изменять может только владелец',
  'error.too_large': 'файл слишком большой',
  'error.unsupported_type':
    'такой тип файла не поддерживается (PDF, JPEG, PNG, GIF, WebP, текст, CSV, XML)',
  'error.empty_file': 'файл пустой',
  'error.bad_request': 'некорректный запрос',
  'error.invalid': 'проверьте введённые данные',
  'error.csrf': 'запрос отклонён защитой от подделки, обновите страницу',
  'error.unsupported_media_type': 'неподдерживаемый формат запроса',
  'error.method_not_allowed': 'действие недоступно',
  'error.conflict': 'состояние изменилось, обновите страницу',
  'error.internal': 'ошибка сервера, попробуйте позже',
  'error.bad_tracking_number': 'это не похоже на трек-номер',
  'error.unknown_carrier': 'не удалось определить перевозчика — выберите его',
  // Each household-size reason (ADR 0008 §7) next to its two-member name of the previous
  // releases: the server may answer either while clients move over.
  'error.shared_by_other_member': 'этот счёт уже общий у другого участника семьи',
  'error.shared_by_spouse': 'этот счёт уже общий у другого участника семьи',
  'error.other_members_entries': 'в этом кошельке есть записи других участников семьи',
  'error.spouse_entries': 'в этом кошельке есть записи других участников семьи',
  'error.settle_needs_two_adults':
    'расчёты между нами доступны только семье ровно из двух взрослых',
  'error.network': 'нет связи с сервером',
  'error.unknown': 'неизвестная ошибка ({status})',
} satisfies LocaleMessages<typeof errorMessages>
