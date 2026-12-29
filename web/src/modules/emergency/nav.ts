import { createClient } from '@connectrpc/connect'
import { useTransport } from '@connectrpc/connect-query'
import { useQuery } from '@tanstack/react-query'
import { useEffect } from 'react'

// The Notfallordner's part of the shell (the manifest is in the main bundle, the generated code
// loads on first use): it reports presence for the dead-man switch (§9.39) and counts the spouse's
// binders open to the caller because their switch fired.

const SERVICE = 'lifeholder.emergency.v1.EmergencyService'
// Under the service's key, so emergency.* events and the page's changes refresh it too.
const NAV_KEY = ['connect-query', { serviceName: SERVICE, methodName: 'Nav' }]

async function client(transport: ReturnType<typeof useTransport>) {
  const { EmergencyService } = await import('../../gen/lifeholder/emergency/v1/emergency_pb.ts')
  return createClient(EmergencyService, transport)
}

// How often presence is reported at most while the person uses the app.
export const PRESENCE_EVERY_MS = 10 * 60 * 1000

// startPresence reports that the person opened the app, then again on their own interaction (a
// tap, a key, the tab coming back into view) at most every PRESENCE_EVERY_MS. A tab left open
// with nobody at it sends nothing more: background refetches never count as presence.
export function startPresence(
  send: () => Promise<unknown>,
  target: Pick<Window, 'addEventListener' | 'removeEventListener'> = window,
  doc: Pick<Document, 'visibilityState' | 'addEventListener' | 'removeEventListener'> = document,
  now: () => number = Date.now,
): () => void {
  let last = Number.NEGATIVE_INFINITY
  const ping = () => {
    if (doc.visibilityState !== 'visible') return
    const t = now()
    if (t - last < PRESENCE_EVERY_MS) return
    last = t
    send().catch(() => {
      last = Number.NEGATIVE_INFINITY // retry on the next interaction
    })
  }
  ping()
  target.addEventListener('pointerdown', ping, { passive: true })
  target.addEventListener('keydown', ping, { passive: true })
  doc.addEventListener('visibilitychange', ping)
  return () => {
    target.removeEventListener('pointerdown', ping)
    target.removeEventListener('keydown', ping)
    doc.removeEventListener('visibilitychange', ping)
  }
}

export function useEmergencyNav(): number | undefined {
  const transport = useTransport()
  useEffect(
    () => startPresence(async () => (await client(transport)).emergencyPresence({})),
    [transport],
  )
  const q = useQuery({
    queryKey: NAV_KEY,
    queryFn: async () => (await client(transport)).getEmergencyOverview({}),
    staleTime: 300_000,
  })
  return q.data?.overview?.releases.filter((r) => !r.mine).length
}
