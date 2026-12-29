import { createContext, type ReactNode, useCallback, useContext, useMemo } from 'react'
import { useSearchParams } from 'react-router'
import { useT } from '../i18n/I18nProvider.tsx'
import { shellMessages } from '../i18n/shell.ts'

// Whose data a page shows (§6): mine = rows I own, household = shared rows, all = everything RLS
// lets me see. Kept in the URL (?scope=) so a view can be bookmarked and survives reloads; the
// context saves every page from parsing it again. Query keys must include it.
export const SCOPES = ['mine', 'household', 'all'] as const
export type Scope = (typeof SCOPES)[number]
export const DEFAULT_SCOPE: Scope = 'all'
export const SCOPE_PARAM = 'scope'

export function parseScope(value: string | null): Scope {
  return (SCOPES as readonly string[]).includes(value ?? '') ? (value as Scope) : DEFAULT_SCOPE
}

// Search string that carries the scope into links to other sections.
export function scopeSearch(scope: Scope): string {
  return scope === DEFAULT_SCOPE ? '' : `?${SCOPE_PARAM}=${scope}`
}

interface ScopeValue {
  scope: Scope
  setScope(scope: Scope): void
}

const ScopeContext = createContext<ScopeValue | null>(null)

export function ScopeProvider({ children }: { children: ReactNode }) {
  const [params, setParams] = useSearchParams()
  const scope = parseScope(params.get(SCOPE_PARAM))
  const setScope = useCallback(
    (next: Scope) => {
      setParams((prev) => {
        const p = new URLSearchParams(prev)
        p.set(SCOPE_PARAM, next)
        return p
      })
    },
    [setParams],
  )
  const value = useMemo(() => ({ scope, setScope }), [scope, setScope])
  return <ScopeContext.Provider value={value}>{children}</ScopeContext.Provider>
}

export function useScope(): ScopeValue {
  const v = useContext(ScopeContext)
  if (!v) throw new Error('useScope must be used inside <ScopeProvider>')
  return v
}

export function ScopeSwitcher() {
  const { scope, setScope } = useScope()
  const t = useT(shellMessages)
  return (
    // biome-ignore lint/a11y/useSemanticElements: a fieldset would break the segmented-control layout; role=group carries the same meaning.
    <div className="seg" role="group" aria-label={t('scope.label')} data-testid="scope-switcher">
      {SCOPES.map((s) => (
        <button
          key={s}
          type="button"
          aria-pressed={scope === s}
          data-testid={`scope-${s}`}
          onClick={() => setScope(s)}
        >
          {t(`scope.${s}`)}
        </button>
      ))}
    </div>
  )
}
