import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { enumName } from '../../../api/restShape.ts'
import {
  LinkStoryRequestSchema,
  NamePersonRequestSchema,
  SetStoryExpectationRequestSchema,
  StorySchema,
  StoryStatusSchema,
  TxStorySchema,
} from '../../../gen/lifeholder/finance/v1/stories_pb.ts'
import { setupMswServer } from '../../../test/msw.ts'
import { renderApp } from '../../../test/renderApp.tsx'
import { fromRest, toRest } from '../../../test/rest.ts'
import type { Transaction } from '../../../test/restTypes.ts'
import { financeServer } from '../financeTestServer.ts'
import { orderMembers } from './StoryTimeline.tsx'
import type { Story, TxStory } from './storiesApi.ts'

setupMswServer()

const ME = '00000000-0000-0000-0000-000000000001'
const eur = (amount: string) => ({ amount, currency: 'EUR' })

// A whole chain: tickets, a friend's transfer for them, the money sent back, refund pending.
const chain: Story = {
  id: 'tickets',
  anchor_id: 'tickets',
  title: 'WWW.MUSTER-TICKETS',
  status: 'open',
  net: eur('-49.90'),
  shared: true,
  closed_by_hand: false,
  first_date: '2026-09-14',
  last_date: '2026-09-17',
  members: [
    {
      id: 'tickets',
      booking_date: '2026-09-14',
      amount: eur('-49.90'),
      account_name: 'Sparkasse',
      name: 'WWW.MUSTER-TICKETS',
      role: 'purchase',
      person_named: false,
      is_mine: true,
      shared: true,
    },
    {
      id: 'resale',
      booking_date: '2026-09-15',
      amount: eur('49.90'),
      account_name: 'Sparkasse',
      name: '…0042',
      role: 'reimbursement',
      person: '…0042',
      person_named: false,
      is_mine: true,
      shared: true,
    },
    {
      id: 'back',
      booking_date: '2026-09-17',
      amount: eur('-49.90'),
      account_name: 'Sparkasse',
      name: '…0042',
      role: 'returned',
      person: '…0042',
      person_named: false,
      is_mine: true,
      shared: true,
    },
  ],
  links: [
    { from_id: 'tickets', to_id: 'resale', role: 'reimbursed_by', manual: false, confidence: 0.97 },
    { from_id: 'back', to_id: 'resale', role: 'returned_to', manual: false, confidence: 0.8 },
  ],
  expectations: [
    {
      kind: 'refund',
      amount: eur('49.90'),
      counterparty: 'WWW.MUSTER-TICKETS',
      since: '2026-09-17',
      manual: false,
      overdue: false,
    },
  ],
}

const closed: Story = {
  ...chain,
  id: 'dinner',
  title: 'Osteria Beispiel',
  status: 'closed',
  net: eur('-38.30'),
  expectations: [],
  members: chain.members.slice(0, 2),
  links: chain.links.slice(0, 1),
}

function backTx(): Transaction {
  return {
    id: 'back',
    owner_id: ME,
    is_mine: true,
    visibility: 'household',
    account_id: 'a1',
    account_name: 'Sparkasse',
    booking_date: '2026-09-17',
    amount: eur('-49.90'),
    counterparty: '',
    display_name: '…0042',
    purpose: '',
    merchant: '',
    category: 'transfers.people',
    category_source: 'story',
    needs_review: false,
    is_transfer: false,
    source: 'enablebanking',
    created_at: '2026-09-17T10:00:00Z',
  }
}

// The stories and the drawer are on finance.v1: StoryService answers from the in-memory server
// with the REST-shaped handlers of each test (requests and answers converted like the contract
// tests do). status is the REST filter («open», «closed») or null for all.
function rig(h: {
  list?: (status: string | null) => Story[]
  tx?: (id: string) => TxStory
  expect?: (id: string, body: unknown) => TxStory
  link?: (body: unknown) => TxStory
  people?: (body: unknown) => void
}) {
  const txStory = (x: TxStory) => fromRest(TxStorySchema, x)
  return financeServer(
    { transactions: [], others: [backTx()] },
    {
      stories: {
        listStories: (req) => ({
          stories: (
            h.list?.(req.status ? enumName(StoryStatusSchema, req.status) : null) ?? []
          ).map((x) => fromRest(StorySchema, x)),
        }),
        getTransactionStory: (req) => ({
          story: txStory(h.tx?.(req.id) ?? { can_edit: false, candidates: [] }),
        }),
        setStoryExpectation: (req) => {
          const { id, ...body } = toRest(SetStoryExpectationRequestSchema, req) as { id: string }
          return { story: txStory(h.expect?.(id, body) ?? { can_edit: true, candidates: [] }) }
        },
        linkStory: (req) => ({
          story: txStory(
            h.link?.(toRest(LinkStoryRequestSchema, req)) ?? { can_edit: true, candidates: [] },
          ),
        }),
        namePerson: (req) => {
          h.people?.(toRest(NamePersonRequestSchema, req))
          return {}
        },
      },
    },
  ).transport
}

describe('Stories', () => {
  it('shows the story in the drawer and names the person and records a debt', async () => {
    const puts: { url: string; body: unknown }[] = []
    const story: TxStory = { story: chain, candidates: [], can_edit: true }
    const transport = rig({
      tx: () => story,
      list: () => [chain],
      expect: (id, body) => {
        puts.push({ url: `expectation/${id}`, body })
        return story
      },
      people: (body) => puts.push({ url: 'people', body }),
    })
    const { user } = renderApp({ path: '/money/stories?tx=back', transport })
    const section = await screen.findByTestId('tx-story')
    const members = await within(section).findAllByTestId('story-member')
    expect(members).toHaveLength(3)
    expect(members[2]).toHaveTextContent('эта операция')
    expect(within(section).getByTestId('story-expectation')).toHaveTextContent('ждём возврат')
    // The derived expectation is there already: no «event cancelled» button for it.
    expect(within(section).queryByTestId('story-cancelled')).toBeNull()

    await user.click(within(members[1] as HTMLElement).getByTestId('story-name'))
    await user.type(within(section).getByTestId('story-name-input'), 'коллега Аня')
    await user.click(within(section).getByText('Сохранить имя'))
    await waitFor(() =>
      expect(puts).toContainEqual({
        url: 'people',
        body: { tx_id: 'resale', name: 'коллега Аня' },
      }),
    )

    await user.click(within(section).getByTestId('story-owed'))
    await user.type(within(section).getByTestId('story-owed-amount'), '20,50')
    await user.type(within(section).getByTestId('story-owed-who'), 'Аня')
    await user.click(within(section).getByText('Сохранить'))
    await waitFor(() =>
      expect(puts).toContainEqual({
        url: 'expectation/back',
        body: { kind: 'owed', amount: '20,50', counterparty: 'Аня' },
      }),
    )
  })

  it('offers candidates for a booking without a story and links one', async () => {
    const posts: unknown[] = []
    const transport = rig({
      tx: () => ({
        can_edit: true,
        candidates: [
          {
            role: 'returned_to',
            confidence: 0.7,
            from_id: 'back',
            to_id: 'resale',
            tx: {
              id: 'resale',
              account_id: 'a1',
              account_name: 'Sparkasse',
              booking_date: '2026-09-15',
              amount: eur('49.90'),
              name: 'Konzertkasse Musterstadt …0042',
              source: 'enablebanking',
              shared: true,
            },
          },
        ],
      }),
      link: (body) => {
        posts.push(body)
        return { story: chain, candidates: [], can_edit: true }
      },
    })
    const { user } = renderApp({ path: '/money/stories?tx=back', transport })
    const cand = await screen.findByTestId('story-candidate')
    expect(cand).toHaveTextContent('похоже на возврат перевода')
    await user.click(within(cand).getByTestId('story-add'))
    await waitFor(() =>
      expect(posts).toContainEqual({ a_id: 'back', b_id: 'resale', role: 'returned_to' }),
    )
  })

  it('folds the marks of a booking without a story and hides «close» on a story that closed itself', async () => {
    let reply: TxStory = { can_edit: true, candidates: [] }
    const transport = rig({ tx: () => reply })
    const { user, unmount } = renderApp({ path: '/money/stories?tx=back', transport })
    const section = await screen.findByTestId('tx-story')
    expect(within(section).queryByTestId('story-cancelled')).toBeNull()
    expect(within(section).queryByTestId('story-owed')).toBeNull()
    await user.click(within(section).getByTestId('story-marks'))
    expect(within(section).getByTestId('story-cancelled')).toBeInTheDocument()
    expect(within(section).getByTestId('story-owed')).toBeInTheDocument()
    unmount()

    reply = { can_edit: true, candidates: [], story: closed }
    renderApp({ path: '/money/stories?tx=back', transport })
    const again = await screen.findByTestId('tx-story')
    await within(again).findAllByTestId('story-member')
    expect(within(again).queryByTestId('story-close')).toBeNull()
  })

  it('puts a refund after the purchase it refunds on the same day', () => {
    const [purchase, payback, back] = chain.members as [
      Story['members'][number],
      Story['members'][number],
      Story['members'][number],
    ]
    const sameDay = [
      { ...back, booking_date: '2026-09-14' },
      { ...payback, id: 'refund', role: 'refund' as const, booking_date: '2026-09-14' },
      purchase,
    ]
    expect(orderMembers(sameDay).map((m) => m.role)).toEqual(['purchase', 'refund', 'returned'])
    // Different days keep date order whatever the role.
    expect(
      orderMembers([{ ...payback, booking_date: '2026-09-01' }, purchase]).map((m) => m.role),
    ).toEqual(['reimbursement', 'purchase'])
  })
})
