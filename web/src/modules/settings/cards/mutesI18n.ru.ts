import type { LocaleMessages } from '../../../i18n/messages.ts'
import type { mutesMessages } from './mutesI18n.ts'

// Russian of mutesMessages (mutesI18n.ts), loaded when Russian is first used.
export default {
  'mutes.title': 'Тише',
  'mutes.intro':
    'Уведомления об одной причине (например, одно неудачное списание) приходят одним сообщением. Отключённые виды больше не присылаются — сами задачи остаются в списках, сводке и календаре.',
  'mutes.none': 'Ничего не отключено.',
  'mutes.suggest': 'Вы закрыли без выполнения {n} таких подряд — не присылать больше?',
  'mutes.mute': 'Не присылать',
  'mutes.decline': 'Оставить',
  'mutes.unmute': 'Снова присылать',
  'mutes.forget': 'Забыть решение',
  'mutes.muted': 'не присылается',
  'mutes.declined': 'оставлено',
  'mutes.example': 'например: {label}',
  'mutes.confirm': 'Не присылать уведомления вида «{kind}»?',
  'mutes.cancel': 'Отмена',
  'mutes.done': 'Готово: «{kind}» больше не присылается.',
  'kind.task': 'Новые задачи',
  'kind.task.user': 'Задачи, добавленные супругом(ой)',
  'kind.task.action': 'Задачи из правил и чата',
  'kind.taskOf': 'Задачи: {name}',
  'kind.tax.deadline_upcoming': 'Налоговые сроки',
  'kind.finance.consent_expiring': 'Согласие банка истекает',
  'kind.subscription.cancellation_due': 'Последний день отмены подписки',
  'kind.subscription.price_changed': 'Подписка подорожала',
  'kind.subscription.charge_missing': 'Нет ожидаемого списания',
  'kind.subscription.charged_twice': 'Двойное списание',
  'log.merged': 'объединено',
  'log.muted': 'отключено',
} satisfies LocaleMessages<typeof mutesMessages>
