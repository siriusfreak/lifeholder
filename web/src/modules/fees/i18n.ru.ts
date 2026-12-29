import type { LocaleMessages } from '../../i18n/messages.ts'
import type { messages } from './i18n.ts'

// Russian of messages (i18n.ts), loaded when Russian is first used.
export default {
  'page.title': 'Комиссии и скрытые расходы',
  'page.lead':
    'Что семья заплатила банкам, картам, PayPal/Klarna, брокеру и кредиторам за последние 12 месяцев — из выписок, писем и подписок. Наценку за валюту сравниваем с курсом ЕЦБ на дату валютирования. Каждая строка видна так же, как её источник: общий счёт — обоим, личный — только владельцу.',
  'page.window': '{from} — {to}',
  'page.checked': 'Проверено {date}',
  loading: 'Загрузка…',
  error: 'Не загрузилось: {reason}',
  retry: 'Повторить',
  failed: 'Не получилось: {reason}',
  'check.now': 'Проверить сейчас',
  'check.queued': 'Проверка запущена',

  'kpi.paid': 'Заплачено за 12 мес.',
  'kpi.paidSub.one': '{count} списание',
  'kpi.paidSub.few': '{count} списания',
  'kpi.paidSub.many': '{count} списаний',
  'kpi.estimated': 'Скрытые расходы (оценка)',
  'kpi.estimatedSub': 'подорожания и Ratenzuschlag',
  'kpi.claimed': 'Требуют в Mahnungen',
  'kpi.claimedSub': 'ещё не оплачено',
  'kpi.perMonth': 'В месяц',

  'hints.title': 'Что сделать',
  'hints.empty': 'Пока советовать нечего — крупных комиссий не нашлось.',
  'hints.hidden': 'Скрытые советы ({count})',
  'hints.hide': 'Скрыть',
  'hints.show': 'Вернуть',
  'hints.task': 'Задача создана',
  'hints.saving': 'Экономия ≈ {amount} в год',
  'hint.free_account':
    '{label}: {paid} за Kontoführung — перейдите на бесплатный счёт или более дешёвый Kontomodell.',
  'hint.card_fee': '{label}: {paid} платы за карту — окупается ли она? Есть бесплатные карты.',
  'hint.fx_card':
    '{label}: {paid} за валюту (Auslandseinsatzentgelt и наценка к курсу ЕЦБ) — за границей платите картой без комиссий.',
  'hint.fx_card.alt':
    '{label}: {paid} за валюту — за границей платите картой «{alt}»: она конвертирует по курсу ЕЦБ.',
  'hint.paypal_fx':
    'PayPal: {paid} на конвертации — выберите оплату в валюте продавца, пусть конвертирует банк карты.',
  'hint.atm':
    '{label}: {paid} за снятие наличных — банкоматы своего банка/группы или Bargeld an der Kasse.',
  'hint.payment':
    '{label}: {paid} комиссий PayPal/Klarna — платите переводом или картой, счета Klarna — до срока.',
  'hint.return_debit':
    '{label}: {paid} за Rücklastschrift — держите деньги к списаниям (видно в прогнозе).',
  'hint.dunning':
    'Mahngebühren и Inkassokosten: {paid} — проверьте письма (уже оплачено? завышено?) и платите вовремя.',
  'hint.broker': '{label}: {paid} комиссий брокера — реже и крупнее, Sparplan или дешёвый брокер.',
  'hint.price_rise':
    '{label} подорожал: +{saving} в год — проверьте Sonderkündigungsrecht и сравните предложения.',
  'hint.pay_yearly':
    '{label}: платите раз в год вместо частями — Ratenzuschlag ≈ {saving} в год (оценка).',
  'link.tax': 'Kontoführungspauschale в налогах',
  'link.dunning': 'Mahnungen',
  'link.subscription': 'Подписка',
  'link.money': 'Операции',
  'link.invest': 'Инвестиции',
  'tax.note':
    'Kontoführungspauschale 16 € в год уже учитывается в налоговой декларации как Werbungskosten (без доказательств) — отдельно считать не нужно.',
  'tax.link': 'Открыть «Налоги»',

  'cat.title': 'По видам',
  'acc.title': 'По счетам',
  'acc.shared': 'общий',
  'acc.dunning': 'Mahnungen и Inkasso',
  'items.title': 'Все комиссии',
  'items.empty': 'Комиссий за 12 месяцев не найдено.',
  'items.filtered': 'Только «{kind}»',
  'items.clear': 'Показать все',
  'items.date': 'Дата',
  'items.broker.trade': 'Комиссия за сделку',
  'items.broker.fee': 'Комиссия брокера',
  'items.kind': 'Вид',
  'items.account': 'Счёт',
  'items.who': 'Кому / что',
  'items.amount': 'Сумма',
  'items.estimated': 'оценка',
  'items.claimed': 'требуют',
  'items.dismissed': 'не комиссия',
  'items.dismiss': 'Не комиссия',
  'items.restore': 'Вернуть',
  'items.open': 'Открыть',
  'items.fx': '{amount} {currency} · ЕЦБ {rate} ({date})',
  'items.fxBank': ' · банк {rate}',
  'items.more': 'Показать ещё ({count})',
  private: 'личное',

  'kind.account': 'Обслуживание счёта',
  'kind.card': 'Плата за карту',
  'kind.fx': 'Auslandseinsatzentgelt',
  'kind.fx_markup': 'Наценка к курсу ЕЦБ',
  'kind.atm': 'Снятие наличных',
  'kind.payment': 'PayPal / Klarna',
  'kind.return_debit': 'Rücklastschrift',
  'kind.dunning': 'Mahngebühren',
  'kind.broker': 'Брокер',
  'kind.price_rise': 'Подорожание подписок',
  'kind.instalment': 'Ratenzuschlag',
  'kind.other': 'Прочие сборы',
} satisfies LocaleMessages<typeof messages>
