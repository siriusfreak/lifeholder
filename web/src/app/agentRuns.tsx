import {
  createContext,
  lazy,
  type ReactNode,
  Suspense,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
} from 'react'

// What an agent just applied (owner decision fe-live_agent_changes): the actions.executed notice of
// the shell's stream brings a toast «Агент изменил N записей · Посмотреть · Отменить», and the
// records it changed (and its card) are marked for a while, so the person sees what moved under
// them. The provider only keeps the marks; the listener that reads the plan and toasts loads in
// its own chunk (the decision card's words and the actions client stay out of the main bundle).

// How long a changed record stays marked.
export const HIGHLIGHT_MS = 2 * 60_000

export interface AgentChanges {
  // Decisions applied by an agent just now.
  decisions: ReadonlySet<string>
  // Their records, as entity:id («transaction:…»).
  records: ReadonlySet<string>
}

export interface Mark {
  decision: string
  records: string[]
}

const empty: AgentChanges = { decisions: new Set(), records: new Set() }
const AgentChangesContext = createContext<AgentChanges>(empty)

export function useAgentChanges(): AgentChanges {
  return useContext(AgentChangesContext)
}

const AgentRunsListener = lazy(() => import('./agentRunsListener.tsx'))

export function AgentRunsProvider({ children }: { children: ReactNode }) {
  const [marks, setMarks] = useState<readonly (Mark & { until: number })[]>([])
  const onMark = useCallback((m: Mark) => {
    setMarks((xs) => [
      ...xs.filter((x) => x.decision !== m.decision),
      { ...m, until: Date.now() + HIGHLIGHT_MS },
    ])
  }, [])

  // Marks fade after HIGHLIGHT_MS.
  useEffect(() => {
    if (marks.length === 0) return
    const next = Math.min(...marks.map((m) => m.until)) - Date.now()
    const timer = setTimeout(
      () => setMarks((m) => m.filter((x) => x.until > Date.now())),
      Math.max(0, next),
    )
    return () => clearTimeout(timer)
  }, [marks])

  const value = useMemo<AgentChanges>(
    () =>
      marks.length === 0
        ? empty
        : {
            decisions: new Set(marks.map((m) => m.decision)),
            records: new Set(marks.flatMap((m) => m.records)),
          },
    [marks],
  )
  return (
    <AgentChangesContext.Provider value={value}>
      {children}
      <Suspense fallback={null}>
        <AgentRunsListener onMark={onMark} />
      </Suspense>
    </AgentChangesContext.Provider>
  )
}
