import type { DescEnum } from '@bufbuild/protobuf'
import { useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { enumName } from '../../api/restShape.ts'
import { serviceKey } from '../../api/rpcKeys.ts'
import type { Money } from '../../gen/lifeholder/common/v1/money_pb.ts'
import {
  Assessment,
  type Citation,
  CitationKind,
  type TaxOverview,
  type TaxPerson,
  TaxService,
  type Variant,
} from '../../gen/lifeholder/tax/v1/tax_pb.ts'
import { TAX_RPC_SERVICES } from './manifestMessages.ts'

// The tax pages on lifeholder.tax.v1 and the seven module packages (ARCH-V2 §4.3): the services,
// the year's overview every view reads, the refresh after a change, and the few helpers the views
// share for proto values (Money, enum short names).

export { TaxService }

// The amount of a Money ("0" when the field is absent).
export function amt(m: Money | undefined): string {
  return m?.amount ?? '0'
}

export function num(m: Money | undefined): number {
  return Number(amt(m))
}

// An enum value's short name ("joint", "action"), '' for unspecified.
export function nameOf(e: DescEnum, v: number | undefined): string {
  return enumName(e, v)
}

export function useTaxYears() {
  return useQuery(TaxService.method.listTaxYears, {})
}

export function useOverview(year: number, enabled = true) {
  return useQuery(TaxService.method.getTaxOverview, { year }, { enabled })
}

// The variant the year is assessed by: the chosen one, the separate one when a joint one does not
// exist (a single person).
export function mainVariant(ov: TaxOverview): Variant | undefined {
  return ov.chosen === Assessment.JOINT && ov.joint ? ov.joint : ov.separate
}

// useInvalidateTax refreshes every tax query: the core's and the seven modules' services.
export function useInvalidateTax(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(async () => {
    await Promise.all(
      TAX_RPC_SERVICES.map((name) => queryClient.invalidateQueries({ queryKey: serviceKey(name) })),
    )
  }, [queryClient])
}

// The name a person goes by on the tax pages.
export function personName(p: TaxPerson | undefined, me: string, spouse: string): string {
  if (!p) return spouse
  return p.displayName || (p.isMe ? me : spouse)
}

// "<kind>:<uuid>" of an evidence citation.
export function refParts(ref: string | undefined): [string, string] {
  const [kind = '', id = ''] = (ref ?? '').split(':')
  return [kind, id]
}

export function isPayslip(c: Pick<Citation, 'ref'>): boolean {
  return refParts(c.ref)[0] === 'payslip'
}

// Evidence citations of one source share its label: an employer's payslips and their documents, a
// broker's events. They show as one entry with the count instead of a row of identical names.
export interface CiteGroup {
  label: string
  cites: Citation[]
}

export function groupCitations(cites: readonly Citation[]): CiteGroup[] {
  const out: CiteGroup[] = []
  const byLabel = new Map<string, CiteGroup>()
  for (const c of cites) {
    const key = c.kind === CitationKind.EVIDENCE && c.ref ? c.label : null
    const g = key === null ? undefined : byLabel.get(key)
    if (g) {
      g.cites.push(c)
      continue
    }
    const n: CiteGroup = { label: c.label, cites: [c] }
    out.push(n)
    if (key !== null) byLabel.set(key, n)
  }
  return out
}
