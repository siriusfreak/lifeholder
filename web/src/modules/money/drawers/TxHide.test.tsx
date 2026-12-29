import { create } from '@bufbuild/protobuf'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import {
  HouseholdSchema,
  MemberSchema,
  Role,
} from '../../../gen/lifeholder/identity/v1/identity_pb.ts'
import { setTestMe, testMe, testSpouseId } from '../../../test/identity.ts'
import { setupMswServer } from '../../../test/msw.ts'
import { renderApp } from '../../../test/renderApp.tsx'
import { financeServer, type RestAccount, type RestTransaction } from '../financeTestServer.ts'

// Hiding a booking from some members (ADR 0008 §3) in the booking's drawer: a household of three
// picks whom to hide from; a household of two sees the section it saw before.

setupMswServer()

const ME = testMe.id
const THIRD = '00000000-0000-0000-0000-000000000003'

const today = new Date()
const day = `${today.getFullYear()}-${String(today.getMonth() + 1).padStart(2, '0')}-02`

function tx(over: Partial<RestTransaction> & { hidden_from?: string[] } = {}): RestTransaction {
  return {
    id: 't1',
    owner_id: ME,
    is_mine: true,
    visibility: 'household',
    account_id: 'a1',
    account_name: 'Musterbank общий',
    booking_date: day,
    amount: { amount: '-480.00', currency: 'EUR' },
    counterparty: 'Muster GmbH',
    display_name: 'Muster GmbH',
    purpose: 'RE 2026-311',
    merchant: 'Muster GmbH',
    category: 'housing',
    category_source: 'rule',
    needs_review: false,
    is_transfer: false,
    receipt_count: 0,
    source: 'camt053',
    created_at: '2026-11-18T10:00:00Z',
    ...over,
  } as RestTransaction
}

const account: RestAccount = {
  id: 'a1',
  owner_id: ME,
  is_mine: true,
  visibility: 'household',
  name: 'Musterbank общий',
  bank_name: 'Musterbank',
  iban: 'DE02120300000000202051',
  currency: 'EUR',
  source: 'file',
  transaction_count: 1,
  kind: 'checking',
  kind_manual: false,
  linked_count: 0,
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-11-20T06:15:00Z',
} as RestAccount

function threeMembers() {
  const household = testMe.household
  if (!household) throw new Error('test profile without a household')
  const third = create(MemberSchema, {
    id: THIRD,
    email: 'third@example.test',
    displayName: 'Ира',
    role: Role.MEMBER,
    isMe: false,
  })
  setTestMe({
    household: create(HouseholdSchema, { ...household, members: [...household.members, third] }),
  })
}

function render(transactions: RestTransaction[]) {
  const server = financeServer({
    transactions,
    accounts: [account],
    categories: [
      { key: 'housing', kind: 'expense', name_de: 'Wohnen', name_ru: 'Жильё', name_en: 'Housing' },
    ],
  })
  return {
    ...renderApp({ path: '/money?open=transaction:t1', transport: server.transport }),
    calls: server.calls,
  }
}

describe('TxHide', () => {
  it('hides from the members ticked in a household of three', async () => {
    threeMembers()
    const { calls, user } = render([tx()])
    const dialog = await screen.findByRole('dialog', { name: 'Muster GmbH' })
    const section = await within(dialog).findByTestId('tx-hide')
    const boxes = within(section).getAllByTestId('tx-hide-member')
    expect(boxes.map((b) => b.textContent)).toEqual(['Олег', 'Ира'])
    expect(within(section).getByTestId('tx-hide-one')).toHaveTextContent('Скрыть от Олега и Иры')
    // Leaving Ира unticked hides from Олег only; she sees it as the owner's private booking.
    await user.click(within(boxes[1] as HTMLElement).getByRole('checkbox'))
    expect(within(section).getByTestId('tx-hide-one')).toHaveTextContent('Скрыть от Олега')
    expect(section).toHaveTextContent('Остальные увидят её как вашу личную операцию.')
    await user.click(within(section).getByTestId('tx-hide-one'))
    await waitFor(() =>
      expect(calls.setTransactionHidden?.[0]).toMatchObject({
        id: 't1',
        hidden: true,
        hiddenFrom: [testSpouseId],
      }),
    )
    await user.click(within(section).getByTestId('tx-hide-rule'))
    await waitFor(() =>
      expect(calls.createHideRule?.[0]).toMatchObject({
        transactionId: 't1',
        hiddenFrom: [testSpouseId],
      }),
    )
  })

  it('hides from everyone when every member stays ticked, and from nobody unticked', async () => {
    threeMembers()
    const { calls, user } = render([tx()])
    const dialog = await screen.findByRole('dialog', { name: 'Muster GmbH' })
    const section = await within(dialog).findByTestId('tx-hide')
    expect(section).toHaveTextContent(
      'Не увидят операцию, её категорию и сумму в общих итогах: Олег и Ира.',
    )
    await user.click(within(section).getByTestId('tx-hide-one'))
    await waitFor(() =>
      expect(calls.setTransactionHidden?.[0]).toMatchObject({
        id: 't1',
        hidden: true,
        hiddenFrom: [],
      }),
    )
    for (const box of within(section).getAllByTestId('tx-hide-member')) {
      await user.click(within(box).getByRole('checkbox'))
    }
    expect(within(section).getByTestId('tx-hide-one')).toBeDisabled()
    expect(section).toHaveTextContent('Выберите, от кого скрыть.')
  })

  it('names the members a booking is hidden from', async () => {
    threeMembers()
    render([tx({ visibility: 'private', hidden_by: 'user', hidden_from: [THIRD] })])
    const dialog = await screen.findByRole('dialog', { name: 'Muster GmbH' })
    expect(await within(dialog).findByTestId('tx-hidden-chip')).toHaveTextContent('скрыто от Иры')
    const notice = await within(dialog).findByTestId('tx-hidden')
    expect(notice).toHaveTextContent('Скрыто от Иры')
    expect(notice).toHaveTextContent('Скрыто от: Ира. Остальные видят её как вашу личную операцию')
  })

  it('names everyone else for a booking hidden from all of them', async () => {
    threeMembers()
    render([tx({ visibility: 'private', hidden_by: 'rule' })])
    const dialog = await screen.findByRole('dialog', { name: 'Muster GmbH' })
    const notice = await within(dialog).findByTestId('tx-hidden')
    expect(notice).toHaveTextContent('Скрыто от Олега и Иры правилом')
    expect(notice).toHaveTextContent('остальные участники не видят эту операцию')
  })

  it('shows a household of two no member choice', async () => {
    const { calls, user } = render([tx()])
    const dialog = await screen.findByRole('dialog', { name: 'Muster GmbH' })
    const section = await within(dialog).findByTestId('tx-hide')
    expect(within(section).queryByTestId('tx-hide-from')).toBeNull()
    expect(within(section).getByTestId('tx-hide-one')).toHaveTextContent('Скрыть от Олега')
    expect(section).toHaveTextContent(
      'Олег не увидит операцию, её категорию и сумму в общих итогах. Баланс счёта не меняется.',
    )
    await user.click(within(section).getByTestId('tx-hide-one'))
    await waitFor(() =>
      expect(calls.setTransactionHidden?.[0]).toMatchObject({
        id: 't1',
        hidden: true,
        hiddenFrom: [],
      }),
    )
  })
})
