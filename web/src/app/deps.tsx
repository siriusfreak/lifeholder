import { createContext, type ReactNode, useContext } from 'react'
import type { EventSourceFactory } from '../api/events.ts'
import type { Uploader } from '../api/upload.ts'

// Browser capabilities the shell needs, injected so tests can replace them (no globals mocked).
export interface ShellDeps {
  // undefined = no live updates (e.g. an environment without EventSource).
  createEventSource?: EventSourceFactory | undefined
  // undefined = uploads go through the fetch client, without progress.
  upload?: Uploader | undefined
}

const DepsContext = createContext<ShellDeps>({})

export function ShellDepsProvider({ value, children }: { value: ShellDeps; children: ReactNode }) {
  return <DepsContext.Provider value={value}>{children}</DepsContext.Provider>
}

export function useShellDeps(): ShellDeps {
  return useContext(DepsContext)
}
