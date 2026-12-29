// The ⌘K palette's content (SearchPalette.tsx opens it): see there.
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useQuery } from '@connectrpc/connect-query'
import { keepPreviousData } from '@tanstack/react-query'
import { type KeyboardEvent, type ReactNode, useEffect, useMemo, useRef, useState } from 'react'
import { useNavigate } from 'react-router'
import { useAssistant } from '../../app/assistant.tsx'
import {
  crumbs,
  destinations,
  type Hub,
  hubCount,
  hubLabel,
  leafLabel,
  matchDestinations,
} from '../../app/hubs.ts'
import { currentUrl } from '../../app/legacy.ts'
import { useOptionalNav } from '../../app/nav.tsx'
import { usePrivacy } from '../../app/privacy.tsx'
import { SCOPES, scopeSearch, useScope } from '../../app/scope.tsx'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  SearchResponseDegradedReasons,
  SearchResponseMode,
} from '../../gen/lifeholder/search/v1/search_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { createFormatters } from '../../i18n/format.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { shellMessages } from '../../i18n/shell.ts'
import { Icon, type IconName } from '../../ui/icons.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import {
  CommandPalette,
  type PaletteItem,
  type PaletteSection,
} from '../../ui/kit/CommandPalette.tsx'
import { Kbd, KbdHints } from '../../ui/kit/Kbd.tsx'
import { useDocState } from '../../ui/viewer/docLink.tsx'
import { messages } from './i18n.ts'
import {
  groupHits,
  indexingPercent,
  SEARCH_LIMIT,
  type SearchHit,
  type SearchResponse,
  SearchService,
  searchScope,
} from './queries.ts'
import css from './SearchPalette.module.css'
import type { OpenOptions } from './SearchPalette.tsx'

type Key = MessageKey<typeof messages>
type T = TFunction<Key>

const MIN_CHARS = 2
const DEBOUNCE_MS = 250

function useDebounced<V>(value: V, ms: number): V {
  const [v, setV] = useState(value)
  useEffect(() => {
    const h = setTimeout(() => setV(value), ms)
    return () => clearTimeout(h)
  }, [value, ms])
  return v
}

const KIND_ICONS: Readonly<Record<string, IconName>> = {
  document: 'file',
  email: 'mail',
  transaction: 'wallet',
  shipment: 'box',
  order: 'box',
  receipt: 'receipt',
  offer: 'tag',
  payslip: 'doc',
  broker_event: 'trend',
  tax_item: 'receipt',
  task: 'task',
  calendar_event: 'calendar',
}

type Action =
  | { kind: 'go'; to: string }
  | { kind: 'hit'; hit: SearchHit }
  | { kind: 'agent' }
  | { kind: 'send' }
  | { kind: 'scope' }
  | { kind: 'privacy' }

export function Palette({ initial, onClose }: { initial: OpenOptions; onClose: () => void }) {
  const t = useT(messages)
  const tShell = useT(shellMessages)
  const navigate = useNavigate()
  const assistant = useAssistant()
  const privacy = usePrivacy()
  const docState = useDocState()
  const errorText = useDescribeError()
  const { locale } = useLocale()
  const fmt = createFormatters(locale)
  const nav = useOptionalNav()
  const { scope, setScope } = useScope()
  const [text, setText] = useState(initial.text ?? '')
  const [agent, setAgent] = useState(initial.agent ?? false)
  const hubs: readonly Hub[] = nav?.allHubs ?? []
  const input = useRef<HTMLInputElement>(null)

  // The page as context for the agent: where the person is and whose data, each a chip they can
  // remove before sending.
  const pageContext = useMemo(() => {
    const out: string[] = []
    if (nav?.location) out.push(crumbs(nav.location, locale).join(' → '))
    if (nav?.scopeMode === 'scoped') out.push(tShell(`scope.${scope}`))
    return out
  }, [nav?.location, nav?.scopeMode, scope, locale, tShell])
  const [dropped, setDropped] = useState<readonly string[]>([])
  const context = pageContext.filter((c) => !dropped.includes(c))

  const q = useDebounced(text.trim(), DEBOUNCE_MS)
  const enabled = !agent && q.length >= MIN_CHARS
  const res = useQuery(
    SearchService.method.search,
    { q, scope: searchScope(scope), limit: SEARCH_LIMIT },
    { enabled, placeholderData: keepPreviousData, staleTime: 30_000 },
  )
  // How much of the archive the semantic side covers yet; a failure just hides the note.
  const coverage = useQuery(
    SearchService.method.searchCoverage,
    { scope: searchScope(scope) },
    { staleTime: 60_000, retry: false },
  )
  const percent = indexingPercent(coverage.data)
  const hits = enabled && !res.isError ? (res.data?.items ?? []) : []
  const groups = useMemo(() => groupHits(hits), [hits])

  const actions = new Map<string, Action>()
  const item = (action: Action, it: PaletteItem): PaletteItem => {
    actions.set(it.id, action)
    return it
  }
  const goItem = (
    id: string,
    to: string,
    icon: IconName,
    title: string,
    sub?: string,
    n?: ReactNode,
  ) =>
    item(
      { kind: 'go', to },
      {
        id,
        title,
        icon: <Icon name={icon} size={16} />,
        ...(sub ? { subtitle: sub } : {}),
        ...(n ? { end: n } : {}),
      },
    )
  const kindLabel = (kind: string) => {
    const key = `kind.${kind}` as Key
    return key in messages[locale] ? t(key) : kind
  }
  const search = scopeSearch(scope)

  const sections: PaletteSection[] = []
  const typed = text.trim()
  // The places a query names count as results: «Бюджет» finding the «Бюджет» tab is not «Ничего не
  // нашлось».
  const dests = typed && !agent ? matchDestinations(hubs, typed, locale) : []
  if (agent) {
    sections.push({
      id: 'send',
      items: [
        item(
          { kind: 'send' },
          {
            id: 'send',
            ask: true,
            tone: 'agent',
            icon: <Icon name="send" size={16} />,
            title: t('agent.send'),
            subtitle: t('agent.sendHint'),
            end: <Kbd keys="↵" />,
          },
        ),
      ],
    })
  } else if (typed === '') {
    if (nav && nav.favorites.length > 0)
      sections.push({
        id: 'favorites',
        title: t('favorites'),
        items: nav.favorites.map((m) =>
          goItem(`fav:${m.id}`, `${m.path}${search}`, m.icon, leafTitle(m.id)),
        ),
      })
    const acts: PaletteItem[] = [
      goItem('act:cash', '/money/accounts?add=cash', 'cash', tShell('add.cash')),
      goItem('act:receipt', '/inbox/capture?camera=1', 'camera', tShell('add.receipt')),
    ]
    if (nav?.scopeMode === 'scoped')
      acts.push(
        item(
          { kind: 'scope' },
          {
            id: 'act:scope',
            icon: <Icon name="users" size={16} />,
            title: t('action.scope', { scope: tShell(`scope.${nextScope(scope)}`) }),
          },
        ),
      )
    acts.push(
      item(
        { kind: 'privacy' },
        {
          id: 'act:privacy',
          icon: <Icon name={privacy.on ? 'eye' : 'eyeOff'} size={16} />,
          title: privacy.on ? t('action.privacyOff') : t('action.privacyOn'),
          end: <Kbd keys={['⌥', '⇧', 'H']} />,
        },
      ),
    )
    sections.push({ id: 'actions', title: t('actions'), items: acts })
    sections.push({
      id: 'hubs',
      title: t('goTo'),
      items: hubs.map((h) => {
        const n = nav ? hubCount(h, nav.counts) : undefined
        return goItem(
          `hub:${h.id}`,
          `${h.path}${search}`,
          h.icon,
          hubLabel(h.id, locale),
          undefined,
          n === undefined ? undefined : <span className="num">{n}</span>,
        )
      }),
    })
    sections.push({
      id: 'ask',
      items: [
        item(
          { kind: 'agent' },
          {
            id: 'ask',
            ask: true,
            tone: 'agent',
            icon: <Icon name="spark" size={16} />,
            title: t('askEmpty'),
            subtitle: t('askEmptyHint'),
            end: <Kbd keys="⌘J" />,
          },
        ),
      ],
    })
  } else {
    if (dests.length > 0)
      sections.push({
        id: 'go',
        title: t('goTo'),
        items: dests.map((d) =>
          goItem(
            `go:${d.leaf.key}`,
            `${d.leaf.path}${search}`,
            d.leaf.module.icon,
            leafLabel(d.leaf, locale),
            hubLabel(d.hub.id, locale),
          ),
        ),
      })
    for (const g of groups)
      sections.push({
        id: `kind:${g.kind}`,
        title: kindLabel(g.kind),
        items: g.hits.flatMap((h) => {
          const r = h.ref
          if (!r) return []
          return item(
            { kind: 'hit', hit: h },
            {
              id: `hit:${r.kind}:${r.id}`,
              icon: <Icon name={KIND_ICONS[r.kind] ?? 'doc'} size={16} />,
              // A record with facts (a booking) reads in the reader's locale, its date at the end.
              title: r.name
                ? [r.name, r.amount && fmt.money(r.amount.amount, r.amount.currency)]
                    .filter(Boolean)
                    .join(' · ')
                : r.title,
              ...(h.snippet ? { subtitle: h.snippet } : {}),
              end: (
                <>
                  {r.visibility === Visibility.HOUSEHOLD && (
                    <Chip tone="accent">{t('shared')}</Chip>
                  )}
                  {h.occurredAt && (
                    <span className="num">{fmt.date(timestampDate(h.occurredAt))}</span>
                  )}
                </>
              ),
            },
          )
        }),
      })
    sections.push({
      id: 'ask',
      title: t('ask'),
      items: [
        item(
          { kind: 'agent' },
          {
            id: 'ask',
            ask: true,
            tone: 'agent',
            icon: <Icon name="spark" size={16} />,
            title: t('askAbout', { q: typed }),
            ...(context.length > 0
              ? { subtitle: t('askContext', { context: context.join(', ') }) }
              : {}),
            end: <Kbd keys="⌘↵" />,
          },
        ),
      ],
    })
  }

  function leafTitle(moduleId: string): string {
    const d = destinations(hubs).find((x) => x.leaf.module.id === moduleId)
    return d ? leafLabel(d.leaf, locale) : moduleId
  }

  function run(it: PaletteItem, alt: boolean) {
    const a = actions.get(it.id)
    if (!a) return
    if (alt && !agent) {
      setAgent(true)
      return
    }
    switch (a.kind) {
      case 'go':
        onClose()
        navigate(a.to)
        return
      case 'hit': {
        onClose()
        const url = currentUrl(a.hit.ref?.url ?? '')
        navigate(url, url.startsWith('/papers/documents/') ? { state: docState } : undefined)
        return
      }
      case 'agent':
        setAgent(true)
        return
      case 'send':
        onClose()
        assistant.ask({ text: typed, chips: context.map((c) => ({ id: c, label: c })) })
        return
      case 'scope':
        setScope(nextScope(scope))
        return
      case 'privacy':
        privacy.toggle()
        return
    }
  }

  function onInputKeyDown(e: KeyboardEvent<HTMLInputElement>) {
    if (agent && e.key === 'Backspace' && text === '') {
      e.preventDefault()
      setAgent(false)
    }
  }

  const status = agent ? (
    <span>
      <Icon name="info" size={14} /> {t('agent.note')}
    </span>
  ) : (
    <SearchStatus
      t={t}
      enabled={enabled}
      typed={typed}
      isError={res.isError}
      error={res.isError ? errorText(res.error) : ''}
      isPending={res.isPending}
      result={res.data}
      hasHits={hits.length > 0 || dests.length > 0}
      percent={percent}
    />
  )

  return (
    <CommandPalette
      label={agent ? t('agent.dialog') : t('dialog')}
      isOpen
      onOpenChange={(o) => {
        if (!o) onClose()
      }}
      value={text}
      onValueChange={(v) => {
        if (!agent && v.startsWith('?')) {
          setAgent(true)
          setText(v.slice(1))
        } else setText(v)
      }}
      inputLabel={agent ? t('agent.input') : t('input')}
      placeholder={agent ? t('agent.placeholder') : t('hint')}
      prefix={
        agent ? (
          <Chip tone="agent" icon={<Icon name="spark" size={12} />}>
            {t('agent.chip')}
          </Chip>
        ) : undefined
      }
      below={
        agent && context.length > 0 ? (
          <ContextChips
            t={t}
            items={context}
            onRemove={(c) => {
              setDropped((d) => [...d, c])
              // The removed chip had the focus: back to the question.
              input.current?.focus()
            }}
          />
        ) : undefined
      }
      sections={sections}
      onAction={(it, { alt }) => run(it, alt)}
      onInputKeyDown={onInputKeyDown}
      inputRef={input}
      status={status}
      footer={
        <KbdHints
          items={
            agent
              ? [
                  { keys: '↵', text: t('agent.send') },
                  { keys: '⌫', text: t('hint.exitAgent') },
                  { keys: 'Esc', text: t('hint.close') },
                ]
              : [
                  { keys: ['↑', '↓'], text: t('hint.choose') },
                  { keys: '↵', text: t('hint.open') },
                  { keys: '⌘↵', text: t('hint.ask') },
                  { keys: '?', text: t('hint.agentMode') },
                  { keys: 'Esc', text: t('hint.close') },
                ]
          }
        />
      }
    />
  )
}

function nextScope(s: (typeof SCOPES)[number]): (typeof SCOPES)[number] {
  return SCOPES[(SCOPES.indexOf(s) + 1) % SCOPES.length] ?? 'all'
}

function ContextChips({
  t,
  items,
  onRemove,
}: {
  t: T
  items: readonly string[]
  onRemove: (c: string) => void
}) {
  return (
    <>
      <span className={css.contextLabel}>{t('agent.context')}</span>
      {items.map((c) => (
        <span key={c} className={css.contextChip}>
          {c}
          <button
            type="button"
            className={css.contextRemove}
            aria-label={t('agent.removeContext', { name: c })}
            onClick={() => onRemove(c)}
          >
            <Icon name="x" size={12} />
          </button>
        </span>
      ))}
    </>
  )
}

// The expansion should have run but did not (LLM unavailable or over budget).
function expansionMissing(r: SearchResponse | undefined): boolean {
  return r?.degradedReasons.includes(SearchResponseDegradedReasons.EXPANSION) ?? false
}

// What the search did and did not do for this query: loading, failure, nothing found, the
// fallbacks it used and how much of the archive is indexed yet.
function SearchStatus({
  t,
  enabled,
  typed,
  isError,
  error,
  isPending,
  result,
  hasHits,
  percent,
}: {
  t: T
  enabled: boolean
  typed: string
  isError: boolean
  error: string
  isPending: boolean
  result: SearchResponse | undefined
  hasHits: boolean
  percent: number | undefined
}) {
  const semanticDown =
    result !== undefined &&
    (result.mode === SearchResponseMode.FULLTEXT ||
      result.degradedReasons.includes(SearchResponseDegradedReasons.SEMANTIC))
  const terms = result?.expansion ? [...result.expansion.de, ...result.expansion.en] : []
  return (
    <>
      {enabled && isError && (
        <span role="alert" data-testid="search-error">
          {t('error', { reason: error })}
        </span>
      )}
      {enabled && !isError && isPending && <span role="status">{t('loading')}</span>}
      {enabled && !isError && !isPending && !hasHits && typed !== '' && (
        <span data-testid="search-empty">
          {expansionMissing(result) ? t('emptyGerman') : t('empty')}
        </span>
      )}
      {enabled && semanticDown && (hasHits || result?.degraded) && (
        <span data-testid="search-fulltext">{t('fulltext')}</span>
      )}
      {enabled && hasHits && expansionMissing(result) && (
        <span data-testid="search-no-expansion">{t('noExpansion')}</span>
      )}
      {enabled && hasHits && terms.length > 0 && (
        <span data-testid="search-expanded">
          {t('expandedAs', { terms: terms.slice(0, 6).join(', ') })}
        </span>
      )}
      {percent !== undefined && (
        <span role="status" data-testid="search-indexing">
          {t('indexing', { percent })}
        </span>
      )}
    </>
  )
}
