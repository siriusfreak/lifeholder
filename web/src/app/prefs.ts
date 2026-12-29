import { create } from '@bufbuild/protobuf'
import {
  createConnectQueryKey,
  useMutation,
  useQuery,
  useTransport,
} from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import {
  GetShellPrefsResponseSchema,
  IdentityService,
  type ShellPrefs,
  ShellPrefsSchema,
} from '../gen/lifeholder/identity/v1/identity_pb.ts'

// The caller's own shell preferences (IdentityService.GetShellPrefs / SaveShellPrefs, private per
// member): the modules pinned to «Избранное» and the modules hidden from the navigation. They
// follow the person across devices, so the second spouse can keep a short menu of their own.
export type { ShellPrefs }

export interface ShellPrefsInput {
  pinned: string[]
  hidden: string[]
}

export const DEFAULT_PREFS: ShellPrefs = create(ShellPrefsSchema, {
  pinned: [],
  hidden: [],
  saved: false,
})

// Modules that cannot be hidden: without settings there would be no way back.
export const UNHIDEABLE: readonly string[] = ['settings']

export interface ShellPrefsValue {
  prefs: ShellPrefs
  // true once the server answered (or failed).
  ready: boolean
  // true once the saved preferences were read: only then may a change be saved, since a save
  // writes them whole (defaults saved over a failed or pending read would wipe the stored ones).
  loaded: boolean
  save(next: ShellPrefsInput): void
}

export function useShellPrefs(): ShellPrefsValue {
  const transport = useTransport()
  const queryClient = useQueryClient()
  const q = useQuery(
    IdentityService.method.getShellPrefs,
    {},
    { staleTime: 5 * 60_000, retry: false, select: (r) => r.shellPrefs },
  )
  const key = createConnectQueryKey({
    schema: IdentityService.method.getShellPrefs,
    input: {},
    transport,
    cardinality: 'finite',
  })
  const put = (shellPrefs: ShellPrefs | undefined) =>
    queryClient.setQueryData(key, create(GetShellPrefsResponseSchema, { shellPrefs }))
  const m = useMutation(IdentityService.method.saveShellPrefs, {
    // Optimistic: the sidebar follows the click at once; the server's answer (deduplicated,
    // pinned wins over hidden) replaces it.
    onMutate: (next) => {
      put(
        create(ShellPrefsSchema, {
          pinned: next.pinned ?? [],
          hidden: next.hidden ?? [],
          saved: true,
        }),
      )
    },
    onSuccess: (res) => put(res.shellPrefs),
    onError: () => void queryClient.invalidateQueries({ queryKey: key }),
  })
  const { mutate } = m
  const loaded = q.isSuccess
  const save = useCallback(
    (next: ShellPrefsInput) => {
      if (loaded) mutate({ pinned: next.pinned, hidden: next.hidden })
    },
    [mutate, loaded],
  )
  return { prefs: q.data ?? DEFAULT_PREFS, ready: !q.isPending, loaded, save }
}

export function toggled(list: readonly string[], id: string): string[] {
  return list.includes(id) ? list.filter((x) => x !== id) : [...list, id]
}
