import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import {
  type Letter,
  LetterSource,
  type LetterView,
  LetterViewSchema,
} from '../../gen/lifeholder/utilities/v1/utilities_pb.ts'
import { createFormatters } from '../../i18n/format.ts'
import { type Locale, translate } from '../../i18n/messages.ts'
import { messages } from './i18n.ts'
import { dedupeLetters, formatDiffValue } from './letterDiff.ts'

// Normalise the narrow/no-break spaces Intl puts into numbers and money.
const norm = (s: string) => s.replace(/[  ]/g, ' ')

function fmtIn(locale: Locale) {
  const fmt = createFormatters(locale)
  const t = ((key: string, vars?: Record<string, string | number>) =>
    translate(messages, locale, key as never, vars)) as never
  return (field: string, raw: string) => norm(formatDiffValue(t, fmt, locale, field, raw))
}

describe('formatDiffValue', () => {
  const ru = fmtIn('ru')
  const en = fmtIn('en')

  it('prints days, money and enum keys for people', () => {
    expect(ru('supply_from', '2026-11-14')).toBe('14.11.2026')
    expect(ru('abschlag', '157')).toBe('157,00 €')
    expect(ru('final_bill', '-187.23')).toBe('-187,23 €')
    expect(ru('supply_type', 'basic_supply')).toBe('Grundversorgung')
    expect(ru('supply_type', 'normal')).toBe('Обычный договор')
    expect(ru('price_guarantee_scope', 'excluding_levies')).toBe('без налогов и сборов')
    expect(en('price_guarantee_scope', 'full')).toBe('full')
    expect(ru('customer_number', '4000001')).toBe('4000001')
    expect(ru('supply_type', 'something_new')).toBe('something_new')
    expect(ru('supply_to', '')).toBe('')
  })

  it('spells the notice period with plurals', () => {
    expect(ru('notice', 'anytime')).toBe('в любой момент')
    expect(ru('notice', '4 week anytime')).toBe('4 недели, в любой момент')
    expect(ru('notice', '2 week')).toBe('2 недели')
    expect(ru('notice', '1 month month_end')).toBe('1 месяц, к концу месяца')
    expect(ru('notice', '14 day')).toBe('14 дней')
    expect(en('notice', '1 week')).toBe('1 week')
    expect(en('notice', '3 month')).toBe('3 months')
  })

  it('formats price lines and bonuses, leaving out what is missing', () => {
    expect(ru('prices', '38.62 ct/kWh, 12.5 €/Monat ab 2026-12-01')).toBe(
      '38,62 ct/кВт·ч, 12,50 €/мес. с 01.12.2026',
    )
    expect(ru('prices', '35.4 ct/kWh ab 2026-12-01')).toBe('35,4 ct/кВт·ч с 01.12.2026')
    // The old server text with an empty base fee still reads cleanly.
    expect(ru('prices', '35.4 ct/kWh,  €/Monat ab 2026-12-01')).toBe('35,4 ct/кВт·ч с 01.12.2026')
    expect(en('prices', '12.5 €/Monat')).toBe('€12.50/month')
    expect(ru('bonus', '444 €, 2027-06-01')).toBe('444,00 €, к выплате 01.06.2027')
    expect(ru('bonus', '444 €,')).toBe('444,00 €')
    expect(ru('bonus', '444 €')).toBe('444,00 €')
    expect(ru('readings', '2')).toBe('2 новых показания')
    expect(en('readings', '1')).toBe('1 new reading')
  })
})

function letter(id: string, over: Pick<Partial<Letter>, 'source' | 'kind'> = {}): LetterView {
  return create(LetterViewSchema, {
    letter: {
      id,
      source: LetterSource.EMAIL,
      kind: 'price_change',
      supplier: 'Stadtwerke Beispiel',
      letterDate: '2026-10-01',
      contractId: 'c1',
      mine: true,
      shared: true,
      ...over,
    },
    diffs: [{ field: 'prices', current: '', proposed: '38.62 ct/kWh ab 2026-12-01' }],
    newContract: false,
  })
}

describe('dedupeLetters', () => {
  it('folds the same letter received twice into one card with its copies', () => {
    const groups = dedupeLetters([
      letter('a'),
      letter('b', { source: LetterSource.DOCUMENT }),
      letter('c', { kind: 'contract_confirmation' }),
    ])
    expect(groups.map((g) => [g.lv.letter?.id, g.copies])).toEqual([
      ['a', ['b']],
      ['c', []],
    ])
  })
})
