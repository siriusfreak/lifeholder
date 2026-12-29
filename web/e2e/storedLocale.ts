// The e2e specs and the visual screenshots read the Russian UI, written while Russian was the
// default. A member seeded on a fresh database now stores English (users.locale defaults to en),
// and the shell adopts the stored language over the browser's, so the runs store ru first: the
// signed-in member of each server (DEV_AUTH_USER) gets locale ru through UpdateMe, as the profile
// menu's switch does.

export async function storeLocale(base: string, locale: 'LOCALE_RU' | 'LOCALE_EN' = 'LOCALE_RU') {
  const res = await fetch(`${base}/lifeholder.identity.v1.IdentityService/UpdateMe`, {
    method: 'POST',
    // The CSRF check wants the header and the app's own origin (PUBLIC_ORIGIN).
    headers: {
      'Content-Type': 'application/json',
      'Connect-Protocol-Version': '1',
      'X-Lifeholder-CSRF': '1',
      Origin: new URL(base).origin,
    },
    body: JSON.stringify({ locale }),
  })
  if (!res.ok)
    throw new Error(`UpdateMe on ${base}: ${res.status} ${(await res.text()).slice(0, 300)}`)
}
