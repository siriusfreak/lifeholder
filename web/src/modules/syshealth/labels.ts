import type { ModuleManifest } from '../../app/module.ts'
import { defineMessages, type Locale } from '../../i18n/messages.ts'
import { modules } from '../registry.ts'

// Names of background job kinds and a plain-language reading of their errors, so «Состояние»
// says «Документы: распознавание документа» and «задача отменена» instead of «documents.extract»
// and «JobCancelError: …». A kind without its own name is named by its module («Налоги: фоновая
// задача»); the code stays in the tooltip, the raw error text under «Подробности».
//
// The names of a unit and its jobs come from the manifest of the web module that stands for it
// (`health`, ADR 0001 §10), so a plugin or pack names its own; here are only the platform's (actions,
// events), search's (no manifest of its own), tax's (until its manifest names them) and the errors.
export const jobLabels = defineMessages({
  en: {
    'area.actions': 'Actions',
    'area.events': 'Events',
    'area.search': 'Search',
    'area.tax': 'Taxes',
    'job.generic': '{area}: background job',

    'job.search.embed': 'Search: index a record',
    'job.search.embed_sweep': 'Search: index what is missing',
    'job.search.index': 'Search: index',
    'job.tax.evaluate': 'Taxes: recount a year',
    'job.tax.purchases_classify': 'Taxes: review purchases',
    'job.tax.purchases_refresh': 'Taxes: refresh purchases',
    'job.tax.trips_refresh': 'Taxes: refresh trips',

    'err.cancelled': 'the job was cancelled and will not retry',
    'err.timeout': 'took too long',
    'err.rateLimit': 'the service limited the number of requests',
    'err.auth': 'no access: the source needs to be reconnected',
    'err.network': 'the service could not be reached',
    'err.upstream': 'the service reported an error',
    'err.carrier': 'the carrier returned no parcel status',
    'err.account': 'the account is not linked or the bank closed access to it',
    'err.calendarSetup': 'the calendar is not set up',
    'err.extract': 'the document could not be read',
    'err.other': 'the job failed',
    'err.details': 'Details',
  },
  lazy: import.meta.glob('./labels.[a-z][a-z].ts', { import: 'default' }),
})

// The names of units (`area.<unit>`) and job kinds (`job.<kind>`) in a locale.
export type HealthNames = (locale: Locale) => ReadonlyMap<string, string>

// The names of these manifests' units and jobs and of the table above. A key both the table and a
// manifest name is a mistake (the registry already refuses one two manifests name).
export function healthNames(
  manifests: readonly Pick<ModuleManifest, 'id' | 'health'>[],
): HealthNames {
  const own = (k: string) => k !== 'job.generic' && (k.startsWith('area.') || k.startsWith('job.'))
  for (const m of manifests) {
    for (const k of Object.keys(m.health?.ru ?? {}))
      if (k in jobLabels.ru) throw new Error(`health label "${k}" of "${m.id}" is syshealth's own`)
  }
  const byLocale = new Map<Locale, ReadonlyMap<string, string>>()
  return (locale) => {
    let names = byLocale.get(locale)
    if (!names) {
      const table: [string, string][] = Object.entries(jobLabels[locale]).filter(([k]) => own(k))
      for (const m of manifests) table.push(...Object.entries(m.health?.[locale] ?? {}))
      names = new Map(table)
      byLocale.set(locale, names)
    }
    return names
  }
}

let registry: HealthNames | undefined

// The names of every module the registry collected.
function registryNames(): HealthNames {
  registry ??= healthNames(modules)
  return registry
}

// The name of a job kind: its own, else its unit's, else the code.
export function jobLabel(
  locale: Locale,
  kind: string,
  names: HealthNames = registryNames(),
): string {
  const own = names(locale).get(`job.${kind}`)
  if (own !== undefined) return own
  const area = names(locale).get(`area.${kind.split('.')[0]}`)
  if (area !== undefined) return jobLabels[locale]['job.generic'].replace('{area}', area)
  return kind
}

export type ErrorKind =
  | 'timeout'
  | 'rateLimit'
  | 'auth'
  | 'network'
  | 'upstream'
  | 'carrier'
  | 'account'
  | 'calendarSetup'
  | 'extract'
  | 'cancelled'
  | 'other'

// Content-free messages workers attach with jobs.Safe (RedactMiddleware stores only these and the
// class of their cause): the ones that say something to the person, by what they mean.
const SAFE_MESSAGES: [RegExp, ErrorKind][] = [
  [/carrier tracking failed/i, 'carrier'],
  [/account cannot sync/i, 'account'],
  [/calendar not configured/i, 'calendarSetup'],
  [/document extraction failed/i, 'extract'],
]

// What a job's error text (River's message: a Go error, English) means, from its known shapes.
// The order matters: the cause comes first, since a cancellation or a known Safe message can wrap
// one that needs action (a reauth); a timeout can mention a host. The row's state chip already
// says the job was cancelled, so 'cancelled' is only the answer when nothing more is known.
export function errorKind(raw: string): ErrorKind {
  if (/deadline exceeded|timed? ?out|timeout/i.test(raw)) return 'timeout'
  if (/\b429\b|rate.?limit|too many requests/i.test(raw)) return 'rateLimit'
  if (
    /\b40[13]\b|unauthori[sz]ed|forbidden|invalid_grant|oauth2|RetrieveError|reauth|consent (has )?expired/i.test(
      raw,
    )
  )
    return 'auth'
  if (
    /connection refused|connection reset|no such host|dial tcp|\bEOF\b|network is unreachable|\*url\.Error|\*net\.OpError/i.test(
      raw,
    )
  )
    return 'network'
  if (/\b50[0-4]\b|bad gateway|service unavailable/i.test(raw)) return 'upstream'
  for (const [re, kind] of SAFE_MESSAGES) if (re.test(raw)) return kind
  if (/JobCancelError|job cancel/i.test(raw)) return 'cancelled'
  return 'other'
}

export function errorText(locale: Locale, raw: string): string {
  return jobLabels[locale][`err.${errorKind(raw)}`]
}
