import type { Locale } from './locales.ts'

// The web app manifest of each UI locale (web/public/manifest*.json): the installed app's name,
// its shortcuts' names and the manifest's lang. index.html links the reference (English) one; the
// provider points the link at the locale's on every switch. A locale without its own file keeps
// the English one: it is added here together with web/public/manifest.<locale>.json.
const MANIFESTS: Readonly<Record<Locale, string>> = {
  en: '/manifest.json',
  ru: '/manifest.ru.json',
  de: '/manifest.de.json',
}

export function pwaManifest(locale: Locale): string {
  return MANIFESTS[locale]
}
