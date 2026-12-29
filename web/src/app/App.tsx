import { createClient, type Transport } from '@connectrpc/connect'
import { TransportProvider } from '@connectrpc/connect-query'
import { type QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { useEffect, useMemo } from 'react'
import { RouterProvider } from 'react-router/dom'
import type { EventSourceFactory } from '../api/events.ts'
import type { Uploader } from '../api/upload.ts'
import { IdentityService } from '../gen/lifeholder/identity/v1/identity_pb.ts'
import { I18nProvider } from '../i18n/I18nProvider.tsx'
import type { Locale } from '../i18n/messages.ts'
import { DensityProvider } from './density.tsx'
import { ShellDepsProvider } from './deps.tsx'
import { ErrorBoundary } from './ErrorBoundary.tsx'
import { latestSave } from './latestSave.ts'
import { followHouseholdZone, localeUpdate, setMe } from './me.ts'
import { PrivacyProvider } from './privacy.tsx'
import { ThemeProvider } from './theme.tsx'

export type AppRouter = Parameters<typeof RouterProvider>[0]['router']

export interface AppProps {
  queryClient: QueryClient
  // The RPC API (api/transport.ts); connect-query hooks call it inside the same QueryClient.
  transport: Transport
  // The transport of the UI language switch, sent with keepalive (createTransport's option); the
  // app's transport when absent.
  keepaliveTransport?: Transport | undefined
  router: AppRouter
  initialLocale: Locale
  createEventSource?: EventSourceFactory | undefined
  upload?: Uploader | undefined
}

// Composition of the providers; every dependency comes in through props (main.tsx or a test).
export function App({
  queryClient,
  transport,
  keepaliveTransport,
  router,
  initialLocale,
  createEventSource,
  upload,
}: AppProps) {
  // Best effort: the language switch must work even if the server cannot store it right now.
  // keepalive: a switch right before a reload or a link out of the SPA still reaches the server,
  // which would otherwise hand the old language back on the next load. One update at a time
  // (latestSave): two quick switches cannot reach the server out of order, and only the latest
  // switch's answer updates the cached profile; a switch still waiting when the page goes away is
  // sent at once.
  const localeSave = useMemo(
    () =>
      latestSave(
        (locale: Locale) =>
          createClient(IdentityService, keepaliveTransport ?? transport).updateMe(
            localeUpdate(locale),
          ),
        (res) => setMe(queryClient, transport, res.me),
      ),
    [transport, keepaliveTransport, queryClient],
  )
  useEffect(() => {
    window.addEventListener('pagehide', localeSave.flush)
    return () => window.removeEventListener('pagehide', localeSave.flush)
  }, [localeSave])
  // The household's days are counted in its own zone once GetMe names it. The kit's dates come
  // with the pages that use them (with @internationalized/date), not in the main bundle; the cache
  // is read as soon as they are there, before a page counts a day.
  useEffect(() => {
    let stop: (() => void) | undefined
    let gone = false
    void import('../ui/kit/dates.ts').then(({ setHouseholdZone }) => {
      if (!gone) stop = followHouseholdZone(queryClient, setHouseholdZone)
    })
    return () => {
      gone = true
      stop?.()
    }
  }, [queryClient])
  const persistLocale = localeSave.save
  const deps = useMemo(() => ({ createEventSource, upload }), [createEventSource, upload])
  return (
    <QueryClientProvider client={queryClient}>
      <TransportProvider transport={transport}>
        <PrivacyProvider>
          {(hideAmounts) => (
            <I18nProvider
              initialLocale={initialLocale}
              onPersist={persistLocale}
              maskMoney={hideAmounts}
            >
              <ThemeProvider>
                <DensityProvider>
                  <ErrorBoundary>
                    <ShellDepsProvider value={deps}>
                      <RouterProvider router={router} />
                    </ShellDepsProvider>
                  </ErrorBoundary>
                </DensityProvider>
              </ThemeProvider>
            </I18nProvider>
          )}
        </PrivacyProvider>
      </TransportProvider>
    </QueryClientProvider>
  )
}
