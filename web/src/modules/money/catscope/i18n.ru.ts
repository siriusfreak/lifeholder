import type { LocaleMessages } from '../../../i18n/messages.ts'
import type { catMessages } from './i18n.ts'

// Russian of catMessages (i18n.ts), loaded when Russian is first used.
export default {
  'scope.open': 'Применить к…',
  'scope.close': 'Как обычно',
  'scope.legend': 'Применить категорию к',
  'scope.loading': 'Считаем…',
  'scope.one': 'Только этой операции',
  'scope.oneHint': 'Ничего не запоминаем для продавца',
  'scope.merchant': 'Всем от «{who}» — с этого момента',
  'scope.merchantHint': 'Правило; сейчас в проверке: {n}',
  'scope.retro': 'Всем от «{who}» — и задним числом',
  'scope.retroHint': 'Изменится операций: {n}',
  'scope.locked': 'закреплено сверкой: {n}',
  'scope.protected': 'задано вручную: {n} (не трогаем)',
  'scope.shadowed': 'другое правило важнее: {n}',
  'scope.existing': 'Ваше правило для «{who}» ({category}) будет обновлено.',
  'scope.intermediary':
    '«{who}» — платёжный посредник: под его именем много разных магазинов, поэтому только эта операция.',
  'scope.noKey': 'У операции нет продавца — только эта операция.',
  'scope.never': 'Никогда не угадывать автоматически для «{who}»',
  'scope.neverHint':
    'Такие операции пойдут на проверку без подсказки; ваши правила по-прежнему работают. Сейчас угадано автоматически: {n}.',
  'scope.done.one': 'Сохранено только для этой операции.',
  'scope.done.merchant': 'Сохранено, правило для «{who}» включено; изменено ещё: {n}.',
  'scope.done.locked': 'Не тронуто из-за сверки: {n}.',
  'scope.sample': 'Что изменится',

  'noauto.title': 'Не угадывать автоматически',
  'noauto.hint':
    'Для этих продавцов категорию решаете только вы: правило или ручной выбор. Видно только вам.',
  'noauto.empty': 'Список пуст. Отметить продавца можно в карточке операции: «Применить к…».',
  'noauto.remove': 'Убрать',
  'noauto.field.merchant': 'продавец',
  'noauto.field.counterparty': 'получатель',

  'pv.toggle': 'Сначала показать, что будет добавлено',
  'pv.loading': 'Читаем «{file}»…',
  'pv.title': 'Предпросмотр «{file}»',
  'pv.account': 'Счёт: {name}',
  'pv.accountNew': 'Будет создан счёт «{name}»',
  'pv.cards': 'Карты в файле: {cards}',
  'pv.period': 'Период: {from} — {to}',
  'pv.again': 'Этот файл уже импортирован {date}.',
  'pv.excluded':
    'Строк, исключённых при прошлом импорте: {n}. Они не будут добавлены, пока вы снова не отметите их.',
  'pv.excludedRow': 'исключена в прошлый раз',
  'pv.counts':
    'Новых: {new} · уже есть: {dup} · из другого источника: {other} · старше даты начала: {old}',
  'pv.possible':
    'Возможно, повторы: {n} — проверьте и снимите галочку, если это одна и та же операция.',
  'pv.pairs':
    'Вторая сторона перевода между своими счетами: {n} — будет связана, в расходах один раз.',
  'pv.overlap':
    'Похоже, это тот же счёт, что «{name}» ({source}): совпадают {n} операций по дате и сумме.',
  'pv.overlapUse': 'Импортировать в «{name}»',
  'pv.commit': 'Импортировать {n}',
  'pv.cancel': 'Отмена',
  'pv.more': 'Показаны первые {shown} из {total}.',
  'pv.include': 'Импортировать строку {n}',
  'pv.status.new': 'новая',
  'pv.status.duplicate': 'уже есть',
  'pv.status.other_source': 'из другого источника',
  'pv.status.too_old': 'старше даты начала',
  'pv.reason.same_reference': 'тот же номер операции',
  'pv.reason.same_booking': 'та же дата, сумма и назначение',
  'pv.reason.repeated_reference': 'номер повторяется в файле',
  'pv.reason.same_day_amount': 'та же дата и сумма',
  'pv.reason.near_day_amount': 'та же сумма в пределах 3 дней',
  'pv.reason.own_account_pair': 'вторая сторона на своём счёте',
  'pv.matched': '{reason}: {name}, {date}, {account}',
  'pv.source.enablebanking': 'банк онлайн',
  'pv.source.camt053': 'CAMT',
  'pv.source.mt940': 'MT940',
  'pv.source.csv': 'CSV',
  'pv.source.cash': 'наличные',
  'pv.source.file': 'файл',
  'pv.col.date': 'Дата',
  'pv.col.name': 'Кто / назначение',
  'pv.col.amount': 'Сумма',
  'pv.col.status': 'Что будет',
} satisfies LocaleMessages<typeof catMessages>
