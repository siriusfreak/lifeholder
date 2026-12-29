import { act, screen, waitFor, within } from '@testing-library/react'
import { HttpResponse, http } from 'msw'
import { describe, expect, it } from 'vitest'
import { HideRuleField, HideRuleOp } from '../../gen/lifeholder/finance/v1/finance_pb.ts'
import { TransactionService } from '../../gen/lifeholder/finance/v1/transactions_pb.ts'
import { cancelIn, confirmIn } from '../../test/confirm.ts'
import { server, setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import type {
  Account,
  BankStatus,
  Category,
  Rule,
  Summary,
  Transaction,
} from '../../test/restTypes.ts'
import { createTestTransport } from '../../test/transport.ts'
import { consentTone, daysUntil, maskIban, monthPeriod } from './financeApi.ts'
import { moneyHref } from './links.ts'
import { legacyViewTarget } from './MoneyPage.tsx'
import { normaliseTxParams } from './useTxParams.ts'

setupMswServer()

const ME = '00000000-0000-0000-0000-000000000001'
const SPOUSE = '00000000-0000-0000-0000-000000000002'

const categories: Category[] = [
  { key: 'housing', kind: 'expense', name_de: 'Wohnen', name_ru: 'Жильё', name_en: 'Housing' },
  {
    key: 'housing.repairs',
    parent: 'housing',
    kind: 'expense',
    name_de: 'Reparatur & Handwerker',
    name_ru: 'Ремонт и мастера',
    name_en: 'Repairs & tradespeople',
    tax_tag: 'handwerker_35a',
  },
  {
    key: 'groceries',
    kind: 'expense',
    name_de: 'Lebensmittel',
    name_ru: 'Продукты',
    name_en: 'Groceries',
  },
  {
    key: 'groceries.supermarket',
    parent: 'groceries',
    kind: 'expense',
    name_de: 'Supermarkt',
    name_ru: 'Супермаркет',
    name_en: 'Supermarket',
  },
]

function tx(over: Partial<Transaction>): Transaction {
  return {
    id: 't1',
    owner_id: ME,
    is_mine: true,
    visibility: 'household',
    account_id: 'a1',
    account_name: 'Musterbank общий',
    booking_date: '2026-11-18',
    amount: { amount: '-860.00', currency: 'EUR' },
    counterparty: 'Malermeister Krüger',
    display_name: 'Malermeister Krüger',
    purpose: 'RE 2026-311 Malerarbeiten Flur',
    merchant: 'Malermeister Krüger',
    category: 'housing.repairs',
    category_source: 'rule',
    category_confidence: 0.95,
    tax_tag: 'handwerker_35a',
    needs_review: false,
    is_transfer: false,
    source: 'camt053',
    created_at: '2026-11-18T10:00:00Z',
    ...over,
  }
}

const inDays = (n: number) => new Date(Date.now() + n * 86_400_000 + 3_600_000).toISOString()

function account(over: Partial<Account>): Account {
  return {
    id: 'a1',
    owner_id: ME,
    is_mine: true,
    visibility: 'household',
    name: 'Musterbank общий',
    bank_name: 'Musterbank',
    iban: 'DE02120300000000202051',
    currency: 'EUR',
    source: 'enablebanking',
    balance: { amount: '1180.44', currency: 'EUR' },
    connection_status: 'active',
    consent_valid_until: inDays(9),
    last_synced_at: '2026-11-20T06:15:00Z',
    transaction_count: 42,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-11-20T06:15:00Z',
    ...over,
  }
}

const summary: Summary = {
  from: '2026-11-01',
  to: '2026-11-30',
  income: { amount: '4120.00', currency: 'EUR' },
  expenses: { amount: '-914.12', currency: 'EUR' },
  net: { amount: '3205.88', currency: 'EUR' },
  transactions: 7,
  review: 1,
  tax_relevant: 2,
  by_category: [],
}

const review = tx({
  id: 't2',
  merchant: 'Amazon',
  counterparty: 'AMZN Mktp DE',
  purpose: 'Bestellung 302-118',
  amount: { amount: '-129.99', currency: 'EUR' },
  account_name: 'ING · мой',
  visibility: 'private',
  needs_review: true,
  suggested_category: 'groceries.supermarket',
})
delete review.category
delete review.category_source
delete review.tax_tag

const suggestion: Rule = {
  id: 'r1',
  owner_id: ME,
  is_mine: true,
  visibility: 'private',
  field: 'merchant',
  op: 'equals',
  value: 'malermeister krueger',
  category: 'housing.repairs',
  status: 'suggested',
  hits: 0,
  created_at: '2026-11-18T10:00:00Z',
  direction: 'any',
  priority: 100,
  name: '',
}

interface Seen {
  txQueries: URLSearchParams[]
  patches: { url: string; body: unknown }[]
  posts: { url: string; body: unknown }[]
  imports: FormData[]
}

function useFinance(
  opts: { bank?: Partial<BankStatus>; accounts?: Account[]; rules?: Rule[] } = {},
): Seen {
  const seen: Seen = { txQueries: [], patches: [], posts: [], imports: [] }
  const bank: BankStatus = { configured: true, connections: [], links: [], ...opts.bank }
  server.use(
    http.get('*/api/finance/categories', () => HttpResponse.json(categories)),
    http.get('*/api/finance/summary', () => HttpResponse.json(summary)),
    http.get('*/api/finance/accounts', () =>
      HttpResponse.json(
        opts.accounts ?? [
          account({}),
          account({
            id: 'a2',
            name: 'ING · мой',
            visibility: 'private',
            consent_valid_until: inDays(120),
          }),
        ],
      ),
    ),
    http.get('*/api/finance/transactions', ({ request }) => {
      const q = new URL(request.url).searchParams
      seen.txQueries.push(q)
      if (q.get('review') === 'true') return HttpResponse.json({ items: [review] })
      return HttpResponse.json({ items: [tx({}), review] })
    }),
    http.get('*/api/finance/transactions/:id', ({ params }) =>
      params.id === 't1' || params.id === 't2'
        ? HttpResponse.json(params.id === 't1' ? tx({}) : review)
        : HttpResponse.json(
            { type: 'about:blank', title: 'not found', status: 404 },
            { status: 404 },
          ),
    ),
    http.patch('*/api/finance/transactions/:id', async ({ request, params }) => {
      const body = await request.json()
      seen.patches.push({ url: `transactions/${params.id}`, body })
      return HttpResponse.json({
        transaction: tx({ category_source: 'user' }),
        suggested_rule: suggestion,
      })
    }),
    http.get('*/api/finance/rules', () => HttpResponse.json(opts.rules ?? [suggestion])),
    http.patch('*/api/finance/rules/:id', async ({ request, params }) => {
      const body = await request.json()
      seen.patches.push({ url: `rules/${params.id}`, body })
      return HttpResponse.json({ ...suggestion, status: 'active' })
    }),
    http.post('*/api/finance/rules', async ({ request }) => {
      const body = await request.json()
      seen.posts.push({ url: 'rules', body })
      return HttpResponse.json({ ...suggestion, id: 'r9', status: 'active' }, { status: 201 })
    }),
    http.get('*/api/finance/imports', () => HttpResponse.json([])),
    http.post('*/api/finance/imports', async ({ request }) => {
      seen.imports.push(await request.formData())
      return HttpResponse.json(
        {
          id: 'i1',
          format: 'camt053',
          filename: 'stmt.xml',
          imported: 3,
          duplicates: 1,
          skipped_old: 2,
          created_at: '2026-11-20T10:00:00Z',
        },
        { status: 201 },
      )
    }),
    http.get('*/api/finance/bank/status', () => HttpResponse.json(bank)),
    http.get('*/api/finance/bank/aspsps', () =>
      HttpResponse.json([
        { name: 'Sparkasse Emsland', country: 'DE' },
        { name: 'N26', country: 'DE', beta: true },
        { name: 'Musterbank', country: 'DE', max_consent_days: 180 },
        { name: 'Beispielsparkasse', country: 'DE' },
        { name: 'Ärzte- und Apothekerbank', country: 'DE' },
      ]),
    ),
    http.post('*/api/finance/bank/links', async ({ request }) => {
      const body = await request.json()
      seen.posts.push({ url: 'links', body })
      return HttpResponse.json(
        { attempt_id: 'l2', url: 'https://tilisy.example/auth/2' },
        { status: 201 },
      )
    }),
    http.post('*/api/finance/accounts/:id/sync', ({ params }) => {
      seen.posts.push({ url: `sync/${params.id}`, body: null })
      return HttpResponse.json({ imported: 2, duplicates: 5, skipped_old: 0 })
    }),
  )
  return seen
}

describe('Money navigation', () => {
  it('deletes a rule and an account only after the dialog', async () => {
    const deleted: string[] = []
    useFinance({
      rules: [{ ...suggestion, status: 'active', name: 'Ремонт' }],
      accounts: [account({ source: 'file' })],
    })
    server.use(
      http.delete('*/api/finance/:what/:id', ({ params }) => {
        deleted.push(`${params.what}/${params.id}`)
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user, router } = renderApp({ path: '/money/rules' })
    const del = await screen.findByRole('button', { name: 'Удалить' })
    await user.click(del)
    await cancelIn(user, 'Удалить правило «Ремонт»?')
    expect(deleted).toEqual([])
    await user.click(del)
    await confirmIn(
      user,
      'Удалить правило «Ремонт»?',
      'Удалить',
      'Уже назначенные категории останутся.',
    )
    await waitFor(() => expect(deleted).toEqual(['rules/r1']))

    await act(() => router.navigate('/money/accounts'))
    const accountDelete = await screen.findByTestId('account-delete')
    await user.click(accountDelete)
    await confirmIn(user, 'Удалить счёт вместе со всеми его транзакциями?', 'Удалить')
    await waitFor(() => expect(deleted).toContain('accounts/a1'))
  })

  it('links accounts and rules to their transactions', async () => {
    useFinance()
    renderApp({ path: '/money/accounts' })
    const links = await screen.findAllByTestId('account-transactions')
    expect(links[0]).toHaveAttribute('href', '/money?period=all&account=a1')
  })

  it('builds links into Money and normalises its params', () => {
    expect(moneyHref({})).toBe('/money')
    expect(moneyHref({ tab: 'review' }, 'mine')).toBe('/money/review?scope=mine')
    expect(moneyHref({ period: '2026-10', category: 'food' })).toBe(
      '/money?period=2026-10&category=food',
    )
    const now = new Date(2026, 10, 20)
    const norm = (q: string) => normaliseTxParams(new URLSearchParams(q), now)?.toString() ?? q
    expect(norm('month=2026-10')).toBe('period=2026-10')
    expect(norm('month=2026-11')).toBe('')
    expect(norm('period=2026-13&tag=bogus&q=')).toBe('')
    expect(norm('period=2026-10')).toBe('period=2026-10')
    // A booking opens with ?open= (app/links.ts).
    expect(moneyHref({ tx: 't1', period: '2026-10' })).toBe(
      '/money?period=2026-10&open=transaction%3At1',
    )
  })
})

describe('Money accounts', () => {
  it('lists accounts with consent state and links a bank with the VPN hint', async () => {
    const seen = useFinance()
    const { user } = renderApp({ path: '/money/accounts' })
    const rows = await screen.findAllByTestId('account-row')
    expect(rows[0]).toHaveTextContent('Musterbank общий')
    expect(rows[0]).toHaveTextContent(/1\s180,44/)
    expect(within(rows[0] as HTMLElement).getByTestId('consent-chip')).toHaveTextContent(
      'истекает через 9 дн.',
    )
    expect(within(rows[1] as HTMLElement).getByTestId('consent-chip')).toHaveTextContent(
      'согласие до',
    )

    const connect = screen.getByTestId('bank-connect')
    expect(connect).toHaveTextContent('VPN')
    await waitFor(() =>
      expect(within(connect).getByTestId('bank-select')).toHaveTextContent('N26 (бета)'),
    )
    await user.selectOptions(within(connect).getByTestId('bank-select'), 'Musterbank')
    await user.click(within(connect).getByTestId('bank-connect-button'))
    const open = await within(connect).findByTestId('bank-open')
    expect(open).toHaveAttribute('href', 'https://tilisy.example/auth/2')
    expect(seen.posts).toContainEqual({
      url: 'links',
      body: { bank_name: 'Musterbank', country: 'DE' },
    })
  })

  it('sorts banks alphabetically and picks the only match of the search', async () => {
    const seen = useFinance()
    const { user } = renderApp({ path: '/money/accounts' })
    const connect = await screen.findByTestId('bank-connect')
    const select = within(connect).getByTestId('bank-select')
    await waitFor(() => expect(select).toHaveTextContent('N26'))
    const names = within(select)
      .getAllByRole('option')
      .slice(1)
      .map((o) => o.textContent)
    expect(names).toEqual([
      'Ärzte- und Apothekerbank',
      'Beispielsparkasse',
      'Musterbank',
      'N26 (бета)',
      'Sparkasse Emsland',
    ])
    await user.type(within(connect).getByRole('searchbox'), 'beispiel')
    expect(select).toHaveValue('Beispielsparkasse')
    await user.click(within(connect).getByTestId('bank-connect-button'))
    await waitFor(() =>
      expect(seen.posts).toContainEqual({
        url: 'links',
        body: { bank_name: 'Beispielsparkasse', country: 'DE' },
      }),
    )
  })

  it('shows a failed link with a retry', async () => {
    const seen = useFinance({
      bank: {
        links: [
          {
            id: 'l1',
            bank_name: 'Musterbank',
            country: 'DE',
            status: 'failed',
            error: 'bank_denied',
            tries: 1,
            created_at: '2026-11-20T09:00:00Z',
          },
        ],
      },
    })
    const { user } = renderApp({ path: '/money/accounts?link=l1' })
    const outcome = await screen.findByTestId('bank-link-outcome')
    expect(outcome).toHaveTextContent('вход в банке отменён')
    await user.click(within(outcome).getByTestId('bank-retry'))
    await waitFor(() =>
      expect(seen.posts).toContainEqual({
        url: 'links',
        body: { bank_name: 'Musterbank', country: 'DE', retry_of: 'l1' },
      }),
    )
    expect(await within(outcome).findByTestId('bank-open')).toBeInTheDocument()
  })

  it('says when the link state is unknown and when banking is not configured', async () => {
    useFinance({ bank: { configured: false } })
    renderApp({ path: '/money/accounts?link_error=invalid_state' })
    expect(await screen.findByTestId('bank-link-outcome')).toHaveTextContent('устарела')
    expect(await screen.findByTestId('bank-not-configured')).toBeInTheDocument()
  })

  it('imports a statement file', async () => {
    const seen = useFinance()
    const { user } = renderApp({ path: '/money/accounts' })
    const card = await screen.findByTestId('import-card')
    const file = new File(['<Document/>'], 'stmt.xml', { type: 'text/xml' })
    // Straight import, without the preview (§9.66).
    await user.click(within(card).getByTestId('import-preview-toggle'))
    await user.upload(within(card).getByTestId('import-file'), file)
    // The file goes up first (plain HTTP), then the import runs (ImportService).
    await waitFor(() =>
      expect(within(card).getByTestId('import-results')).toHaveTextContent(
        'stmt.xml: новых 3, уже было 1, старше даты «Загружать данные начиная с» (Настройки): 2 — пропущены',
      ),
    )
    const form = seen.imports[0]
    if (!form) throw new Error('no import request')
    expect(form.get('visibility')).toBe('private')
    expect(form.get('account_id')).toBeNull()
    expect((form.get('file') as File).name).toBe('stmt.xml')
  })

  it('shows the partner’s shared account without owner actions', async () => {
    useFinance({ accounts: [account({ owner_id: SPOUSE, is_mine: false })] })
    renderApp({ path: '/money/accounts' })
    const row = await screen.findByTestId('account-row')
    expect(row).toHaveTextContent('общий счёт партнёра')
    expect(within(row).queryByTestId('account-share')).toBeNull()
  })
})

describe('Money: PayPal, cards and other countries', () => {
  const loginBank = {
    name: 'Musterbank Direkt',
    country: 'DE',
    beta: true,
    credentials: [
      {
        name: 'userId',
        title: 'Login Name',
        required: true,
        description: 'Personal username for online banking',
      },
    ],
  }

  function mockCountries() {
    window.localStorage.removeItem('lifeholder.bank.country')
    const countries: string[] = []
    server.use(
      http.get('*/api/finance/bank/aspsps', ({ request }) => {
        const c = new URL(request.url).searchParams.get('country') ?? 'DE'
        countries.push(c)
        return HttpResponse.json(
          c === 'FR'
            ? [{ name: 'American Express', country: 'FR' }]
            : [{ name: 'Beispielsparkasse', country: 'DE' }, loginBank],
        )
      }),
    )
    return countries
  }

  it('picks a country (remembered), asks for the bank’s login name and badges beta banks', async () => {
    const seen = useFinance()
    const countries = mockCountries()
    const { user } = renderApp({ path: '/money/accounts' })
    const connect = await screen.findByTestId('bank-connect')
    expect(within(connect).getByTestId('bank-panel-hint')).toHaveTextContent('Control Panel')
    await user.selectOptions(within(connect).getByTestId('bank-country'), 'FR')
    const select = within(connect).getByTestId('bank-select')
    await waitFor(() => expect(select).toHaveTextContent('American Express'))
    expect(countries).toContain('FR')
    expect(window.localStorage.getItem('lifeholder.bank.country')).toBe('FR')
    await user.selectOptions(select, 'American Express')
    await user.click(within(connect).getByTestId('bank-connect-button'))
    await waitFor(() =>
      expect(seen.posts).toContainEqual({
        url: 'links',
        body: { bank_name: 'American Express', country: 'FR' },
      }),
    )

    await user.selectOptions(within(connect).getByTestId('bank-country'), 'DE')
    await waitFor(() => expect(select).toHaveTextContent('Musterbank Direkt (бета)'))
    await user.selectOptions(select, 'Musterbank Direkt')
    expect(within(connect).getByTestId('bank-beta')).toHaveTextContent('бета')
    const button = within(connect).getByTestId('bank-connect-button')
    expect(button).toBeDisabled()
    await user.type(within(connect).getByTestId('bank-credential-userId'), 'max.m')
    expect(within(connect).getByTestId('bank-credentials')).toHaveTextContent('не сохраняются')
    await user.click(button)
    await waitFor(() =>
      expect(seen.posts).toContainEqual({
        url: 'links',
        body: { bank_name: 'Musterbank Direkt', country: 'DE', credentials: { userId: 'max.m' } },
      }),
    )
    window.localStorage.removeItem('lifeholder.bank.country')
  })

  it('tells to link a bank in the Enable Banking Control Panel first', async () => {
    useFinance()
    mockCountries()
    server.use(
      http.post('*/api/finance/bank/links', () =>
        HttpResponse.json(
          {
            type: 'about:blank',
            title: 'Conflict',
            status: 409,
            code: 'bank_not_whitelisted',
            detail: 'restricted mode',
          },
          { status: 409, headers: { 'Content-Type': 'application/problem+json' } },
        ),
      ),
    )
    const { user } = renderApp({ path: '/money/accounts' })
    const connect = await screen.findByTestId('bank-connect')
    const select = within(connect).getByTestId('bank-select')
    await waitFor(() => expect(select).toHaveTextContent('Beispielsparkasse'))
    await user.selectOptions(select, 'Beispielsparkasse')
    await user.click(within(connect).getByTestId('bank-connect-button'))
    expect(await within(connect).findByTestId('bank-connect-error')).toHaveTextContent(
      'Enable Banking Control Panel',
    )
  })

  it('explains a link that failed because the bank is not linked in the Control Panel', async () => {
    useFinance({
      bank: {
        links: [
          {
            id: 'l1',
            bank_name: 'Musterbank Direkt',
            country: 'DE',
            status: 'failed',
            error: 'not_linked_in_panel',
            tries: 1,
            created_at: '2026-11-20T09:00:00Z',
          },
        ],
      },
    })
    mockCountries()
    renderApp({ path: '/money/accounts?link=l1' })
    const outcome = await screen.findByTestId('bank-link-outcome')
    expect(outcome).toHaveTextContent('Control Panel')
    // Musterbank Direkt asks for its login name again before the retry.
    expect(await within(outcome).findByTestId('bank-credential-userId')).toBeInTheDocument()
    expect(within(outcome).getByTestId('bank-retry')).toBeDisabled()
  })

  it('shows account kinds and linked bookings, and changes a kind', async () => {
    const seen = useFinance({
      accounts: [
        account({ id: 'a1', kind: 'checking', linked_count: 3 }),
        account({ id: 'a3', name: 'American Express …21004', kind: 'card', linked_count: 2 }),
      ],
    })
    server.use(
      http.patch('*/api/finance/accounts/:id', async ({ request, params }) => {
        seen.patches.push({ url: `accounts/${params.id}`, body: await request.json() })
        return HttpResponse.json(account({ id: String(params.id), kind: 'wallet' }))
      }),
    )
    const { user } = renderApp({ path: '/money/accounts' })
    const rows = await screen.findAllByTestId('account-row')
    const amex = rows[1] as HTMLElement
    // The owner sees the kind once, as the value of the select (no chip repeating it).
    expect(within(amex).queryByTestId('account-kind')).toBeNull()
    expect(within(amex).getByTestId('account-kind-select')).toHaveValue('card')
    expect(within(amex).getByTestId('account-linked')).toHaveTextContent('связано: 2')
    expect(within(rows[0] as HTMLElement).queryByTestId('account-kind')).toBeNull()
    await user.selectOptions(within(amex).getByTestId('account-kind-select'), 'wallet')
    await waitFor(() =>
      expect(seen.patches).toContainEqual({ url: 'accounts/a3', body: { kind: 'wallet' } }),
    )
  })
})

describe('Money rules', () => {
  it('creates a rule and shows the category tree', async () => {
    const seen = useFinance({ rules: [] })
    const { user } = renderApp({ path: '/money/rules' })
    expect(await screen.findByTestId('rules-empty')).toBeInTheDocument()
    await waitFor(() => expect(screen.getByTestId('category-tree')).toHaveTextContent('Продукты'))
    await user.type(screen.getByTestId('rule-value'), 'REWE')
    await user.selectOptions(screen.getByTestId('rule-category'), 'groceries.supermarket')
    await user.click(screen.getByTestId('rule-submit'))
    await waitFor(() =>
      expect(seen.posts).toContainEqual({
        url: 'rules',
        body: {
          field: 'merchant',
          op: 'equals',
          value: 'REWE',
          category: 'groceries.supermarket',
          visibility: 'private',
        },
      }),
    )
  })
})

describe('Money: rules hiding bookings from the spouse', () => {
  it('lists the owner’s hiding rules and removes one after the dialog', async () => {
    useFinance({ rules: [] })
    const deleted: string[] = []
    const transport = createTestTransport((r) =>
      r.service(TransactionService, {
        listHideRules: () => ({
          rules: [
            {
              id: 'h1',
              field: HideRuleField.MERCHANT,
              op: HideRuleOp.EQUALS,
              value: 'juwelier schmidt',
              label: 'Juwelier Schmidt',
              hidden: 3,
            },
          ],
        }),
        deleteHideRule: (req) => {
          deleted.push(req.id)
          return { shown: 3 }
        },
      }),
    )
    const { user } = renderApp({ path: '/money/rules', transport })
    const card = await screen.findByTestId('hide-rules')
    expect(card).toHaveTextContent('Скрыто от Олега')
    const row = await within(card).findByTestId('hide-rule-row')
    expect(row).toHaveTextContent('Juwelier Schmidt')
    expect(row).toHaveTextContent('мерчант: juwelier schmidt · скрыто операций: 3')
    await user.click(within(row).getByTestId('hide-rule-delete'))
    await confirmIn(
      user,
      'Удалить правило?',
      'Удалить',
      'Операции, которые оно скрыло (3), снова увидит Олег.',
    )
    await waitFor(() => expect(deleted).toEqual(['h1']))
  })
})

describe('helpers', () => {
  it('computes periods, consent tone and masks IBANs', () => {
    expect(monthPeriod('2026-02')).toEqual({ from: '2026-02-01', to: '2026-02-28' })
    expect(monthPeriod('2024-02')).toEqual({ from: '2024-02-01', to: '2024-02-29' })
    const now = new Date('2026-11-20T00:00:00Z')
    expect(daysUntil('2026-11-30T12:00:00Z', now)).toBe(10)
    expect(consentTone(10, 'active')).toBe('amber')
    expect(consentTone(30, 'active')).toBe('teal')
    expect(consentTone(30, 'expired')).toBe('red')
    expect(consentTone(-1, 'active')).toBe('red')
    expect(maskIban('DE02120300000000202051')).toBe('DE02 … 2051')
  })
})

describe('legacyViewTarget', () => {
  it('sends ?view= outside the views tab where it belongs', () => {
    expect(legacyViewTarget('/money', '?view=overview&scope=mine')).toBe(
      '/money/analysis?scope=mine',
    )
    expect(legacyViewTarget('/money', '?view=forecast')).toBe('/plan/forecast')
    expect(legacyViewTarget('/money/', '?view=transactions')).toBe('/money')
    expect(legacyViewTarget('/money/rules', '?view=v1')).toBe('/money/views?view=v1')
  })

  it('leaves the views tab and links without ?view= alone', () => {
    expect(legacyViewTarget('/money/views', '?view=v1')).toBeNull()
    expect(legacyViewTarget('/money', '?tx=t1')).toBeNull()
  })
})
