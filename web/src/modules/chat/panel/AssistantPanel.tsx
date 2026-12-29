import '../chat.css'
import { useQuery as useRpcQuery } from '@connectrpc/connect-query'
import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { useLocation, useNavigate } from 'react-router'
import {
  ASSIST_PATH,
  type AssistantChip,
  askDraft,
  PANEL_TEST_ID,
  useAssistant,
} from '../../../app/assistant.tsx'
import { crumbs, type HubId } from '../../../app/hubs.ts'
import { OPEN_PARAM, parseOpen } from '../../../app/links.ts'
import { memberName, useMe } from '../../../app/me.ts'
import { useOptionalNav } from '../../../app/nav.tsx'
import { useScope } from '../../../app/scope.tsx'
import { HomeService } from '../../../components/decisions/queries.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { type TFunction, useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../../i18n/messages.ts'
import { shellMessages } from '../../../i18n/shell.ts'
import { Drawer, useViewportWidth } from '../../../ui/Drawer.tsx'
import { Icon } from '../../../ui/icons.tsx'
import { IconButton } from '../../../ui/kit/Button.tsx'
import { Chip } from '../../../ui/kit/Chip.tsx'
import { ContextChip } from '../../../ui/kit/ContextChip.tsx'
import { KbdHints } from '../../../ui/kit/Kbd.tsx'
import { messages } from '../i18n.ts'
import { Composer } from '../parts/Composer.tsx'
import { Conversation } from '../parts/Conversation.tsx'
import { useTurn } from '../parts/turn.ts'
import { ChatService } from '../queries.ts'
import s from './AssistantPanel.module.css'

type Key = MessageKey<typeof messages>

// The conversation the panel continues from page to page (this browser).
const SESSION_KEY = 'lh.assistant.session'
// The panel's width beside the page (tokens --panel-w).
const PANEL_W = 400

function readSession(): string | null {
  try {
    return localStorage.getItem(SESSION_KEY)
  } catch {
    return null
  }
}

function writeSession(id: string | null) {
  try {
    if (id) localStorage.setItem(SESSION_KEY, id)
    else localStorage.removeItem(SESSION_KEY)
  } catch {
    // Storage blocked: the conversation lasts for this page.
  }
}

// What a quick task puts into the composer when it is more than its label: the hub's tasks name
// its tools (Деньги: finance_review, finance_plan_links, ...; Обязательства: list_subscriptions,
// energy_status, utilities_plan_reading, shipments_plan_change, ...; План и капитал: budget_status,
// budget_plan_change, settle_balance, payroll_status; Бумаги и дела: permits_deadlines,
// documents_list, documents_plan_meta, cases_list; Налоги: tax_summary, tax_plan_extra, tax_bescheid,
// list_trips, plan_trip).
const PROMPT: Readonly<Partial<Record<Key, Key>>> = {
  'quick.money': 'quick.moneyPrompt',
  'quick.moneyWeek': 'quick.moneyWeekPrompt',
  'quick.obligationsRenew': 'quick.obligationsRenewPrompt',
  'quick.obligationsMeters': 'quick.obligationsMetersPrompt',
  'quick.planBudget': 'quick.planBudgetPrompt',
  'quick.planSettle': 'quick.planSettlePrompt',
  'quick.planPayroll': 'quick.planPayrollPrompt',
  'quick.papersExpiring': 'quick.papersExpiringPrompt',
  'quick.papersSort': 'quick.papersSortPrompt',
  'quick.papersCase': 'quick.papersCasePrompt',
  'quick.taxDeduct': 'quick.taxDeductPrompt',
  'quick.taxBescheid': 'quick.taxBescheidPrompt',
  'quick.taxTrips': 'quick.taxTripsPrompt',
}

const QUICK: Readonly<Partial<Record<HubId, readonly Key[]>>> = {
  home: ['quick.home'],
  inbox: ['quick.inbox'],
  money: ['quick.money', 'quick.moneyWeek'],
  plan: ['quick.planBudget', 'quick.planSettle', 'quick.planPayroll'],
  obligations: ['quick.obligationsRenew', 'quick.obligationsMeters'],
  papers: ['quick.papersExpiring', 'quick.papersSort', 'quick.papersCase', 'quick.papers'],
}

// «Налоги» (a tab of «Бумаги и дела») has its own: what else is deductible, the Bescheid against
// the estimate, the trips (tax_summary, tax_plan_extra, tax_bescheid, list_trips, plan_trip, ...).
const TAX_QUICK: readonly Key[] = ['quick.taxDeduct', 'quick.taxBescheid', 'quick.taxTrips']
const TAX_PATH = '/papers/tax'

// The page as context: where the person is, whose data, the open record, and what the page itself
// offers (its selection). Each is a chip the person can take away before sending.
function usePageChips(t: TFunction<Key>): AssistantChip[] {
  const nav = useOptionalNav()
  const { locale } = useLocale()
  const tShell = useT(shellMessages)
  const { scope } = useScope()
  const { search } = useLocation()
  const { pageChips } = useAssistant()
  return useMemo(() => {
    const out: AssistantChip[] = []
    if (nav?.location)
      out.push({ id: 'page', label: crumbs(nav.location, locale).join(' → '), icon: 'grid' })
    if (nav?.scopeMode === 'scoped')
      out.push({ id: 'scope', label: tShell(`scope.${scope}`), icon: 'users' })
    const open = parseOpen(new URLSearchParams(search).get(OPEN_PARAM))
    if (open)
      out.push({ id: `open:${open.kind}:${open.id}`, label: t('context.record'), icon: 'doc' })
    return [...out, ...pageChips]
  }, [nav?.location, nav?.scopeMode, scope, search, locale, tShell, pageChips, t])
}

// «Помощник» over any page (agents/agent-panel.html): docked beside it from 1280px, over it below,
// a sheet from the bottom on a phone. The page's context as removable chips, the conversation with
// its tool calls and plan cards, the hub's quick tasks, and a mark when the conversation read the
// person's mail (whatever the spouse would see then needs their approval in the app).
export function AssistantPanel() {
  const t = useT(messages)
  const titleId = useId()
  const errorText = useDescribeError(messages)
  const navigate = useNavigate()
  const assistant = useAssistant()
  const nav = useOptionalNav()
  const me = useMe()
  const width = useViewportWidth()
  const turn = useTurn()
  const [session, setSession] = useState<string | null>(readSession)
  // The request that opened the panel fills it on the first render; later ones replace it.
  const [text, setText] = useState(() => assistant.request?.text ?? '')
  const [extra, setExtra] = useState<readonly AssistantChip[]>(() => assistant.request?.chips ?? [])
  const seen = useRef(assistant.request?.seq)
  const [dropped, setDropped] = useState<readonly string[]>([])
  const page = usePageChips(t)
  // A «Спросить агента» brings its own context (the palette's trimmed one, a decision); ⌘J and the
  // next message take the page's.
  const chips = (extra.length > 0 ? extra : page).filter((c) => !dropped.includes(c.id))

  // A new «Спросить агента»: its text into the composer, its chips first.
  const request = assistant.request
  useEffect(() => {
    if (!request || request.seq === seen.current) return
    seen.current = request.seq
    setText(request.text)
    setExtra(request.chips)
    setDropped([])
  }, [request])

  const info = useRpcQuery(ChatService.method.getAgentInfo, {}, { staleTime: Infinity })
  const agentSession = useRpcQuery(
    HomeService.method.listSessions,
    { conversationId: session ?? '', days: 90 },
    { enabled: session !== null },
  )
  const tainted = agentSession.data?.items.some((x) => x.mailTaint) ?? false
  const spouse = me.data?.household?.members.find((m) => !m.isMe)
  const hub = nav?.location?.hub.id
  const quick = nav?.location?.tab?.path.startsWith(TAX_PATH) ? TAX_QUICK : hub && QUICK[hub]

  const pick = (id: string | null) => {
    setSession(id)
    writeSession(id)
  }
  const send = (content: string) => {
    void turn.send(session, askDraft(content, chips, t('context.label')), pick)
    setExtra([])
  }

  return (
    <Drawer
      open
      onClose={assistant.close}
      labelledBy={titleId}
      width={PANEL_W}
      side={width <= 760 ? 'bottom' : 'right'}
      testId={PANEL_TEST_ID}
      closeTestId="assistant-close"
      header={
        <div className={s.head}>
          <span id={titleId} className={s.title}>
            <Icon name="spark" size={16} />
            {t('panel.title')}
          </span>
          {tainted && (
            <Chip tone="private" icon={<Icon name="lock" size={12} />}>
              {t('panel.mail')}
            </Chip>
          )}
          <span className={s.headEnd}>
            <IconButton
              label={t('panel.new')}
              icon={<Icon name="plus" size={16} />}
              size="sm"
              onPress={() => pick(null)}
            />
            <IconButton
              label={t('panel.full')}
              icon={<Icon name="ext" size={16} />}
              size="sm"
              onPress={() => {
                assistant.ask({ text, chips })
                navigate(
                  session ? `${ASSIST_PATH}?session=${encodeURIComponent(session)}` : ASSIST_PATH,
                )
              }}
            />
          </span>
        </div>
      }
      footer={
        <div className={s.foot}>
          {quick && (
            // biome-ignore lint/a11y/useSemanticElements: a row of prompt buttons, not a form fieldset
            <div className={s.quick} role="group" aria-label={t('quick.label')}>
              {quick.map((k) => (
                <button
                  key={k}
                  type="button"
                  className={s.quickBtn}
                  onClick={() => setText(t(PROMPT[k] ?? k))}
                >
                  {t(k)}
                </button>
              ))}
            </div>
          )}
          <Composer
            compact
            text={text}
            onText={setText}
            available={info.data?.available ?? true}
            webSearch={info.data?.webSearch ?? false}
            model={info.data?.model}
            running={turn.pending !== null}
            onSend={send}
            onStop={turn.stop}
          />
          <KbdHints
            items={[
              { keys: '↵', text: t('panel.send') },
              { keys: '⌘J', text: t('panel.closeHint') },
            ]}
          />
        </div>
      }
    >
      <div className={s.body}>
        {tainted && (
          <p className={s.mail} role="note">
            <Icon name="lock" size={14} />
            {spouse
              ? t('panel.mailNotice', { spouse: memberName(spouse) })
              : t('panel.mailNoticeAlone')}
          </p>
        )}
        {chips.length > 0 && (
          <div className={s.context}>
            <span className={s.contextLabel}>{t('panel.context')}</span>
            {chips.map((c) => (
              <ContextChip
                key={c.id}
                label={c.label}
                {...(c.icon ? { icon: <Icon name={c.icon} size={12} /> } : {})}
                onRemove={() => setDropped((x) => [...x, c.id])}
              />
            ))}
          </div>
        )}
        {session ? (
          <Conversation sessionId={session} pending={turn.pending} compact />
        ) : (
          <p className={s.empty}>{t('panel.empty')}</p>
        )}
        {turn.error !== null && (
          <p className="notice error" role="alert">
            {errorText(turn.error)}
          </p>
        )}
      </div>
    </Drawer>
  )
}
