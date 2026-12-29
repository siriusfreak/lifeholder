import type { LocaleMessages } from '../../../i18n/messages.ts'
import type { healthMessages } from './i18n.ts'

// Russian of healthMessages (i18n.ts), loaded when Russian is first used.
export default {
  'health.ok': 'лента в порядке',
  'health.okHint': 'Баланс банка сходится с загруженными проводками, синхронизация свежая.',
  'health.drift': 'расхождение {amount}',
  'health.driftHint':
    'Банк сообщает баланс {reported}, а проводки дают {computed}. Вероятно, банк не передал проводку или она загружена дважды.',
  'health.stale': 'нет синхронизации с {date}',
  'health.staleHint': 'Больше 72 часов без успешной синхронизации, хотя согласие банка действует.',
  'health.gap': 'нет проводок с {date}',
  'health.gapHint': 'Проводок нет уже {n} дн. — намного дольше обычного для этого счёта.',
  'health.duplicates': 'возможные дубли: {n}',
  'health.duplicatesHint': 'Проверьте их в «Проверке»: одна операция могла загрузиться дважды.',
  'health.accept': 'Принять баланс',
  'health.acceptHint': 'Считать баланс банка верным: расхождение понятно.',
  'health.failed': 'Не получилось: {reason}',
  'debit.title': 'Списания на проверку',
  'debit.hint':
    'Lastschrift от нового получателя или заметно больше обычного. По мандату банк вернёт деньги в течение 8 недель (§675x BGB), без мандата — до 13 месяцев.',
  'debit.reason.new_creditor': 'новый получатель',
  'debit.reason.new_mandate': 'новый мандат',
  'debit.reason.amount_jump': 'больше обычного (обычно {median})',
  'debit.returnBy': 'вернуть до {date}',
  'debit.returnByHint': 'Последний день, чтобы потребовать возврат через банк.',
  'debit.overdue': 'срок возврата прошёл {date}',
  'debit.ok': 'Всё в порядке',
  'debit.open': 'Операция',
  'debit.shared': 'общий счёт',
} satisfies LocaleMessages<typeof healthMessages>
