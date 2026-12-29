import { defineMessages } from '../../../i18n/messages.ts'

// The words of «Анализ» around the review (money/money-analysis.html): the comparison chips, the
// flow's scheme/table switch, the fees, prices and exchange-rate cards. The review's own words are
// in reviewMessages.ts.
export const analysisMessages = defineMessages({
  en: {
    'page.label': 'Analysis',
    'page.sub': 'Where the money went this month, what fees took and what got dearer.',
    'compare.label': 'Compare',
    'compare.previous': 'with the previous period',
    'compare.lastYear': 'with last year',
    'flow.view': 'View',
    'flow.scheme': 'Diagram',
    'flow.table': 'Table',
    'flow.shares': 'Spending shares',
    'flow.allCategories': 'All categories: {n}',
    'spend.share': 'Share',
    'spend.diff': 'Difference',
    'spend.total': '{n} categories · spending',
    'kpi.fees': 'Fees',
    'kpi.feesSub': '{amount} over 12 months',
    'fees.title': 'Bank fees',
    'fees.period': 'over 12 months',
    'fees.none': 'No fees found.',
    'fees.count': '{n} times',
    'fees.all': 'All fees',
    'fees.saving': 'could save {amount} a year',
    'prices.title': 'Prices',
    'prices.period': 'over 12 months',
    'prices.none': 'No repeat purchases to compare prices yet.',
    'prices.all': 'Full price history',
    'prices.inflation': 'your basket: {pct}%',
    'fx.title': 'ECB rates',
    'fx.latest': 'data as of {date}',
    'fx.off': 'ECB rates are not loaded',
    'fx.none': 'no rates yet',
    loading: 'Working it out…',
    error: 'Did not load: {reason}',
  },
  lazy: import.meta.glob('./messages.[a-z][a-z].ts', { import: 'default' }),
})
