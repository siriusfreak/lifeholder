import { useQuery } from '@connectrpc/connect-query'
import { lazy, type ReactNode, Suspense } from 'react'
import { IdentityService } from '../gen/lifeholder/identity/v1/identity_pb.ts'

// The first-run setup of a fresh installation (ADR 0004 §4): while the server says the household waits for
// its country pack and the caller is the one who chooses (a member with the owner role), the form replaces
// the shell. Everyone else, and everything while the answer is loading or failed (an older server has no
// such call), gets the shell as before: a household from before the setup existed is never pending.
const SetupForm = lazy(() => import('./SetupForm.tsx'))

export function SetupGate({ children }: { children: ReactNode }) {
  const setup = useQuery(
    IdentityService.method.getSetup,
    {},
    { staleTime: Number.POSITIVE_INFINITY, retry: false, select: (r) => r.setup },
  )
  const v = setup.data
  if (!v?.pending || !v.canComplete) return children
  return (
    <Suspense fallback={null}>
      <SetupForm setup={v} />
    </Suspense>
  )
}
