import { create } from '@bufbuild/protobuf'
import { screen, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MoneySchema } from '../../gen/lifeholder/common/v1/money_pb.ts'
import {
  GetSubscriptionSummaryResponseSchema,
  UpcomingKind,
  UpcomingSchema,
} from '../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import { renderKit } from '../../ui/kit/testing.tsx'
import { UpcomingCalendar } from './Calendar.tsx'

const charge = (id: string, name: string, date: string, amount: string, currency = 'EUR') =>
  create(UpcomingSchema, {
    subscriptionId: id,
    name,
    kind: UpcomingKind.CHARGE,
    date,
    amount: create(MoneySchema, { amount, currency }),
    currency,
  })

describe('«Списания»', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    // 30.11, 12:00 in Berlin: nothing is charged in November any more.
    vi.setSystemTime(new Date('2026-11-30T11:00:00Z'))
  })
  afterEach(() => vi.useRealTimers())

  it('shows the month of the next charge with its own sum per currency, and pages back', async () => {
    const summary = create(GetSubscriptionSummaryResponseSchema, {
      upcoming: [
        charge('s1', 'Muster Telekom', '2026-12-05', '39.95'),
        charge('s2', 'Muster Cloud', '2026-12-21', '2.99'),
        charge('s3', 'Muster Games', '2026-12-28', '9.99', 'USD'),
      ],
    })
    const { user } = renderKit(<UpcomingCalendar summary={summary} onOpen={() => {}} />)
    const cal = screen.getByTestId('subs-calendar')
    expect(within(cal).getByRole('heading')).toHaveTextContent('Списания в декабре')
    expect(cal).toHaveTextContent('Декабрь 2026')
    const total = within(cal).getByTestId('subs-cal-total')
    expect(total).toHaveTextContent(/42,94\s?€/)
    expect(total).toHaveTextContent(/9,99\s?\$/)
    expect(within(cal).getAllByTestId('subs-strip-item')).toHaveLength(3)
    // The 30-day window ends in December: no further month.
    expect(within(cal).getByTestId('subs-cal-next')).toBeDisabled()
    await user.click(within(cal).getByTestId('subs-cal-prev'))
    expect(within(cal).getByRole('heading')).toHaveTextContent('Списания в ноябре')
    expect(within(cal).queryAllByTestId('subs-strip-item')).toHaveLength(0)
    expect(within(cal).getByTestId('subs-cal-prev')).toBeDisabled()
  })
})
