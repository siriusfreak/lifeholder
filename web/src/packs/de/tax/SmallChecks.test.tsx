import type { MessageInitShape } from '@bufbuild/protobuf'
import { screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { PRIVACY_KEY } from '../../../app/privacy.tsx'
import { Visibility } from '../../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  TaxBavCheckStatus,
  type TaxChecksSchema,
  TaxFreibetragVariant,
  TaxKiStCheckStatus,
} from '../../../gen/lifeholder/tax/v1/tax_pb.ts'
import { eur, ME, preloadViews, taxTransport } from '../../../modules/tax/fixtures.test-utils.ts'
import { setupMswServer } from '../../../test/msw.ts'
import { renderApp } from '../../../test/renderApp.tsx'

// The German pack's cards under the findings of «Декларация → проверки» (pack.ts): the small
// checks of the year (§9.64).

setupMswServer()
preloadViews()

afterEach(() => {
  localStorage.clear()
  delete document.documentElement.dataset.privacy
})

const checks: MessageInitShape<typeof TaxChecksSchema> = {
  year: 2026,
  bav: [
    {
      personUserId: ME,
      person: 'Anna',
      employer: 'Muster GmbH',
      months: 12,
      conversion: eur('2400.00'),
      employerPaid: eur('200.00'),
      dueRate: '0.15',
      due: eur('360.00'),
      shortfall: eur('160.00'),
      ratio: '0.0833',
      status: TaxBavCheckStatus.BELOW,
      visibility: Visibility.PRIVATE,
    },
  ],
  freibetrag: {
    variant: TaxFreibetragVariant.NEXT,
    baseYear: 2026,
    targetYear: 2027,
    opensOn: '2026-10-01',
    deadline: '2027-11-30',
    months: 12,
    sa: eur('1770.00'),
    agb: eur('0.00'),
    credit35aX4: eur('0.00'),
    joint: eur('1770.00'),
    testSum: eur('1770.00'),
    limit: eur('600.00'),
    eligible: true,
    total: eur('1770.00'),
    persons: [
      {
        personUserId: ME,
        person: 'Anna',
        wkOver: eur('0.00'),
        share: '1770.00',
        total: eur('1770.00'),
        monthly: eur('147.50'),
        netMonthly: eur('44.25'),
      },
    ],
  },
  fsa: {
    limit: eur('2000.00'),
    joint: true,
    used: eur('1700.00'),
    foreign: eur('0.00'),
    needsChange: true,
    rows: [
      {
        broker: 'Musterbank',
        personUserIds: [ME],
        income: eur('1500.00'),
        used: eur('1500.00'),
        withheld: eur('214.00'),
        proposed: eur('1700.00'),
        visibility: Visibility.HOUSEHOLD,
      },
    ],
  },
  kist: [
    {
      personUserId: ME,
      person: 'Anna',
      churchSet: false,
      wage: eur('810.00'),
      capital: eur('0.00'),
      status: TaxKiStCheckStatus.WITHHELD,
      visibility: Visibility.PRIVATE,
    },
  ],
  elster: [
    {
      emailId: 'e1',
      providedOn: '2026-11-18',
      taxYear: 2025,
      bekanntgabe: '2026-11-23',
      appealUntil: '2026-12-23',
      appealOpen: true,
    },
  ],
}

describe('Декларация → проверки: the small checks', () => {
  const withChecks = (c: MessageInitShape<typeof TaxChecksSchema>) =>
    taxTransport({ findings: [], tax: { getTaxChecks: () => ({ checks: c }) } })

  it('shows the bAV subsidy, the Freibetrag, the FSA split, church tax and the ELSTER mail', async () => {
    const { transport } = withChecks(checks)
    renderApp({ path: '/papers/tax/2026/declaration/checks', transport })
    const bav = await screen.findByTestId('tax-checks-bav-row')
    expect(within(bav).getByTestId('tax-checks-bav-status').textContent).toBe('ниже 15 %')
    expect(within(bav).getByTestId('tax-checks-bav-ratio').textContent).toMatch(/8,3/)
    expect(screen.getByTestId('tax-checks-fb-intro').textContent).toMatch(/30\.11\.2027/)
    expect(screen.getAllByTestId('tax-checks-fb-person')).toHaveLength(1)
    expect(screen.getByTestId('tax-checks-fb-test').textContent).toMatch(/пройдена/)
    expect(screen.getByTestId('tax-checks-fsa-change')).toBeTruthy()
    expect(screen.getByTestId('tax-checks-fsa-row').textContent).toMatch(/Musterbank/)
    expect(screen.getByTestId('tax-checks-kist-row').textContent).toMatch(/не указана/)
    const elster = screen.getByTestId('tax-checks-elster-row')
    expect(within(elster).getByTestId('tax-checks-elster-appeal').textContent).toBe('23.12.2026')
    expect(within(elster).getByTestId('tax-checks-elster-status').textContent).toMatch(
      /скачайте PDF/,
    )
  })

  it('says what is missing when nothing applies', async () => {
    const { transport } = withChecks({ year: 2026 })
    renderApp({ path: '/papers/tax/2026/declaration/checks', transport })
    expect((await screen.findByTestId('tax-checks-bav')).textContent).toMatch(
      /нет Entgeltumwandlung/,
    )
    expect(screen.getByTestId('tax-checks-freibetrag').textContent).toMatch(/1 ноября/)
    expect(screen.getByTestId('tax-checks-fsa').textContent).toMatch(/Нет данных/)
    expect(screen.getByTestId('tax-checks-kist').textContent).toMatch(/совпадает/)
    expect(screen.getByTestId('tax-checks-elster').textContent).toMatch(/нет/)
  })

  // §9.64 × §9.65: privacy mode masks every amount of the checks.
  it('masks the amounts in privacy mode', async () => {
    localStorage.setItem(PRIVACY_KEY, 'on')
    const { transport } = withChecks(checks)
    renderApp({ path: '/papers/tax/2026/declaration/checks', transport })
    const bav = await screen.findByTestId('tax-checks-bav-row')
    expect(bav.textContent).toContain('•••')
    for (const id of [
      'tax-checks-bav-row',
      'tax-checks-fb-person',
      'tax-checks-fsa-row',
      'tax-checks-kist-row',
    ]) {
      const text = screen.getByTestId(id).textContent ?? ''
      for (const digits of [
        '2 400',
        '2400',
        '360,00',
        '1 770',
        '214,00',
        '1 500',
        '1 700',
        '810',
      ]) {
        expect(text.replace(/ | /g, ' ')).not.toContain(digits)
      }
    }
    expect(screen.getByTestId('tax-checks-fb-test').textContent).not.toMatch(/9\s?800/)
  })
})
