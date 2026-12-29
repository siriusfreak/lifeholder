import { defineMessages } from '../../../i18n/messages.ts'

// «Обзор»: the month and year in review with the Sankey flow (backlog item 10, §9.31). German tax
// terms stay German in both languages (§9.8).
export const reviewMessages = defineMessages({
  en: {
    'nav.title': 'Monthly review',
    'page.title': 'Month and year in review',
    loading: 'Calculating…',
    error: 'Could not load: {reason}',
    retry: 'Retry',
    'kind.label': 'Period',
    'kind.month': 'Month',
    'kind.year': 'Year',
    prev: 'Earlier',
    next: 'Later',
    partial: 'The period is still running: figures as of today.',
    empty: 'No bookings in this period in this view.',
    'scope.household':
      'Shared only: joint accounts and what was shared. Private spending and private payslips never show here.',
    'scope.mine': 'Only your accounts and your bookings on joint accounts.',
    'scope.all':
      "Everything you see: your private and the shared data. Your spouse's private data never shows here.",

    'kpi.income': 'Income',
    'kpi.spending': 'Spending',
    'kpi.investedSub': 'invested {amount}, {delta}',
    'kpi.saved': 'Left over',
    'kpi.rate': 'savings rate {rate}',
    'kpi.vsPrev': '{delta} vs previous period',
    'kpi.noPrev': 'no data for the previous period',

    'sankey.title': 'Where the money went',
    'sankey.label': 'Money flow: income → all money → categories, investments and what was left',
    'sankey.note':
      'Transfers between your own accounts do not count; refunds and reimbursements reduce the purchase’s category; loans to people do not count at all.',
    'sankey.from': 'From',
    'sankey.to': 'To',
    'sankey.amount': 'Amount',
    'sankey.ofIncome': '{share} of income',
    'sankey.ofGross': '{share} of gross pay',
    'sankey.scrollHint':
      'The chart is wider than the screen: scroll it sideways. The table below has the same amounts.',
    'income.backNote':
      'A minus: more went out under this income category than came in (e.g. salary paid back to the employer). That is no spending: such bookings reduce the income. If the category is wrong, fix it in Money.',
    'node.hub': 'All money',
    'node.gross': 'Gross · {who}',
    'node.me': 'you',
    'node.partner': 'spouse',
    'node.taxes': 'Lohnsteuer, Soli, KiSt',
    'node.social': 'Sozialversicherung',
    'node.bav': 'bAV',
    'node.unbooked': 'Net pay not on these accounts',
    'node.shares': 'Shares in the equity plan',
    'node.sharesAt': 'Shares · {plan}',
    'node.extra': 'Salary without a payslip',
    'node.refunds': 'Refunds above spending',
    'node.incomeBack': 'Paid back: {name}',
    'node.reserves': 'From reserves',
    'node.invested': 'Invested',
    'node.kept': 'Left on the accounts',
    'cat.uncategorized': 'Uncategorised',
    'cat.more': 'Everything else',
    'cat.incomeOther': 'Other income',

    'spend.title': 'Spending by category',
    'spend.category': 'Category',
    'spend.amount': 'Now',
    'spend.prev': 'Previous',
    'spend.lastYear': 'A year ago',
    'spend.none': 'No spending.',
    'income.title': 'Income',

    'changes.title': 'What changed',
    'changes.previous': 'Against the previous period',
    'changes.lastYear': 'Against the same month last year',
    'changes.row': '{from} → {to}',
    'changes.none': 'No notable changes.',

    'unusual.title': 'Unusual spending',
    'unusual.titleYear': 'Largest payments',
    'unusual.category': '{category}: {amount}, usually {baseline}',
    'unusual.booking': '{name} · {category}',
    'unusual.bookingBase': 'usually {baseline} per payment',
    'unusual.none': 'Nothing unusual.',

    'merchants.title': 'Where most money went',
    'merchants.count': '{n} payments',

    'subs.title': 'Subscriptions',
    'subs.monthly': '{amount} a month for {n} active',
    'subs.new': 'New',
    'subs.changed': 'Price changed',
    'subs.cancelled': 'Cancelled',
    'subs.suggested': 'found, not confirmed',
    'subs.none': 'No changes.',
    'subs.priceRow': '{old} → {new}',

    'months.title': 'By month',
    'months.month': 'Month',
    'months.income': 'Income',
    'months.spending': 'Spending',
    'months.saved': 'Left over',

    'payroll.title': 'Pay: from gross to net',
    'payroll.who': 'Who',
    'payroll.gross': 'Gross',
    'payroll.taxes': 'Taxes',
    'payroll.social': 'Social',
    'payroll.bav': 'bAV',
    'payroll.net': 'Net',
    'payroll.shares': 'of which in shares',
    'payroll.sharesNote':
      'RSU vests (and an ESPP discount) are part of the gross pay and taxed through payroll, but delivered as shares to the plan’s depot rather than as money: their value at vest less the shares sold or withheld for the tax. Selling those shares later is not salary and does not count here.',
    'payroll.note':
      'From the Lohnsteuerbescheinigung or the payslips. A spouse shows in the household review only after sharing their payslips.',
  },
  lazy: import.meta.glob('./reviewMessages.[a-z][a-z].ts', { import: 'default' }),
})
