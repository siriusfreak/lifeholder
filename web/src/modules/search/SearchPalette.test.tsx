import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { fromRest } from '../../api/restShape.ts'
import { defineModule } from '../../app/module.ts'
import { AppError } from '../../gen/lifeholder/common/v1/errors_pb.ts'
import {
  type SearchCoverageRequest,
  SearchHitSchema,
  type SearchRequest,
  SearchResponseSchema,
  SearchScope,
  SearchService,
} from '../../gen/lifeholder/search/v1/search_pb.ts'
import { defineMessages } from '../../i18n/messages.ts'
import { meInEnglish } from '../../test/identity.ts'
import { setupMswServer } from '../../test/msw.ts'
import { renderApp } from '../../test/renderApp.tsx'
import { createTestTransport, rpcError } from '../../test/transport.ts'
import { groupHits, indexingPercent } from './queries.ts'

setupMswServer()

// Coverage of the semantic index; every palette asks for it when it opens.
const coverage = (embedded: number, total: number, semantic = true) => ({
  semantic,
  total,
  embedded,
})

// SearchService with a coverage and an answer written as the REST API sends it (restShape.ts).
function searchTransport(
  cov: ReturnType<typeof coverage> | ((req: SearchCoverageRequest) => ReturnType<typeof coverage>),
  answer: (req: SearchRequest) => unknown = () => ({ mode: 'hybrid', items: [] }),
) {
  return createTestTransport((r) =>
    r.service(SearchService, {
      searchCoverage: (req) => (typeof cov === 'function' ? cov(req) : cov),
      search: (req) => fromRest(SearchResponseSchema, answer(req)),
    }),
  )
}

// Two plain pages; the palette itself is mounted by the shell.
const host = defineModule({
  id: 'host',
  messages: defineMessages({ ru: { t: 'Хост' }, en: { t: 'Host' } }),
  navLabelKey: 't',
  icon: 'search',
  order: 1,
  hub: 'home',
  scope: 'scoped',
  path: '/',
  tabs: [{ id: 'host', labelKey: 't', path: '/', end: true }],
  routes: [
    { index: true, element: <p>home</p> },
    { path: 'papers/documents/:id', element: <p data-testid="landed">document</p> },
  ],
  eventKinds: {},
})

type RestHit = Record<string, unknown>

function hit(kind: string, id: string, title: string, over: RestHit = {}): RestHit {
  return {
    ref: { kind, id, title, url: `/documents/${id}`, visibility: 'private' },
    snippet: `…${title} snippet…`,
    score: 0.03,
    mine: true,
    ...over,
  }
}

const D1 = '0b5c6a3e-1111-4222-8333-944445555666'
const E1 = '0b5c6a3e-1111-4222-8333-944445555667'
const D2 = '0b5c6a3e-1111-4222-8333-944445555668'

const palette = () =>
  screen.getByRole('dialog', { name: /Поиск по всем записям|Search all records/ })

describe('SearchPalette', () => {
  it('opens with ⌘K, groups hits by kind and opens the chosen record from the keyboard', async () => {
    const queries: SearchRequest[] = []
    const transport = searchTransport(coverage(10, 10), (req) => {
      queries.push(req)
      return {
        mode: 'fulltext',
        items: [
          hit('document', D1, 'Rechnung RE 2026-311', {
            occurred_at: '2026-03-02T00:00:00Z',
            ref: {
              kind: 'document',
              id: D1,
              title: 'Rechnung RE 2026-311',
              url: `/documents/${D1}`,
              visibility: 'household',
            },
          }),
          hit('email', E1, 'Elektro Schmidt'),
          hit('document', D2, 'Öztürk 2026-0412'),
        ],
      }
    })
    const { user, router } = renderApp({ path: '/', modules: [host], transport })
    await screen.findByTestId('search-open')
    fireEvent.keyDown(window, { key: 'k', metaKey: true })
    await screen.findByRole('dialog')
    const input = within(palette()).getByRole('combobox')
    expect(input).toHaveFocus()
    // Nothing typed: actions, places and «Спросить агента».
    expect(within(palette()).getByRole('group', { name: 'Действия' })).toBeInTheDocument()
    expect(within(palette()).getByRole('group', { name: 'Перейти' })).toBeInTheDocument()

    await user.type(input, 'Rechnung')
    const docs = await within(palette()).findByRole('group', { name: 'Документы' })
    const mail = within(palette()).getByRole('group', { name: 'Письма' })
    expect(within(docs).getAllByRole('option')).toHaveLength(2)
    expect(docs).toHaveTextContent('общее')
    expect(docs).toHaveTextContent('02.03.2026')
    expect(within(mail).getAllByRole('option')).toHaveLength(1)
    // «Спросить агента» is always the last group.
    expect(within(palette()).getByRole('group', { name: 'Спросить агента' })).toHaveTextContent(
      '«Rechnung» — спросить Помощника',
    )
    expect(screen.getByTestId('search-fulltext')).toBeInTheDocument()
    await waitFor(() => expect(queries.at(-1)?.q).toBe('Rechnung'))
    expect(queries.at(-1)?.scope).toBe(SearchScope.ALL)
    expect(queries.at(-1)?.limit).toBe(30)

    // Keyboard order follows the groups: D1, D2, then E1.
    await user.keyboard('{ArrowDown}')
    const options = within(docs).getAllByRole('option')
    expect(options[1]).toHaveAttribute('aria-selected', 'true')
    expect(input.getAttribute('aria-activedescendant')).toBe(options[1]?.id)
    await user.keyboard('{Enter}')
    // The server's old address of the record opens its page as it is today.
    await waitFor(() => expect(router.state.location.pathname).toBe(`/papers/documents/${D2}`))
    // The viewer's «Назад» returns to where the search was made.
    expect(router.state.location.state).toEqual({ returnTo: '/' })
    // The router commits in a transition, so the page may still be the old one: wait for the DOM.
    expect(await screen.findByTestId('landed')).toBeInTheDocument()
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('searches in the page’s scope, shows empty and error states, and closes on Escape', async () => {
    let fail = false
    const scopes: (SearchScope | undefined)[] = []
    const transport = searchTransport(coverage(10, 10), (req) => {
      scopes.push(req.scope)
      if (fail) throw rpcError(AppError.INTERNAL, 'internal')
      return { mode: 'hybrid', items: [] }
    })
    const { user } = renderApp({ path: '/?scope=household', modules: [host], transport })
    await user.click(await screen.findByTestId('search-open'))
    await user.type(screen.getByRole('combobox'), 'Staubsauger')
    expect(await screen.findByTestId('search-empty')).toHaveTextContent('Ничего не нашлось.')
    await waitFor(() => expect(scopes.at(-1)).toBe(SearchScope.HOUSEHOLD))

    fail = true
    await user.type(screen.getByRole('combobox'), 'x')
    expect(await screen.findByRole('alert')).toHaveTextContent('Поиск не удался')

    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitFor(() => expect(screen.getByTestId('search-open')).toHaveFocus())
  })

  it('does not say «Ничего не нашлось» next to a place the query names', async () => {
    const transport = searchTransport(coverage(10, 10))
    const { user } = renderApp({ path: '/', modules: [host], transport })
    await user.click(await screen.findByTestId('search-open'))
    await user.type(screen.getByRole('combobox'), 'Хост')
    expect(await within(palette()).findByRole('group', { name: 'Перейти' })).toBeInTheDocument()
    await new Promise((r) => setTimeout(r, 50))
    expect(screen.queryByTestId('search-empty')).toBeNull()
  })

  it('does not search for a single character', async () => {
    let calls = 0
    const transport = searchTransport(coverage(10, 10), () => {
      calls++
      return { mode: 'hybrid', items: [] }
    })
    const { user } = renderApp({ path: '/', modules: [host], transport })
    await user.click(await screen.findByTestId('search-open'))
    await user.type(screen.getByRole('combobox'), 'R')
    await new Promise((r) => setTimeout(r, 300))
    expect(calls).toBe(0)
  })

  it('asks the agent with the page as context the person can trim', async () => {
    const transport = searchTransport(coverage(10, 10))
    const chat = defineModule({
      id: 'chat',
      messages: defineMessages({ ru: { t: 'Чат' }, en: { t: 'Chat' } }),
      navLabelKey: 't',
      icon: 'chat',
      order: 1,
      hub: 'assistant',
      scope: 'private',
      path: '/assistant',
      routes: [{ path: 'assistant', element: <p data-testid="chat">chat</p> }],
      eventKinds: {},
    })
    const { user, router } = renderApp({ path: '/?scope=mine', modules: [host, chat], transport })
    await user.click(await screen.findByTestId('search-open'))
    // «?» switches to agent mode.
    await user.type(screen.getByRole('combobox'), '?сколько ушло на еду')
    const dialog = await screen.findByRole('dialog', { name: 'Спросить агента' })
    expect(within(dialog).getByRole('combobox', { name: 'Вопрос агенту' })).toHaveValue(
      'сколько ушло на еду',
    )
    // The context is visible: where the person is and whose data; each can be removed.
    expect(dialog).toHaveTextContent('Главная → Хост')
    await user.click(within(dialog).getByRole('button', { name: 'Убрать из контекста: Мои' }))
    expect(dialog).not.toHaveTextContent('Убрать из контекста: Мои')
    await user.keyboard('{Enter}')
    // The question is a draft in the assistant panel over the page, with the context the person
    // kept as chips; nothing is sent and the page stays.
    const panel = await screen.findByTestId('assistant-panel')
    expect(within(panel).getByTestId('chat-input')).toHaveValue('сколько ушло на еду')
    expect(
      within(panel).getByRole('button', { name: 'Убрать «Главная → Хост»' }),
    ).toBeInTheDocument()
    expect(within(panel).queryByRole('button', { name: 'Убрать «Мои»' })).toBeNull()
    expect(router.state.location.pathname).toBe('/')
  })

  it('leaves agent mode with Backspace on an empty field', async () => {
    const transport = searchTransport(coverage(10, 10))
    const { user } = renderApp({ path: '/', modules: [host], transport })
    await user.click(await screen.findByTestId('search-open'))
    await user.type(screen.getByRole('combobox'), '?')
    expect(await screen.findByRole('dialog', { name: 'Спросить агента' })).toBeInTheDocument()
    await user.keyboard('{Backspace}')
    expect(await screen.findByRole('dialog', { name: 'Поиск по всем записям' })).toBeInTheDocument()
  })
})

describe('SearchPalette notes', () => {
  it('warns while the index is incomplete and when the search ran degraded', async () => {
    const coverageScopes: (SearchScope | undefined)[] = []
    const transport = searchTransport(
      (req) => {
        coverageScopes.push(req.scope)
        return coverage(4610, 13520)
      },
      () => ({
        mode: 'fulltext',
        degraded: true,
        degraded_reasons: ['semantic', 'expansion'],
        expanded: false,
        items: [hit('email', E1, 'Mietvertrag Lindenstraße')],
      }),
    )
    const { user } = renderApp({ path: '/', modules: [host], transport })
    await user.click(await screen.findByTestId('search-open'))
    // 4610 of 13520 is 34.1%: shown before anything is typed.
    expect(await screen.findByTestId('search-indexing')).toHaveTextContent(
      'Индексация: 34% — результаты могут быть неполными.',
    )
    expect(coverageScopes).toEqual([SearchScope.ALL])
    await user.type(screen.getByRole('combobox'), 'договор')
    await screen.findByRole('option', { name: /Mietvertrag Lindenstraße/ })
    expect(screen.getByTestId('search-fulltext')).toHaveTextContent('только по словам')
    expect(screen.getByTestId('search-no-expansion')).toHaveTextContent(
      'Перевод запроса недоступен',
    )
    expect(screen.queryByTestId('search-expanded')).toBeNull()
  })

  it('suggests German keywords when nothing was found and the expansion was unavailable', async () => {
    const transport = searchTransport(coverage(5, 5), () => ({
      mode: 'hybrid',
      degraded: true,
      degraded_reasons: ['expansion'],
      expanded: false,
      items: [],
    }))
    const { user } = renderApp({ path: '/', modules: [host], transport })
    await user.click(await screen.findByTestId('search-open'))
    await user.type(screen.getByRole('combobox'), 'договор на квартиру')
    const empty = await screen.findByTestId('search-empty')
    expect(empty).toHaveTextContent('попробуйте немецкие слова')
    expect(empty).toHaveTextContent('Mietvertrag')
    // A complete index needs no note; an available semantic side no full-text note.
    expect(screen.queryByTestId('search-indexing')).toBeNull()
    expect(screen.queryByTestId('search-fulltext')).toBeNull()
  })

  it('shows what the query was expanded to, and nothing else when the search ran in full', async () => {
    const transport = searchTransport(coverage(0, 0), () => ({
      mode: 'hybrid',
      degraded: false,
      degraded_reasons: [],
      expanded: true,
      expansion: { de: ['mietvertrag', 'wohnung'], en: ['lease'], ru: ['договор аренды'] },
      items: [hit('email', E1, 'Mietvertrag')],
    }))
    const { user } = renderApp({ path: '/', modules: [host], transport })
    await user.click(await screen.findByTestId('search-open'))
    await user.type(screen.getByRole('combobox'), 'договор')
    expect(await screen.findByTestId('search-expanded')).toHaveTextContent(
      'Искали также: mietvertrag, wohnung, lease',
    )
    expect(screen.queryByTestId('search-no-expansion')).toBeNull()
    expect(screen.queryByTestId('search-fulltext')).toBeNull()
    expect(screen.queryByTestId('search-indexing')).toBeNull()
  })

  it('in English', async () => {
    meInEnglish()
    const transport = searchTransport(coverage(1, 3), () => ({
      mode: 'hybrid',
      degraded: true,
      degraded_reasons: ['expansion'],
      expanded: false,
      items: [],
    }))
    const { user } = renderApp({ path: '/', modules: [host], locale: 'en', transport })
    await user.click(await screen.findByTestId('search-open'))
    expect(await screen.findByTestId('search-indexing')).toHaveTextContent(
      'Indexing: 33% — results may be incomplete.',
    )
    await user.type(screen.getByRole('combobox'), 'lease')
    expect(await screen.findByTestId('search-empty')).toHaveTextContent('try German keywords')
  })
})

describe('indexingPercent', () => {
  it('rounds down and hides when there is nothing to report', () => {
    expect(indexingPercent({ semantic: true, total: 1000, embedded: 996 })).toBe(99)
    expect(indexingPercent({ semantic: true, total: 13520, embedded: 1511 })).toBe(11)
    expect(indexingPercent({ semantic: true, total: 5, embedded: 5 })).toBeUndefined()
    expect(indexingPercent({ semantic: true, total: 0, embedded: 0 })).toBeUndefined()
    expect(indexingPercent({ semantic: false, total: 9, embedded: 0 })).toBeUndefined()
    expect(indexingPercent(undefined)).toBeUndefined()
  })
})

const hits = (xs: RestHit[]) => xs.map((x) => fromRest(SearchHitSchema, x))

describe('groupHits', () => {
  it('keeps the order in which kinds first appear', () => {
    const g = groupHits(
      hits([hit('email', E1, 'a'), hit('document', D1, 'b'), hit('email', D2, 'c')]),
    )
    expect(g.map((x) => [x.kind, x.hits.length])).toEqual([
      ['email', 2],
      ['document', 1],
    ])
  })

  it('lists the dated records of a kind newest first, the undated after them', () => {
    const g = groupHits(
      hits([
        hit('transaction', 'a', 'old', { occurred_at: '2025-05-03T00:00:00Z' }),
        hit('transaction', 'b', 'undated'),
        hit('transaction', 'c', 'new', { occurred_at: '2026-11-06T00:00:00Z' }),
        hit('transaction', 'd', 'mid', { occurred_at: '2026-09-06T00:00:00Z' }),
      ]),
    )
    expect(g[0]?.hits.map((h) => h.ref?.title)).toEqual(['new', 'mid', 'old', 'undated'])
  })
})
