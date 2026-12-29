import { storeLocale } from './storedLocale.ts'

// Playwright globalSetup: the members of E2E_BASE (and E2E_BASE_B, the second member's server)
// store Russian before any spec runs (storedLocale.ts). Without E2E_BASE the specs skip themselves
// and nothing is called.
export default async function globalSetup() {
  for (const base of [process.env.E2E_BASE, process.env.E2E_BASE_B]) {
    if (base) await storeLocale(base)
  }
}
