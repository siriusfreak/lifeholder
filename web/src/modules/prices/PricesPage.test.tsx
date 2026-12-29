import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { MoneySchema } from '../../gen/lifeholder/common/v1/money_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  BaseUnit,
  type GetPriceProductRequest,
  type ListPriceProductsRequest,
  PriceService,
  type Product,
  ProductGroup,
  ProductSchema,
  type Purchase,
  PurchaseSchema,
  PurchaseSourceKind,
  type Summaries,
  SummariesSchema,
  type Summary,
  SummarySchema,
} from '../../gen/lifeholder/prices/v1/prices_pb.ts'
import { meInEnglish } from '../../test/identity.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport } from '../../test/transport.ts'
import { changeTone, defaultBasket, defaultTab, sortProducts } from './api.ts'
import pricesModule from './index.ts'
import { lastByShop, PAGE, sparkValues } from './PricesPage.tsx'

const eur = (amount: string) => create(MoneySchema, { amount, currency: 'EUR' })

// Invented shops and products only.
const purchase = (over: MessageInitShape<typeof PurchaseSchema> = {}): Purchase =>
  create(PurchaseSchema, {
    date: '2026-03-10',
    merchant: 'REWE Markt GmbH',
    shop: 'REWE',
    desc: 'Weihenstephan Butter 250g',
    qty: '1',
    unitPrice: eur('2.29'),
    basePrice: eur('9.16'),
    baseUnit: BaseUnit.KG,
    lineTotal: eur('2.29'),
    sourceKind: PurchaseSourceKind.MAIL_EXTRACTION,
    sourceId: 's1',
    visibility: Visibility.HOUSEHOLD,
    isMine: true,
    ...over,
  })
// A purchase with a per-piece price only.
const piece = { basePrice: undefined, baseUnit: undefined }

const product = (over: MessageInitShape<typeof ProductSchema>): Product =>
  create(ProductSchema, over)

const butter: Product = product({
  key: 'weihenstephan butter',
  name: 'Weihenstephan Butter 250g',
  group: ProductGroup.EVERYDAY,
  purchases: 3,
  shops: ['REWE', 'Lidl'],
  last: purchase(),
  previous: purchase({ date: '2026-01-10', unitPrice: eur('1.99'), basePrice: eur('7.96') }),
  changePct: '15.1',
  firstPrice: eur('1.99'),
  firstDate: '2026-01-10',
  periodChangePct: '15.1',
  spend: eur('6.27'),
  yearlySpend: eur('3.14'),
  impact: eur('0.47'),
  private: false,
})

const summary: Summary = create(SummarySchema, {
  from: '2024-11-01',
  up: 1,
  down: 1,
  same: 1,
  inflationPct: '4.2',
  basket: 12,
  basketSpend: eur('120.50'),
  minBasket: 10,
})
const summaries: Summaries = create(SummariesSchema, {
  everyday: summary,
  other: {
    ...summary,
    up: 1,
    down: 0,
    same: 0,
    inflationPct: undefined,
    basket: 0,
    basketSpend: eur('0.00'),
  },
})

const milk: Product = {
  ...butter,
  key: 'milch',
  name: 'Bruschetta schin',
  purchases: 5,
  changePct: '-5.0',
  periodChangePct: '-5.0',
  impact: eur('-1.20'),
  private: true,
}
const salt: Product = {
  ...butter,
  key: 'salz',
  name: 'Salz',
  purchases: 2,
  changePct: '0.0',
  periodChangePct: '0.0',
  impact: eur('0.00'),
}
const video: Product = {
  ...butter,
  key: 'video premium',
  name: 'Video Premium',
  group: ProductGroup.SERVICES,
  shops: ['Streamco'],
}

const headphones: Product = {
  ...butter,
  key: 'kopfhoerer x200',
  name: 'Kopfhörer X200',
  group: ProductGroup.OTHER,
  shops: ['Beispiel Elektronik'],
  impact: eur('12.00'),
}

// An in-memory PriceService: the list (by request) and one product's history; the requests it got.
function serve(
  list: (req: ListPriceProductsRequest) => { items: Product[]; summaries?: Summaries },
  history: Purchase[] = [],
) {
  const lists: ListPriceProductsRequest[] = []
  const products: GetPriceProductRequest[] = []
  const transport = createTestTransport((router) =>
    router.service(PriceService, {
      listPriceProducts: (req) => {
        lists.push(req)
        const out = list(req)
        return { items: out.items, summaries: out.summaries ?? summaries }
      },
      getPriceProduct: (req) => {
        products.push(req)
        return { product: { ...butter, purchasesList: history } }
      },
    }),
  )
  return { transport, lists, products }
}

const tab = (name: RegExp) => screen.getByRole('tab', { name })

describe('PricesPage', () => {
  it('opens on everyday purchases and keeps «Прочее» apart, with its own summary', async () => {
    const { transport } = serve(() => ({ items: [salt, milk, butter, headphones, video] }))
    const { user } = renderApp({ modules: [pricesModule], path: '/prices', transport })
    let rows = await screen.findAllByTestId('price-product')
    expect(screen.getByTestId('prices-basket-everyday')).toHaveAttribute('data-selected', 'true')
    expect(screen.getByTestId('prices-basket-everyday')).toHaveTextContent('Повседневные покупки3')
    expect(screen.getByTestId('prices-basket-other')).toHaveTextContent('Прочее1')
    // The headphones' bigger impact never tops the groceries.
    expect(rows.map((r) => r.querySelector('.price-name')?.textContent)).toEqual([
      'Weihenstephan Butter 250g',
    ])
    expect(screen.getByTestId('prices-sum-up')).toHaveTextContent('всего с повторными покупками: 3')
    expect(screen.getByTestId('prices-sum-inflation')).toHaveTextContent('+4,2 %')

    await user.click(screen.getByTestId('prices-basket-other'))
    rows = screen.getAllByTestId('price-product')
    expect(rows).toHaveLength(1)
    expect(rows[0]).toHaveTextContent('Kopfhörer X200')
    // The summary follows the basket; the inflation is the everyday basket's only.
    expect(screen.getByTestId('prices-sum-up')).toHaveTextContent('всего с повторными покупками: 1')
    expect(screen.queryByTestId('prices-sum-inflation')).toBeNull()
    expect(screen.getByTestId('prices-note')).toHaveTextContent('не в продуктовых магазинах')
  })

  it('says «мало данных» with the count while too few products qualify', async () => {
    const { transport } = serve(() => ({
      items: [butter],
      summaries: { ...summaries, everyday: { ...summary, inflationPct: undefined, basket: 4 } },
    }))
    renderApp({ modules: [pricesModule], path: '/prices', transport })
    const tile = await screen.findByTestId('prices-sum-inflation')
    expect(tile).toHaveTextContent('мало данных')
    expect(tile).toHaveTextContent('товаров для расчёта: 4, нужно от 10')
    expect(tile).not.toHaveTextContent('%')
  })

  it('opens on what got dearer, with the summary, and opens the history', async () => {
    const { transport, lists: queries } = serve(
      () => ({ items: [salt, milk, butter, video] }),
      [
        purchase({ date: '2026-01-10', unitPrice: eur('1.99'), basePrice: eur('7.96') }),
        purchase({
          date: '2026-02-15',
          merchant: 'Lidl Vertriebs GmbH',
          shop: 'Lidl',
          unitPrice: eur('2.14'),
          basePrice: eur('8.56'),
          sourceKind: PurchaseSourceKind.DOCUMENT,
        }),
        purchase(),
      ],
    )
    const { user } = renderApp({ modules: [pricesModule], path: '/prices', transport })
    const rows = await screen.findAllByTestId('price-product')
    // Only the dearer one: unchanged and cheaper goods wait under their tabs.
    expect(rows).toHaveLength(1)
    expect(tab(/Подорожали/)).toHaveAttribute('aria-selected', 'true')
    expect(tab(/Подорожали/)).toHaveTextContent('Подорожали1')
    expect(rows[0]).toHaveTextContent('+15,1 %')
    expect(within(rows[0] as HTMLElement).getByTestId('price-change')).toHaveAttribute(
      'title',
      'дороже на 15,1 % за период',
    )
    expect(rows[0]).toHaveTextContent(/≈ \+0,47\s€ в год/)
    expect(rows[0]).toHaveTextContent('9,16 €/кг')
    expect(rows[0]).toHaveTextContent('REWE, Lidl')
    expect(screen.getByTestId('prices-sum-inflation')).toHaveTextContent('+4,2 %')
    expect(screen.getByTestId('prices-sum-up')).toHaveTextContent('всего с повторными покупками: 3')
    expect(screen.getByTestId('prices-note')).toHaveTextContent('изменение цены × ваши траты')
    expect(queries[0]?.minPurchases).toBe(2)
    expect(queries[0]?.months).toBe(24)

    await user.click(within(rows[0] as HTMLElement).getByTestId('price-open'))
    const hist = await screen.findByTestId('price-history')
    expect(within(hist).getAllByRole('row')).toHaveLength(4)
    expect(hist).toHaveTextContent('документ')
    expect(within(hist).getByRole('columnheader', { name: 'За кг/л' })).toBeInTheDocument()
    expect(within(hist).getByTestId('price-spark')).toHaveTextContent(
      /от 7,96\s€\/кг до 9,16\s€\/кг/,
    )
    // Where it is cheaper: each shop's last price, cheapest first.
    expect(within(hist).getByTestId('price-by-shop')).toHaveTextContent(
      /Lidl 8,56\s€\/кг · REWE 9,16\s€\/кг/,
    )

    await user.type(screen.getByTestId('prices-search'), 'butter')
    await waitFor(() => expect(queries.at(-1)?.q).toBe('butter'))
  })

  it('keeps unchanged goods under «Все» and services in their own basket', async () => {
    const { transport } = serve(() => ({ items: [salt, milk, butter, video] }))
    const { user } = renderApp({ modules: [pricesModule], path: '/prices', transport })
    await screen.findAllByTestId('price-product')

    await user.click(tab(/Подешевели/))
    let rows = screen.getAllByTestId('price-product')
    expect(rows).toHaveLength(1)
    expect(rows[0]).toHaveTextContent('Bruschetta schin')
    expect(rows[0]).toHaveTextContent('-5,0 %')
    expect(rows[0]).toHaveTextContent('только ваши чеки')

    await user.click(tab(/Все/))
    rows = screen.getAllByTestId('price-product')
    // Groceries open by their effect on the budget: unchanged goods come last.
    expect(screen.getByTestId('prices-sort')).toHaveValue('impact')
    expect(rows.map((r) => r.querySelector('.price-name')?.textContent)).toEqual([
      'Bruschetta schin',
      'Weihenstephan Butter 250g',
      'Salz',
    ])
    expect(rows[2]).toHaveTextContent('±0 %')
    expect(within(rows[2] as HTMLElement).queryByTestId('price-impact')).toBeNull()
    await user.selectOptions(screen.getByTestId('prices-sort'), 'count')
    expect(screen.getAllByTestId('price-product')[0]).toHaveTextContent('Bruschetta schin')

    await user.click(screen.getByTestId('prices-basket-services'))
    rows = screen.getAllByTestId('price-product')
    expect(rows).toHaveLength(1)
    expect(rows[0]).toHaveTextContent('Video Premium')
    expect(screen.queryByTestId('prices-tabs')).toBeNull()
    expect(screen.queryByTestId('prices-summary')).toBeNull()
    expect(screen.getByTestId('prices-note')).toHaveTextContent('Подписки и цифровые сервисы')
  })

  it('shows a small change as it is, in grey', async () => {
    const flat: Product = { ...salt, periodChangePct: '0.8', changePct: '0.8' }
    const { transport } = serve(() => ({ items: [flat] }))
    renderApp({ modules: [pricesModule], path: '/prices', transport })
    const [row] = await screen.findAllByTestId('price-product')
    const chip = within(row as HTMLElement).getByTestId('price-change')
    expect(chip).toHaveTextContent('+0,8 %')
    expect(chip).toHaveClass('gray')
    expect(chip).toHaveAttribute('title', 'почти без изменений: +0,8 % за период')
  })

  it('leaves the services basket when a search empties it', async () => {
    const { transport } = serve((req) => ({ items: req.q ? [butter] : [butter, video] }))
    const { user } = renderApp({ modules: [pricesModule], path: '/prices', transport })
    await screen.findAllByTestId('price-product')
    await user.click(screen.getByTestId('prices-basket-services'))
    await user.type(screen.getByTestId('prices-search'), 'butter')
    // The new list loads, the services basket goes and the page shows what got dearer again.
    await waitFor(() => expect(screen.queryByTestId('prices-basket-services')).toBeNull())
    await waitFor(() =>
      expect(screen.getByTestId('prices-basket-everyday')).toHaveAttribute('data-selected', 'true'),
    )
    await waitFor(() => expect(tab(/Подорожали/)).toHaveAttribute('aria-selected', 'true'))
    expect(screen.getAllByTestId('price-product')[0]).toHaveTextContent('Weihenstephan')
  })

  it('hides the services and other baskets when there are none', async () => {
    const { transport } = serve(() => ({ items: [salt] }))
    renderApp({ modules: [pricesModule], path: '/prices', transport })
    await screen.findAllByTestId('price-product')
    expect(screen.queryByTestId('prices-basket-services')).toBeNull()
    expect(screen.queryByTestId('prices-basket-other')).toBeNull()
    expect(tab(/Все/)).toHaveAttribute('aria-selected', 'true')
  })

  it('says a price that never changed in words and leaves out an empty per-kg column', async () => {
    const { transport } = serve(
      () => ({ items: [{ ...butter, last: purchase(piece) }] }),
      [
        purchase({ ...piece, date: '2026-01-10' }),
        purchase({ ...piece, shop: 'Shop with a rather long name and branch' }),
      ],
    )
    const { user } = renderApp({ modules: [pricesModule], path: '/prices', transport })
    const [row] = await screen.findAllByTestId('price-product')
    await user.click(within(row as HTMLElement).getByTestId('price-open'))
    const hist = await screen.findByTestId('price-history')
    expect(within(hist).getByTestId('price-spark-flat')).toHaveTextContent(
      /Цена не менялась: 2,29\s€/,
    )
    expect(within(hist).queryByTestId('price-spark')).toBeNull()
    expect(within(hist).queryByRole('columnheader', { name: 'За кг/л' })).toBeNull()
  })

  it('names the per-kg unit when an unchanged per-kg price is said in words', async () => {
    const { transport } = serve(
      () => ({ items: [butter] }),
      [purchase({ date: '2026-01-10' }), purchase()],
    )
    const { user } = renderApp({ modules: [pricesModule], path: '/prices', transport })
    const [row] = await screen.findAllByTestId('price-product')
    await user.click(within(row as HTMLElement).getByTestId('price-open'))
    const hist = await screen.findByTestId('price-history')
    expect(within(hist).getByTestId('price-spark-flat')).toHaveTextContent(
      /Цена не менялась: 9,16\s€\/кг/,
    )
  })

  it('draws per-kg prices only when every purchase has one', () => {
    expect(sparkValues([purchase(), purchase({ basePrice: eur('8.00') })])).toEqual({
      values: [9.16, 8],
      unit: 'kg',
    })
    expect(sparkValues([purchase(), purchase(piece)])).toEqual({
      values: [2.29, 2.29],
      unit: null,
    })
    expect(sparkValues([purchase(), purchase({ baseUnit: BaseUnit.L })])).toEqual({
      values: [2.29, 2.29],
      unit: null,
    })
  })

  it('says when there is nothing yet, in English', async () => {
    const { transport } = serve(() => ({
      items: [],
      summaries: { ...summaries, everyday: { ...summary, up: 0, down: 0, same: 0 } },
    }))
    meInEnglish()
    renderApp({ modules: [pricesModule], path: '/prices', locale: 'en', transport })
    expect(await screen.findByTestId('prices-empty')).toHaveTextContent('No repeated purchases')
  })

  it('shows the first page of a long list and more on request', async () => {
    const many = Array.from({ length: PAGE + 7 }, (_, i) => ({
      ...butter,
      key: `p${i}`,
      name: `Product ${i}`,
    }))
    const { transport } = serve(() => ({ items: many }))
    const { user } = renderApp({ modules: [pricesModule], path: '/prices', transport })
    expect(await screen.findAllByTestId('price-product')).toHaveLength(PAGE)
    expect(screen.getByText(`Показано ${PAGE} из ${PAGE + 7}`)).toBeInTheDocument()
    await user.click(screen.getByTestId('prices-more'))
    expect(screen.getAllByTestId('price-product')).toHaveLength(PAGE + 7)
    expect(screen.queryByTestId('prices-more')).not.toBeInTheDocument()
  })

  it('colours changes', () => {
    expect(changeTone('15.1')).toBe('red')
    expect(changeTone('-3')).toBe('teal')
    expect(changeTone('0.5')).toBe('gray')
    expect(changeTone(null)).toBe('gray')
  })

  it('orders what moved by its effect on the budget and opens on what moved', () => {
    const big = { ...butter, key: 'big', impact: eur('-9.00'), periodChangePct: '-3.0' }
    expect(sortProducts([butter, milk, big], 'impact').map((p) => p.key)).toEqual([
      'big',
      'milch',
      'weihenstephan butter',
    ])
    expect(sortProducts([big, butter], 'change').map((p) => p.key)).toEqual([
      'weihenstephan butter',
      'big',
    ])
    expect(defaultTab([salt, milk])).toBe('down')
    expect(defaultTab([salt])).toBe('all')
    expect(defaultBasket([video, headphones, salt])).toBe('everyday')
    expect(defaultBasket([video, headphones])).toBe('other')
    expect(defaultBasket([video])).toBe('services')
  })

  it('lists each shop once, cheapest last price first', () => {
    expect(
      lastByShop([
        purchase({ shop: 'Lidl', basePrice: eur('9.00') }),
        purchase({ shop: 'REWE', basePrice: eur('8.00') }),
        purchase({ shop: 'Lidl', basePrice: eur('7.00') }),
      ]),
    ).toEqual([
      { shop: 'Lidl', value: 7, unit: 'kg' },
      { shop: 'REWE', value: 8, unit: 'kg' },
    ])
  })
})
