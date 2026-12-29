import type { IconName } from '../../ui/icons.tsx'

// The sections of Settings, in the order of its table of contents (agents/settings.html). Each is
// a card with an anchor (#id) and a deep link (?section=id): the TOC on a desktop, the list of a
// phone's list → detail.
export const SECTIONS = [
  'profile',
  'household',
  'connections',
  'notifications',
  'assistant',
  'screen',
  'changes',
  'data',
] as const
export type SectionId = (typeof SECTIONS)[number]

export const SECTION_ICON: Readonly<Record<SectionId, IconName>> = {
  profile: 'user',
  household: 'users',
  connections: 'link',
  notifications: 'clock',
  assistant: 'spark',
  screen: 'grid',
  changes: 'undo',
  data: 'archive',
}

// Sections that left Settings for a page of their own in «Система»: an old deep link (#mcp,
// ?section=redaction) goes there.
export const MOVED: Readonly<Record<string, string>> = {
  mcp: '/system/agents',
  tokens: '/system/agents',
  agents: '/system/agents',
  redaction: '/system/llm-log',
  llm: '/system/llm-log',
  sources: '/system/sources',
  health: '/system/sources',
  export: '/system/export',
  retention: '/system/retention',
}

export function isSection(id: string): id is SectionId {
  return (SECTIONS as readonly string[]).includes(id)
}

// Older links name a section by what is in it: the Google callback (?google=linked, built by the
// server) is about a connection, the mute button of a push (?mute=<topic>#notifications) about the
// notifications.
export function sectionOf(params: URLSearchParams, hash: string): string | undefined {
  const named = params.get('section') ?? (hash.replace(/^#/, '') || undefined)
  if (named) return named
  if (params.has('google') || params.has('google_error')) return 'connections'
  if (params.has('mute')) return 'notifications'
  return undefined
}

// A link to one section of Settings.
export function settingsLink(section: SectionId, params: Record<string, string> = {}): string {
  const q = new URLSearchParams({ section, ...params })
  return `/system/settings?${q.toString()}`
}
