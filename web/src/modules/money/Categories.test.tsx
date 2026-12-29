import { render, screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import { ReviewItemReason } from '../../gen/lifeholder/finance/v1/categories_pb.ts'
import { TransactionSchema } from '../../gen/lifeholder/finance/v1/finance_pb.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { fromRest } from '../../test/rest.ts'
import type {
  Account,
  Category,
  CategoryExplanation,
  CategoryQueue,
  Rule,
  Summary,
  Transaction,
} from '../../test/restTypes.ts'
import { GROUP_PAGE, hiddenIds, reviewItemFromTx } from './CategoryReviewTab.tsx'
import { catMessages, ruleSummary } from './categoriesI18n.ts'

setupMswServer()

// Generous waits: the suite also runs on a busy machine.
const slow = { timeout: 5000 }

const ME = '00000000-0000-0000-0000-000000000001'

const categories: Category[] = [
  {
    key: 'shopping',
    kind: 'expense',
    name_de: 'Shopping',
    name_ru: 'Покупки',
    name_en: 'Shopping',
  },
  {
    key: 'shopping.online',
    parent: 'shopping',
    kind: 'expense',
    name_de: 'Online-Handel',
    name_ru: 'Онлайн-покупки',
    name_en: 'Online shopping',
  },
  {
    key: 'subscriptions',
    kind: 'expense',
    name_de: 'Abos',
    name_ru: 'Подписки',
    name_en: 'Subscriptions',
  },
]

const summary: Summary = {
  from: '2026-11-01',
  to: '2026-11-30',
  income: { amount: '0.00', currency: 'EUR' },
  expenses: { amount: '0.00', currency: 'EUR' },
  net: { amount: '0.00', currency: 'EUR' },
  transactions: 0,
  review: 2,
  tax_relevant: 0,
  by_category: [],
}

const giro: Account = {
  id: 'a1',
  owner_id: ME,
  is_mine: true,
  visibility: 'private',
  name: 'Giro',
  source: 'file',
  currency: 'EUR',
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
}

const queue: CategoryQueue = {
  total: 3,
  review: 2,
  uncategorised: 0,
  low_confidence: 1,
  truncated: false,
  groups: [
    {
      key: 'm:klarna bank ab',
      kind: 'merchant',
      label: 'Klarna Bank AB',
      count: 3,
      review_count: 2,
      low_count: 1,
      total: { amount: '-90.00', currency: 'EUR' },
      first_date: '2026-11-01',
      last_date: '2026-11-05',
      suggested_category: 'shopping.online',
      accounts: ['Giro'],
      ids: ['t1', 't2', 't3'],
      rule_field: 'merchant',
      rule_value: 'klarna bank ab',
      items: [
        {
          id: 't1',
          booking_date: '2026-11-05',
          amount: { amount: '-40.00', currency: 'EUR' },
          name: 'Klarna Bank AB',
          purpose: 'Ratenkauf 3',
          account_name: 'Giro',
          suggested_category: 'shopping.online',
          reason: 'review',
          shared: false,
          is_mine: true,
        },
      ],
    },
  ],
}

const rule = (over: Partial<Rule>): Rule => ({
  id: 'r1',
  owner_id: ME,
  is_mine: true,
  visibility: 'private',
  field: 'purpose',
  op: 'regex',
  value: 'spotify',
  category: 'subscriptions',
  status: 'active',
  hits: 3,
  created_at: '2026-11-01T00:00:00Z',
  direction: 'any',
  priority: 10,
  name: '',
  ...over,
})

interface Seen {
  posts: { url: string; body: unknown }[]
  puts: unknown[]
}

function useApi(rules: Rule[] = []): Seen {
  const seen: Seen = { posts: [], puts: [] }
  server.use(
    http.get('*/api/finance/categories', () => HttpResponse.json(categories)),
    http.get('*/api/finance/summary', () => HttpResponse.json(summary)),
    http.get('*/api/finance/accounts', () => HttpResponse.json([giro])),
    http.get('*/api/finance/rules', () => HttpResponse.json(rules)),
    http.get('*/api/finance/imports', () => HttpResponse.json([])),
    http.get('*/api/finance/bank/status', () =>
      HttpResponse.json({ configured: true, connections: [], links: [] }),
    ),
    http.get('*/api/finance/links/suggestions', () => HttpResponse.json([])),
    http.get('*/api/finance/category-review', () => HttpResponse.json(queue)),
    http.post('*/api/finance/category-review/apply', async ({ request }) => {
      seen.posts.push({ url: 'apply', body: await request.json() })
      return HttpResponse.json({
        changed: 3,
        skipped: 0,
        rule_created: true,
        rule_applied: 2,
        rule: rule({ field: 'merchant', op: 'equals', value: 'klarna bank ab' }),
      })
    }),
    http.post('*/api/finance/rules/preview', async ({ request }) => {
      seen.posts.push({ url: 'preview', body: await request.json() })
      return HttpResponse.json({
        matches: 2,
        change: 1,
        same: 0,
        protected: 1,
        shadowed: 0,
        review: 0,
        sample: [
          {
            id: 't9',
            booking_date: '2026-11-02',
            amount: { amount: '-9.99', currency: 'EUR' },
            name: 'Spotify',
            account_name: 'Giro',
            category: 'shopping.online',
            needs_review: false,
            outcome: 'change',
          },
        ],
      })
    }),
    http.post('*/api/finance/rules', async ({ request }) => {
      seen.posts.push({ url: 'rules', body: await request.json() })
      return HttpResponse.json(rule({ id: 'r9' }), { status: 201 })
    }),
    http.put('*/api/finance/rules/order', async ({ request }) => {
      seen.puts.push(await request.json())
      return HttpResponse.json(rules)
    }),
    http.post('*/api/finance/rules/:id/apply', ({ params }) => {
      seen.posts.push({ url: `apply-rule/${params.id}`, body: null })
      return HttpResponse.json({ changed: 4, rule: rule({ id: String(params.id) }) })
    }),
  )
  return seen
}

describe('Category check', () => {
  it('settles a merchant group with one decision and makes it a rule', async () => {
    const seen = useApi()
    const { user } = renderApp({ path: '/money/categories' })
    const group = await screen.findByTestId('cat-group', {}, slow)
    expect(within(group).getByTestId('cat-group-label')).toHaveTextContent('Klarna Bank AB')
    expect(screen.getByTestId('cat-queue-counts')).toHaveTextContent('на проверке 2')
    expect(within(group).getByTestId('cat-item-reason')).toHaveTextContent('на проверке')
    // The group's suggestion is preselected; «make it a rule» is on for a group.
    expect(within(group).getByTestId('cat-group-category')).toHaveValue('shopping.online')
    expect(within(group).getByTestId('cat-group-rule')).toBeChecked()
    await user.click(within(group).getByTestId('cat-group-retro'))
    await user.click(within(group).getByTestId('cat-group-apply'))
    await waitForSlow(() =>
      expect(seen.posts).toContainEqual({
        url: 'apply',
        body: {
          ids: ['t1', 't2', 't3'],
          category: 'shopping.online',
          rule: { field: 'merchant', op: 'equals', value: 'klarna bank ab', visibility: 'private' },
          apply_to_existing: true,
        },
      }),
    )
    expect(await screen.findByTestId('cat-group-done', {}, slow)).toHaveTextContent('изменено 3')
  })
})

describe('Category check, hidden bookings and long queues', () => {
  const hiddenTx = (id: string, over: Partial<Transaction> = {}) =>
    ({
      id,
      owner_id: ME,
      is_mine: true,
      visibility: 'private',
      account_id: 'a1',
      account_name: 'Giro',
      booking_date: `2026-11-0${id.slice(1)}`,
      amount: { amount: '-25.00', currency: 'EUR' },
      counterparty: 'KLARNA BANK',
      display_name: 'Klarna Bank AB',
      purpose: `Ratenkauf ${id}`,
      merchant: 'Klarna',
      needs_review: true,
      is_transfer: false,
      ...over,
    }) as Transaction

  it('turns a loaded booking into a row of its group', () => {
    const loaded = (tx: Transaction) => reviewItemFromTx(fromRest(TransactionSchema, tx))
    expect(loaded(hiddenTx('t2'))).toMatchObject({
      id: 't2',
      name: 'Klarna Bank AB',
      reason: ReviewItemReason.REVIEW,
      shared: false,
    })
    expect(
      loaded(hiddenTx('t3', { needs_review: false, category: 'shopping.online' })).reason,
    ).toBe(ReviewItemReason.LOW_CONFIDENCE)
    expect(loaded(hiddenTx('t3', { needs_review: false })).reason).toBe(
      ReviewItemReason.UNCATEGORISED,
    )
    expect(hiddenIds({ ids: ['t1', 't2', 't3'] }, queue.groups[0]?.items ?? [])).toEqual([
      't2',
      't3',
    ])
  })

  it('shows the rest of a group before applying to all of it', async () => {
    useApi()
    server.use(
      http.get('*/api/finance/transactions/:id', ({ params }) =>
        HttpResponse.json(hiddenTx(String(params.id))),
      ),
    )
    const { user } = renderApp({ path: '/money/categories' })
    const group = await screen.findByTestId('cat-group', {}, slow)
    expect(within(group).getAllByTestId('cat-item')).toHaveLength(1)
    const more = within(group).getByTestId('cat-group-more')
    expect(more).toHaveTextContent('Ещё 2 в группе')
    await user.click(more)
    await waitForSlow(() => expect(within(group).getAllByTestId('cat-item')).toHaveLength(3))
    expect(group).toHaveTextContent('Ratenkauf t3')
    expect(within(group).queryByTestId('cat-group-more')).toBeNull()
  })

  it('renders a long queue in pages of groups', async () => {
    useApi()
    const base = queue.groups[0] as CategoryQueue['groups'][number]
    const groups = Array.from({ length: GROUP_PAGE + 3 }, (_, i) => ({
      ...base,
      key: `g${i}`,
      label: `Shop ${i}`,
    }))
    server.use(
      http.get('*/api/finance/category-review', () => HttpResponse.json({ ...queue, groups })),
    )
    const { user } = renderApp({ path: '/money/categories' })
    await screen.findAllByTestId('cat-group', {}, slow)
    expect(screen.getAllByTestId('cat-group')).toHaveLength(GROUP_PAGE)
    await user.click(screen.getByTestId('cat-groups-more'))
    expect(screen.getAllByTestId('cat-group')).toHaveLength(GROUP_PAGE + 3)
    expect(screen.queryByTestId('cat-groups-more')).toBeNull()
  })
})

describe('Rule editor', () => {
  it('previews a regex rule with an amount range and creates it for existing bookings', async () => {
    const seen = useApi()
    const { user } = renderApp({ path: '/money/rules' })
    await screen.findByTestId('rules-empty', {}, slow)
    const form = screen.getByTestId('rule-form')
    await user.selectOptions(within(form).getByTestId('rule-field'), 'purpose')
    await user.selectOptions(within(form).getByTestId('rule-op'), 'regex')
    await user.type(within(form).getByTestId('rule-value'), 'spotify')
    await user.type(within(form).getByTestId('rule-min'), '5')
    await user.type(within(form).getByTestId('rule-max'), '20,5')
    await user.selectOptions(within(form).getByTestId('rule-direction'), 'debit')
    await waitForSlow(() =>
      expect(within(form).getByTestId('rule-category').querySelectorAll('option').length).toBe(4),
    )
    await user.selectOptions(within(form).getByTestId('rule-category'), 'subscriptions')
    expect(await within(form).findByTestId('rule-preview-row', {}, slow)).toHaveTextContent(
      'Spotify',
    )
    expect(within(form).getByTestId('rule-preview')).toHaveTextContent('изменит 1')
    await user.click(within(form).getByTestId('rule-retro'))
    await user.click(within(form).getByTestId('rule-submit'))
    await waitForSlow(() =>
      expect(seen.posts).toContainEqual({
        url: 'rules',
        body: {
          field: 'purpose',
          op: 'regex',
          value: 'spotify',
          category: 'subscriptions',
          visibility: 'private',
          direction: 'debit',
          amount_min: '5',
          amount_max: '20.5',
          apply_to_existing: true,
        },
      }),
    )
  })

  it('reorders rules and applies one to existing bookings', async () => {
    const seen = useApi([rule({ id: 'r1' }), rule({ id: 'r2', value: 'netflix', priority: 20 })])
    const { user } = renderApp({ path: '/money/rules' })
    const rows = await screen.findAllByTestId('rule-row', {}, slow)
    expect(rows[0]).toHaveTextContent('назначение регулярное выражение /spotify/')
    await user.click(within(rows[1] as HTMLElement).getByTestId('rule-up'))
    await waitForSlow(() => expect(seen.puts).toContainEqual({ ids: ['r2', 'r1'] }))
    await user.click(within(rows[0] as HTMLElement).getByTestId('rule-apply'))
    await waitForSlow(() => expect(seen.posts).toContainEqual({ url: 'apply-rule/r1', body: null }))
  })

  it('dates «applied» by the household’s day (Europe/Berlin), not UTC', async () => {
    // 23:30 UTC on the 20th is already the 21st in Berlin.
    useApi([rule({ id: 'r1', applied_at: '2026-11-20T23:30:00Z' })])
    renderApp({ path: '/money/rules' })
    const row = await screen.findByTestId('rule-row', {}, slow)
    expect(row).toHaveTextContent('применено 21.11.2026')
  })
})

describe('Why this category', () => {
  it('explains a rule, a keyword and a pair', async () => {
    const { WhyLines } = await import('./CategoryWhy.tsx')
    const { I18nProvider } = await import('../../i18n/I18nProvider.tsx')
    const cats = {
      list: categories,
      name: (k: string | null | undefined) => k ?? '',
      german: (k: string | null | undefined) => k ?? '',
    }
    const cases: [CategoryExplanation, string][] = [
      [
        {
          category: 'subscriptions',
          category_source: 'user_rule',
          needs_review: false,
          rule_gone: false,
          by_me: false,
          rule: rule({ amount_min: '5.00' }),
        },
        'Правило: назначение регулярное выражение /spotify/ · от 5.00 €',
      ],
      [
        {
          category: 'housing.broadcast',
          category_source: 'rule',
          hard: 'keyword',
          keyword: 'beitragsservice',
          needs_review: false,
          rule_gone: false,
          by_me: false,
        },
        'в тексте есть «beitragsservice»',
      ],
      [
        {
          category: 'shopping.online',
          category_source: 'llm',
          confidence: 0.78,
          model: 'anthropic/claude',
          needs_review: false,
          rule_gone: false,
          by_me: false,
          now_rule: rule({}),
        },
        'Уверенность 78%',
      ],
      [
        {
          category: 'income.reimbursement',
          category_source: 'story',
          confidence: 0.9,
          needs_review: false,
          rule_gone: false,
          by_me: false,
        },
        'Часть истории',
      ],
    ]
    for (const [e, text] of cases) {
      const { unmount } = render(
        <I18nProvider initialLocale="ru">
          <WhyLines e={e} cats={cats} t={(k, v) => translateRu(k, v)} />
        </I18nProvider>,
      )
      const body = screen.getByTestId('tx-why-body')
      expect(body).toHaveTextContent(text)
      if (e.category_source === 'story') {
        expect(body).not.toHaveTextContent('Категории пока нет')
        expect(body).not.toHaveTextContent('Уверенность')
      }
      unmount()
    }
  })

  it('summarises rule conditions', () => {
    const r = rule({
      field: 'any',
      value: '',
      amount_max: '3.00',
      direction: 'debit',
      account_name: 'Giro',
    })
    expect(ruleSummary(r, (k, v) => translateRu(k, v))).toBe('до 3.00 € · расход · Giro')
  })
})

function translateRu(
  key: keyof (typeof catMessages)['ru'],
  vars?: Record<string, string | number>,
) {
  return catMessages.ru[key].replace(/\{(\w+)\}/g, (m, n: string) =>
    vars?.[n] === undefined ? m : String(vars[n]),
  )
}

function waitForSlow<T>(fn: () => T): Promise<T> {
  return waitFor(fn, slow)
}
