// The share-target service worker (src/sw.ts, built to /sw.js) is registered in production builds
// only: it answers the share sheet's POST to /capture/share and clears the phone's capture data on
// sign-out. It caches nothing, so every page load still goes through the OIDC gateway.
export function registerShareWorker(
  nav: Navigator | undefined = typeof navigator === 'undefined' ? undefined : navigator,
  enabled: boolean = import.meta.env.PROD,
): Promise<boolean> {
  if (!enabled || !nav || !('serviceWorker' in nav)) return Promise.resolve(false)
  return nav.serviceWorker
    .register('/sw.js', { scope: '/' })
    .then(() => true)
    .catch(() => false)
}
