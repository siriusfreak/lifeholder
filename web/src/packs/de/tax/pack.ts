import { lazy } from 'react'
import type { TaxPack } from '../../../modules/tax/packApi.ts'

// The German tax system's part of the tax pages (ADR 0006 §6, the tax module's packSlot.tsx):
// the Steuerbescheid check with the Einspruch draft and the Steuerklassen simulator as sections of
// «Год и Bescheid», the small checks (bAV subsidy, §39a Freibetrag, ELSTER mails,
// Freistellungsauftrag, church tax) as cards under the findings, and the short names of two forms
// on a finding's chip. The catalogue lists the sections with their labels.
const pack: TaxPack = {
  jurisdiction: 'DE',
  sections: {
    year: {
      bescheid: lazy(() => import('./NoticesSection.tsx')),
      simulator: lazy(() => import('./SimulatorSection.tsx')),
    },
  },
  cards: { 'declaration.checks': lazy(() => import('./SmallChecks.tsx')) },
  formChips: { Haushaltsnahe: '§35a', main: 'ESt' },
}

export default pack
