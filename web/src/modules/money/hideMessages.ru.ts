import type { LocaleMessages } from '../../i18n/messages.ts'
import type { hideMessages } from './hideMessages.ts'

// Russian of hideMessages (hideMessages.ts), loaded when Russian is first used.
export default {
  'hide.title': 'Видимость',
  'hide.button': 'Скрыть от {gen}',
  'hide.rule': 'Скрывать всё от «{who}»',
  'hide.hint':
    '{name} не увидит операцию, её категорию и сумму в общих итогах. Баланс счёта не меняется.',
  'hide.ruleHint':
    'Правило ваше: {name} его не видит и не подтверждает. Скроются и прошлые, и новые операции.',
  'hide.hidden': 'Скрыто от {gen}',
  'hide.hiddenRule': 'Скрыто от {gen} правилом',
  'hide.hiddenSub': 'Видно только вам: {name} не видит эту операцию нигде в приложении.',
  'hide.show': 'Показать снова',
  'hide.chip': 'скрыто от {gen}',
  'hide.done': 'Операция скрыта от {gen}',
  'hide.shown': 'Операция снова видна обоим',
  'hide.ruleDone': 'Правило создано, скрыто операций: {n}',
  'hide.intermediary':
    'Это платёж через посредника (PayPal, Klarna…): правило скрыло бы все такие платежи. Скройте эту операцию отдельно.',
  'hide.failed': 'Не получилось: {reason}',
  'rules.title': 'Скрыто от {gen}',
  'rules.lead':
    'Ваши правила: операции общих счетов этим получателям видны только вам. {name} не видит ни этих операций, ни самих правил.',
  'rules.empty': 'Правил нет. Скрыть получателя можно из карточки операции: «Скрывать всё от …».',
  'rules.count': 'скрыто операций: {n}',
  'rules.field.merchant': 'мерчант',
  'rules.field.counterparty': 'получатель',
  'rules.field.iban': 'IBAN',
  'rules.op.contains': 'содержит',
  'rules.remove': 'Удалить',
  'rules.removeLabel': 'Удалить правило «{label}»',
  'rules.removeTitle': 'Удалить правило?',
  'rules.removeMessage': 'Операции, которые оно скрыло ({n}), снова увидит {name}.',
  'rules.removed': 'Правило удалено, снова видно операций: {n}',
  'hide.from': 'Скрыть от',
  'hide.hintMany':
    'Не увидят операцию, её категорию и сумму в общих итогах: {name}. Баланс счёта не меняется.',
  'hide.hintSome': 'Остальные увидят её как вашу личную операцию.',
  'hide.hiddenSubAll':
    'Видно только вам: остальные участники не видят эту операцию нигде в приложении.',
  'hide.hiddenSubSome':
    'Скрыто от: {name}. Остальные видят её как вашу личную операцию, без этой пометки.',
  'hide.shownAll': 'Операция снова видна всем',
  'hide.noneChosen': 'Выберите, от кого скрыть.',
} satisfies LocaleMessages<typeof hideMessages>
