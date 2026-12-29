import type { ServiceImpl } from '@connectrpc/connect'
import { screen, waitFor, within } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { CashReceiptSource, CashService, EntryKind } from '../../gen/lifeholder/cash/v1/cash_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { CategoryKind, CategoryService } from '../../gen/lifeholder/finance/v1/categories_pb.ts'
import { TaxTag } from '../../gen/lifeholder/finance/v1/finance_pb.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport } from '../../test/transport.ts'
import { memoryStore } from './queue.ts'
import { setQueueStore } from './useQueue.ts'

setupMswServer()
afterEach(() => setQueueStore(null))

const eur = (amount: string) => ({ amount, currency: 'EUR' })

// An in-memory CashService with two wallets (Anna's own and the shared one) and the categories.
function cash(impl: Partial<ServiceImpl<typeof CashService>> = {}) {
  const calls: Record<string, unknown[]> = {}
  const seen = (name: string, req: unknown) => {
    calls[name] ??= []
    calls[name].push(req)
  }
  const transport = createTestTransport((router) => {
    router.service(CategoryService, {
      listCategories: () => ({
        categories: [
          {
            key: 'groceries',
            kind: CategoryKind.EXPENSE,
            nameDe: 'L',
            nameRu: 'Продукты',
            nameEn: 'Groceries',
          },
          {
            key: 'income.gift',
            kind: CategoryKind.INCOME,
            nameDe: 'G',
            nameRu: 'Подарки',
            nameEn: 'Gifts',
          },
          {
            key: 'housing.repairs',
            kind: CategoryKind.EXPENSE,
            nameDe: 'R',
            nameRu: 'Ремонт и мастера',
            nameEn: 'Repairs',
            taxTag: TaxTag.HANDWERKER_35A,
          },
          {
            key: 'transfers.internal',
            kind: CategoryKind.TRANSFER,
            nameDe: 'U',
            nameRu: 'Переводы',
            nameEn: 'Transfers',
          },
        ],
      }),
    })
    router.service(CashService, {
      getCashOverview: () => ({
        wallets: [
          {
            id: 'w1',
            name: 'Наличные Анны',
            balance: eur('54.30'),
            monthIn: eur('100.00'),
            monthOut: eur('45.70'),
            visibility: Visibility.PRIVATE,
            isMine: true,
            feeds: true,
          },
          {
            id: 'w2',
            name: 'Общие наличные',
            balance: eur('20.00'),
            visibility: Visibility.HOUSEHOLD,
            isMine: true,
          },
        ],
        recentCategories: ['groceries'],
        unrecordedReceipts: [
          {
            id: 'rd1',
            source: CashReceiptSource.DOCUMENT,
            merchant: 'Bäckerei Muster',
            total: eur('7.40'),
            date: '2026-11-20',
          },
        ],
      }),
      listCashWithdrawals: () => ({
        items: [
          {
            transactionId: 'tx-w',
            accountName: 'Musterbank',
            date: '2026-11-22',
            amount: eur('-100.00'),
            name: 'Geldautomat',
            linkable: true,
          },
          {
            transactionId: 'tx-in',
            accountName: 'Musterbank',
            date: '2026-11-02',
            amount: eur('-50.00'),
            name: 'Geldautomat',
            walletId: 'w1',
            walletName: 'Наличные Анны',
            isMine: true,
            linkable: true,
          },
        ],
      }),
      createCashEntry: (req) => {
        seen('createCashEntry', req)
        return { entry: { id: 'e1', amount: eur(req.amount) }, created: true }
      },
      countCash: (req) => {
        seen('countCash', req)
        return { count: { id: 'c1', difference: eur('-1.30') } }
      },
      linkCashWithdrawal: (req) => {
        seen('linkCashWithdrawal', req)
        return {}
      },
      unlinkCashWithdrawal: (req) => {
        seen('unlinkCashWithdrawal', req)
        return {}
      },
      listCashEntries: (req) => {
        seen('listCashEntries', req)
        return {
          items: [
            {
              id: 'e-op',
              walletId: 'w1',
              kind: EntryKind.OPENING,
              date: '2026-11-01',
              amount: eur('100.00'),
              isMine: true,
            },
            {
              id: 'e-fix',
              walletId: 'w1',
              kind: EntryKind.SPEND,
              date: '2026-11-10',
              amount: eur('-80.00'),
              category: 'housing.repairs',
              note: 'Klempner',
              isMine: true,
              cash35a: true,
            },
          ],
        }
      },
      deleteCashEntry: (req) => {
        seen('deleteCashEntry', req)
        return {}
      },
      createCashWallet: (req) => {
        seen('createCashWallet', req)
        return { wallet: { id: 'w3', name: req.name } }
      },
      updateCashWallet: (req) => {
        seen('updateCashWallet', req)
        return { wallet: { id: req.id } }
      },
      deleteCashWallet: (req) => {
        seen('deleteCashWallet', req)
        return {}
      },
      ...impl,
    })
  })
  return { calls, transport }
}

describe('cash: the sheet of «＋ Добавить»', () => {
  it('books spending over the page it was opened on, and one more after it', async () => {
    setQueueStore(memoryStore())
    const { calls, transport } = cash()
    const { user, router } = renderApp({ path: '/money?add=cash', transport })
    const sheet = await screen.findByTestId('cash-sheet')
    // What is left in the wallet, and the withdrawal it came from.
    expect(await within(sheet).findByTestId('cash-left')).toHaveTextContent(
      'Наличные Анны: осталось 54,30 €',
    )
    expect(within(sheet).getByTestId('cash-left')).toHaveTextContent('Из снятия 50,00 €')
    await user.type(within(sheet).getByRole('textbox', { name: /Сумма/ }), '12,50')
    await user.type(within(sheet).getByRole('textbox', { name: 'Где' }), 'Bäckerei')
    // The last used category is preselected.
    expect(within(sheet).getByTestId('cash-category')).toHaveValue('groceries')
    expect(
      within(within(sheet).getByTestId('cash-category')).queryByRole('option', {
        name: 'Переводы',
      }),
    ).toBeNull()
    await user.click(within(sheet).getByTestId('cash-another'))
    await waitFor(() =>
      expect(calls.createCashEntry).toEqual([
        expect.objectContaining({
          walletId: 'w1',
          amount: '12.50',
          category: 'groceries',
          note: 'Bäckerei',
          clientId: expect.any(String),
        }),
      ]),
    )
    // «Ещё одну» keeps the sheet open with an empty amount.
    expect(within(sheet).getByRole('textbox', { name: /Сумма/ })).toHaveValue('')
    expect(router.state.location.pathname).toBe('/money')

    // Money received, into the shared wallet, yesterday; «Сохранить» closes the sheet.
    await user.click(within(sheet).getByRole('radio', { name: 'Общие наличные' }))
    await user.click(within(sheet).getByRole('radio', { name: 'Доход' }))
    await user.type(within(sheet).getByRole('textbox', { name: /Сумма/ }), '20')
    await user.selectOptions(within(sheet).getByTestId('cash-category'), 'income.gift')
    await user.click(within(sheet).getByRole('button', { name: 'Вчера' }))
    await user.click(within(sheet).getByTestId('cash-save'))
    await waitFor(() => expect(calls.createCashEntry).toHaveLength(2))
    expect(calls.createCashEntry?.[1]).toMatchObject({
      walletId: 'w2',
      amount: '20',
      inflow: true,
      category: 'income.gift',
    })
    await waitFor(() => expect(screen.queryByTestId('cash-sheet')).toBeNull())
    expect(router.state.location.search).toBe('')
  })

  it('asks for an amount before saving', async () => {
    setQueueStore(memoryStore())
    const { calls, transport } = cash()
    const { user } = renderApp({ path: '/money?add=cash', transport })
    const sheet = await screen.findByTestId('cash-sheet')
    await within(sheet).findByTestId('cash-left')
    await user.click(within(sheet).getByTestId('cash-save'))
    expect(await within(sheet).findByText('Введите сумму, например 12,50')).toBeInTheDocument()
    expect(calls.createCashEntry).toBeUndefined()
  })

  it('counts a wallet and puts a withdrawal into one', async () => {
    const { calls, transport } = cash()
    const { user } = renderApp({ path: '/money/accounts?add=cash&mode=count&wallet=w2', transport })
    const sheet = await screen.findByTestId('cash-sheet')
    await user.type(
      await within(sheet).findByRole('textbox', { name: /Сколько в кошельке/ }),
      '18,70',
    )
    await user.click(within(sheet).getByTestId('cash-count-save'))
    await waitFor(() =>
      expect(calls.countCash).toEqual([expect.objectContaining({ id: 'w2', counted: '18.70' })]),
    )
    expect(await screen.findByText(/Разница .1,30 €/)).toBeInTheDocument()

    const { user: u2 } = renderApp({ path: '/money/accounts?add=cash&mode=withdrawal', transport })
    const rows = await screen.findAllByTestId('cash-withdrawal')
    // Only the withdrawal no wallet has yet.
    expect(rows).toHaveLength(1)
    await u2.click(
      within(rows[0] as HTMLElement).getByRole('button', { name: 'В «Наличные Анны»' }),
    )
    await waitFor(() =>
      expect(calls.linkCashWithdrawal).toEqual([
        expect.objectContaining({ id: 'tx-w', walletId: 'w1' }),
      ]),
    )
  })
})

describe('cash: what the old cash page did', () => {
  it('records a receipt paid in cash, warns about §35a, and takes a withdrawal back out', async () => {
    setQueueStore(memoryStore())
    const { calls, transport } = cash()
    const { user, router } = renderApp({ path: '/money/accounts?add=cash', transport })
    const sheet = await screen.findByTestId('cash-sheet')
    const receipt = await within(sheet).findByTestId('cash-receipt')
    expect(receipt).toHaveTextContent('Bäckerei Muster')
    await user.click(within(receipt).getByTestId('cash-receipt-add'))
    await waitFor(() =>
      expect(new URLSearchParams(router.state.location.search).get('receipt')).toBe('document:rd1'),
    )
    expect(await within(sheet).findByTestId('cash-prefill')).toHaveTextContent('Bäckerei Muster')
    expect(within(sheet).getByRole('textbox', { name: /Сумма/ })).toHaveValue('7.40')
    // A §35a category: cash never counts there, and the form says so.
    await user.selectOptions(within(sheet).getByTestId('cash-category'), 'housing.repairs')
    expect(within(sheet).getByTestId('cash-35a')).toHaveTextContent('§35a')
    await user.selectOptions(within(sheet).getByTestId('cash-category'), 'groceries')
    expect(within(sheet).queryByTestId('cash-35a')).toBeNull()
    await user.click(within(sheet).getByTestId('cash-another'))
    await waitFor(() =>
      expect(calls.createCashEntry).toEqual([
        expect.objectContaining({
          amount: '7.40',
          note: 'Bäckerei Muster',
          date: '2026-11-20',
          receiptDocumentId: 'rd1',
        }),
      ]),
    )
    await waitFor(() =>
      expect(new URLSearchParams(router.state.location.search).get('receipt')).toBeNull(),
    )

    // A withdrawal put into the wrong wallet comes back out.
    await user.click(within(sheet).getByRole('radio', { name: /Снятие/ }))
    const linked = await within(sheet).findByTestId('cash-withdrawal-linked')
    expect(linked).toHaveTextContent('в кошельке «Наличные Анны»')
    await user.click(within(linked).getByTestId('cash-withdrawal-unlink'))
    await waitFor(() =>
      expect(calls.unlinkCashWithdrawal).toEqual([expect.objectContaining({ id: 'tx-in' })]),
    )
  })

  it('shows what waits in the offline queue and lets a refused entry go', async () => {
    const store = memoryStore()
    await store.put({
      client_id: 'c-refused',
      body: {
        wallet_id: 'w1',
        amount: '9.99',
        category: 'groceries',
        note: '',
        date: '2026-11-20',
      },
      photo_visibility: 'private',
      queued_at: 1,
      attempts: 1,
      error: 'wallet gone',
    })
    setQueueStore(store)
    const { transport } = cash()
    const { user } = renderApp({ path: '/money/accounts', transport })
    const card = await screen.findByTestId('cash-wallets')
    const refused = await within(card).findByTestId('cash-rejected')
    expect(refused).toHaveTextContent('9,99')
    expect(refused).toHaveTextContent('wallet gone')
    await user.click(within(refused).getByRole('button', { name: 'Удалить' }))
    await waitFor(() => expect(within(card).queryByTestId('cash-rejected')).toBeNull())
    expect(await store.list()).toEqual([])
  })

  it('lists a wallet’s entries with the §35a mark, splits and deletes one', async () => {
    setQueueStore(memoryStore())
    const { calls, transport } = cash()
    const { user } = renderApp({ path: '/money/accounts', transport })
    const wallets = await screen.findAllByTestId('cash-wallet')
    await user.click(within(wallets[0] as HTMLElement).getByTestId('cash-wallet-entries'))
    const entries = await within(wallets[0] as HTMLElement).findAllByTestId('cash-entry')
    expect(calls.listCashEntries).toEqual([expect.objectContaining({ wallet: 'w1' })])
    expect(entries[0]).toHaveTextContent('Начальная сумма')
    expect(entries[1]).toHaveTextContent('Klempner · Ремонт и мастера')
    expect(within(entries[1] as HTMLElement).getByTestId('cash-entry-35a')).toBeInTheDocument()
    expect(within(entries[1] as HTMLElement).getByTestId('cash-entry-split')).toHaveAttribute(
      'href',
      '/money?open=transaction%3Ae-fix',
    )
    await user.click(within(entries[1] as HTMLElement).getByTestId('cash-entry-delete'))
    await user.click(await screen.findByRole('button', { name: 'Удалить' }))
    await waitFor(() =>
      expect(calls.deleteCashEntry).toEqual([expect.objectContaining({ id: 'e-fix' })]),
    )
  })
})

describe('cash: the wallets on Счета', () => {
  it('lists the wallets, opens the sheet for one, creates, edits and deletes', async () => {
    const { calls, transport } = cash()
    const { user, router } = renderApp({ path: '/money/accounts', transport })
    const card = await screen.findByTestId('cash-wallets')
    const wallets = await within(card).findAllByTestId('cash-wallet')
    expect(wallets).toHaveLength(2)
    expect(wallets[0]).toHaveTextContent('Наличные Анны')
    expect(wallets[0]).toHaveTextContent('54,30')
    expect(within(card).getByRole('link', { name: 'Снятия: 1' })).toBeInTheDocument()

    await user.click(within(wallets[1] as HTMLElement).getByTestId('cash-wallet-count'))
    await waitFor(() => expect(router.state.location.search).toBe('?mode=count&wallet=w2&add=cash'))
    expect(await screen.findByTestId('cash-count')).toBeInTheDocument()
    await user.keyboard('{Escape}')
    await waitFor(() => expect(router.state.location.search).toBe(''))

    await user.click(within(card).getByTestId('cash-wallet-new'))
    const name = await screen.findByRole('textbox', { name: 'Название' })
    await user.clear(name)
    await user.type(name, 'Urlaubskasse')
    await user.click(screen.getByRole('checkbox', { name: /Общий кошелёк/ }))
    await user.click(screen.getByTestId('cash-wallet-create'))
    await waitFor(() =>
      expect(calls.createCashWallet).toEqual([
        expect.objectContaining({ name: 'Urlaubskasse', shared: true }),
      ]),
    )

    await user.click(within(wallets[0] as HTMLElement).getByTestId('cash-wallet-edit'))
    await user.click(await screen.findByTestId('cash-wallet-delete'))
    await user.click(await screen.findByRole('button', { name: 'Удалить' }))
    await waitFor(() =>
      expect(calls.deleteCashWallet).toEqual([expect.objectContaining({ id: 'w1' })]),
    )
  })

  it('takes the old address and the home-screen shortcut to Счета and the sheet', async () => {
    const { transport } = cash()
    const { router } = renderApp({ path: '/cash?new=1', transport })
    await waitFor(() =>
      expect(router.state.location.pathname + router.state.location.search).toBe(
        '/money/accounts?add=cash',
      ),
    )
    expect(await screen.findByTestId('cash-sheet')).toBeInTheDocument()
  })
})
