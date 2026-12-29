import {
  createContext,
  lazy,
  type ReactNode,
  Suspense,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import { useLocation } from 'react-router'
import type { IconName } from '../ui/icons.tsx'

// «Помощник» from any page (AGENT-FIRST §5в, owner decision fe-chat_placement): the header's spark
// button, ⌘J, the palette's «Спросить агента» and a card's «Спросить агента» open the assistant
// panel beside the page — docked from 1280px, over it below, a sheet on a phone — with a draft and
// the page's context as chips the person can take away. Nothing is sent on its own: the person
// reads the draft and sends it. The full-screen chat stays the hub «Помощник» (/assistant).

export const ASSIST_PATH = '/assistant'
// A question and its context fit a message; longer text is cut.
export const ASK_MAX = 2000

// A piece of context for the agent: the page, a selection, the open record, a decision.
export interface AssistantChip {
  id: string
  label: string
  icon?: IconName
}

export interface AskOptions {
  text?: string
  chips?: readonly AssistantChip[]
}

// The panel's root (ui/Drawer data-testid): ⌘J closes it even while it is a modal overlay.
export const PANEL_TEST_ID = 'assistant-panel'

// What the panel is asked to show: a new request replaces the draft and the chips once.
export interface AskRequest {
  seq: number
  text: string
  chips: readonly AssistantChip[]
}

// The message the agent gets: the person's words, then the context they kept as a last line. The
// words come first because the first message titles the conversation (a context line first made
// every panel conversation «Контекст: …»).
export function askDraft(
  text: string,
  chips: readonly AssistantChip[],
  contextLabel: string,
): string {
  const tail =
    chips.length > 0 ? `\n\n${contextLabel}: ${chips.map((c) => c.label).join(', ')}` : ''
  return `${text.slice(0, ASK_MAX - tail.length)}${tail}`.slice(0, ASK_MAX)
}

// ⌘J / Ctrl+J opens or closes the assistant (ds: «Помощник ⌘J»), not over a modal dialog.
export function isAssistantShortcut(
  e: Pick<KeyboardEvent, 'key' | 'metaKey' | 'ctrlKey' | 'altKey' | 'shiftKey'>,
): boolean {
  return (e.metaKey || e.ctrlKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 'j'
}

interface AssistantValue {
  isOpen: boolean
  ask(opts?: AskOptions): void
  close(): void
  request: AskRequest | null
  // What the current page adds as context (its selection), newest owner last.
  pageChips: readonly AssistantChip[]
  setPageChips(owner: string, chips: readonly AssistantChip[]): void
}

const AssistantContext = createContext<AssistantValue>({
  isOpen: false,
  ask: () => {},
  close: () => {},
  request: null,
  pageChips: [],
  setPageChips: () => {},
})

export function useAssistant(): AssistantValue {
  return useContext(AssistantContext)
}

// A page offers context to the assistant while it is mounted («3 транзакции» of its selection).
export function useAssistantContext(owner: string, chips: readonly AssistantChip[]): void {
  const { setPageChips } = useAssistant()
  const key = chips.map((c) => `${c.id}\u0000${c.label}`).join('\u0001')
  const latest = useRef(chips)
  latest.current = chips
  // biome-ignore lint/correctness/useExhaustiveDependencies: key stands for chips
  useEffect(() => {
    setPageChips(owner, latest.current)
    return () => setPageChips(owner, [])
  }, [owner, key, setPageChips])
}

// The panel loads in its own chunk on first open, not with every page.
const AssistantPanel = lazy(() =>
  import('../modules/chat/panel/AssistantPanel.tsx').then((m) => ({ default: m.AssistantPanel })),
)

export function AssistantProvider({ children }: { children: ReactNode }) {
  const [isOpen, setOpen] = useState(false)
  const [request, setRequest] = useState<AskRequest | null>(null)
  const [owned, setOwned] = useState<Readonly<Record<string, readonly AssistantChip[]>>>({})
  const seq = useRef(0)
  const { pathname } = useLocation()
  const ask = useCallback((opts: AskOptions = {}) => {
    seq.current += 1
    setRequest({
      seq: seq.current,
      text: (opts.text ?? '').slice(0, ASK_MAX),
      chips: opts.chips ?? [],
    })
    setOpen(true)
  }, [])
  const close = useCallback(() => setOpen(false), [])
  const setPageChips = useCallback((owner: string, chips: readonly AssistantChip[]) => {
    setOwned((x) => {
      if (chips.length === 0) {
        if (!(owner in x)) return x
        const { [owner]: _, ...rest } = x
        return rest
      }
      return { ...x, [owner]: chips }
    })
  }, [])
  const pageChips = useMemo(() => Object.values(owned).flat(), [owned])
  // The full-screen chat is the assistant itself: the panel steps aside there.
  const onHub = pathname === ASSIST_PATH
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (
        !isAssistantShortcut(e) ||
        document.querySelector(`[aria-modal="true"]:not([data-testid="${PANEL_TEST_ID}"])`)
      )
        return
      e.preventDefault()
      setOpen((o) => {
        if (!o) {
          seq.current += 1
          setRequest({ seq: seq.current, text: '', chips: [] })
        }
        return !o
      })
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])
  const value = useMemo(
    () => ({ isOpen, ask, close, request, pageChips, setPageChips }),
    [isOpen, ask, close, request, pageChips, setPageChips],
  )
  return (
    <AssistantContext.Provider value={value}>
      {children}
      {isOpen && !onHub && (
        <Suspense fallback={null}>
          <AssistantPanel />
        </Suspense>
      )}
    </AssistantContext.Provider>
  )
}
