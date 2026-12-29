import type { LocaleMessages } from '../../i18n/messages.ts'
import type { eqpMessages } from './EquatePlusFlow.tsx'

// Russian of eqpMessages (EquatePlusFlow.tsx), loaded when Russian is first used.
export default {
  'eqp.loading': 'Читаем «{file}»…',
  'eqp.vestTitle': 'Вестинг EquatePlus · «{file}»',
  'eqp.transferTitle': 'Перевод из EquatePlus · «{file}»',
  'eqp.vestShares':
    '{shares} акций по {price} {ccy}, налог по данным плана {tax} {ccy} ({grants} гранта)',
  'eqp.match': 'Совпадает с расчётным листом за {month}: стоимость {value}.',
  'eqp.matchStc': 'Продано на налог по расчётному листу: {stc}.',
  'eqp.noMatch':
    'Ни один вестинг в расчётных листах не подходит. Укажите дату, ISIN и как уплачен налог.',
  'eqp.ambiguous': 'Подходят несколько вестингов из расчётных листов — укажите дату вестинга.',
  'eqp.candidate': '{month}: {value} (отклонение {off} %)',
  'eqp.date': 'Дата вестинга',
  'eqp.transferDate': 'Дата перевода',
  'eqp.source.given': 'указана вами',
  'eqp.source.plan': 'по данным плана',
  'eqp.source.lots': 'из ваших лотов по этому вестингу',
  'eqp.source.pattern': 'по аналогии с другим вестингом — проверьте',
  'eqp.source.broker': 'по переводу в IBKR',
  'eqp.source.none': 'неизвестна — укажите',
  'eqp.isin': 'ISIN',
  'eqp.taxPaid': 'Налог',
  'eqp.taxPaid.sold': 'продажей части акций (sell-to-cover)',
  'eqp.taxPaid.payroll': 'из зарплаты — все акции остались',
  'eqp.sold': 'Будет продано на налог: {n} акций',
  'eqp.value': 'Стоимость на дату вестинга: {value}, налог плана {tax}',
  'eqp.note.vest_value_differs':
    'Стоимость в расчётном листе отличается от стоимости по данным плана больше чем на 2 %: в цену покупки идёт стоимость из расчётного листа.',
  'eqp.note.basis_plan_price':
    'Расчётный лист к вестингу не найден: цена покупки — по цене плана, без расчётного листка (курс ЕЦБ дня вестинга).',
  'eqp.note.vest_ambiguous':
    'К вестингу подходят несколько расчётных листов — учтено по цене плана, без расчётного листка.',
  'eqp.note.vest_date_moved':
    'Вестинг, учтённый раньше из другого файла, перенесён на дату из данных плана.',
  'eqp.note.vest_booked_elsewhere':
    'Вестинг этого расчётного листа уже учтён из другого файла с другим числом акций — пропущен.',
  'eqp.note.vest_not_booked': 'Вестинг без даты или ISIN пропущен.',
  'eqp.note.currency_assumed': 'Валюта цен в выгрузке не указана — считаем в долларах США.',
  'eqp.note.no_rate': 'Нет курса ЕЦБ на день операции — она пропущена.',
  'eqp.basis': 'Цена покупки — стоимость из расчётного листа: {value}.',
  'eqp.basisPlan': 'Цена покупки — по цене плана, без расчётного листка: {value}.',
  'eqp.saleEur': 'Продажа на налог по цене плана: {value}.',
  'eqp.bookedFrom':
    'Этот вестинг уже учтён из файла «{file}» ({date}, {shares} акций) — второй раз его не учесть.',
  'eqp.done.vestRow': '{date}: {shares} акций, цена покупки {basis}',
  'eqp.done.vestPlan': ' (по цене плана, без расчётного листка)',
  'eqp.done.soldRow': ', продано на налог {sold} за {sale}',
  'eqp.done.moved': ', дата перенесена с {from}',
  'eqp.done.transferRow': 'Перевод {date}: {shares} акций',
  'eqp.done.transferDup': ' — уже учтён',
  'eqp.done.skipped': '{date}: {shares} акций — не учтено',
  'eqp.error.booked': 'этот вестинг уже учтён из файла «{file}»',
  'eqp.note.tax_differs':
    'Налог плана отличается от sell-to-cover в расчётном листе больше чем на 2 %.',
  'eqp.note.tax_from_payroll':
    'В расчётном листе налог удержан из зарплаты: акции на налог не продавались, все остаются в плане.',
  'eqp.note.tax_paid_overridden':
    'Способ уплаты налога выбран вручную и расходится с расчётным листом.',
  'eqp.note.transfer_already_booked': 'Этот перевод уже учтён (из подтверждения).',
  'eqp.note.transfer_not_received':
    'Перевод ещё не найден в IBKR — связь появится после синхронизации.',
  'eqp.transferShares': '{shares} акций · {name}',
  'eqp.receiving':
    'Получено в {account} {date}: перевод между своими счетами, лоты берутся из вестингов.',
  'eqp.duplicate': 'Этот перевод уже учтён — ничего нового не добавится.',
  'eqp.book': 'Учесть',
  'eqp.cancel': 'Отмена',
  'eqp.done.vest': 'Вестинг {date}: {shares} акций.',
  'eqp.done.sold': 'Продано на налог: {sold}.',
  'eqp.done.transfer': 'Перевод {date}: {shares} акций.',
  'eqp.done.linked': 'Связан с переводом в IBKR.',
} satisfies LocaleMessages<typeof eqpMessages>
