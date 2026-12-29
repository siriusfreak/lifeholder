import type { QueryKey } from '@tanstack/react-query'
import type { ComponentType } from 'react'
import type { RouteObject } from 'react-router'
import type { Decision } from '../gen/lifeholder/actions/v1/actions_pb.ts'
import type { Messages } from '../i18n/messages.ts'
import type { IconName } from '../ui/icons.tsx'
import type { GroupId, HubId } from './hubs.ts'

// Whose data a module's pages show, which decides what the shell header offers (PLAN §2.2):
// scoped — the Мои / Общие / Все switcher (?scope=, app/scope.tsx); private — a fixed «Только мои»
// label (the records are the viewer's own, nobody else sees them); household — nothing (the
// household's shared records, or settings that are not anyone's records).
export type ScopeMode = 'scoped' | 'private' | 'household'

// One tab of a hub (app/hubs.ts): a route of the module, shown in the hub's tab bar. Tabs of
// several modules that share a group form one tab whose sections are a second row (Деньги →
// Анализ: обзор месяца, комиссии, цены).
export interface TabDef<K extends string = string> {
  // Unique within the module.
  id: string
  labelKey: K
  // Absolute path the tab links to; it is active there and below it (unless end).
  path: string
  // The hub the tab sits in, when not the module's own (money's forecast is in «План и капитал»).
  hub?: HubId
  group?: GroupId
  // Position in the hub (or group); the module's order when absent.
  order?: number
  // Active only on exactly path (an index tab whose siblings live below it).
  end?: boolean
  // More paths that belong to this tab (money's categories and stories are «На проверке»).
  also?: readonly string[]
  // The tab shows the module's useNavCount (the default tab does).
  count?: boolean
  // false keeps the tab's count off its hub's badge: its rows are already counted by another tab
  // of the hub (Home's queue lists the discussions waiting for the caller).
  rollup?: boolean
  // Overrides the module's scope mode on this tab's pages.
  scope?: ScopeMode
  // A page that configures the hub (rules, saved views): listed in the hub's «Настроить» menu
  // instead of as a tab.
  settings?: boolean
}

// How the decision queue («Решения», AGENT-FIRST §5а, owner decision fe-proposals_inbox) shows a
// kind of plan the module's actions make: its title (a message of the module, given {n}, the
// number of records the plan changes) and icon. The card itself — the server's diff, the agent's
// explanation under it, author, class, buttons — is the same for every kind; a kind no manifest
// names gets the generic title.
export interface DecisionKindDef<K extends string = string> {
  titleKey: K
  icon?: IconName
  // The labels of the diff's fields (category → «Категория»), from the module's messages; a
  // field not named here takes the queue's generic label, else stays as the server sent it.
  fields?: Readonly<Partial<Record<string, K>>>
  // A hook giving the display text of a field's value (a category key → its name), undefined to
  // keep the value as sent. Called once per card of the kind.
  useValue?: () => (field: string, value: string) => string | undefined
  // The kind's own part of the card, between its chips and the server's diff: what the plan
  // means in the kind's words (a rule's conditions, the decisions of a review plan). It reads
  // the plan's params (the author's) or its diff, never renders the agent's text as a link, and
  // loads with the first card of the kind (the card is in the main bundle).
  lead?: () => Promise<{ default: ComponentType<{ decision: Decision }> }>
}

// The sections of Settings a module may add a card to (settings slots, ADR 0001 §10): under the
// household's members and settings, and among the connections (before the DATEV and parcels rows).
export const SETTINGS_SLOT_SECTIONS = ['household', 'connections'] as const
export type SettingsSlotSection = (typeof SETTINGS_SLOT_SECTIONS)[number]

// A card of the module on Settings (ADR 0001 §10): the module's own settings, shown on the one
// Settings page while the module is enabled. The component loads with the first Settings page that
// shows it, in its own chunk, so the main bundle carries only this entry.
export interface SettingsSlotDef {
  // Unique within the module.
  id: string
  section: SettingsSlotSection
  // Position among the section's cards of every module (ties: module order, then id).
  order: number
  load: () => Promise<{ default: ComponentType }>
}

// What a web module contributes to the shell. Each src/modules/<m>/index.ts default-exports one;
// the registry collects them with import.meta.glob, so adding a module never edits shell code.
// Plugins and packs bring theirs in web/src/plugins/<id>/index.ts and web/src/packs/<id>/index.ts.
export interface ModuleManifest<K extends string = string> {
  id: string
  // The server units (ADR 0001 §1: modules, packs, plugins) the module's pages need. The module is
  // shown, routed and loaded only while GetMe's enabled_modules and packs list each of them
  // (app/units.tsx); a module without any is the shell's own and always there. A plugin's or
  // pack's module names its unit.
  requires?: readonly string[]
  // The module's ru/en dictionary; navLabelKey and the tabs' labelKey are checked against it.
  messages: Messages<K>
  navLabelKey: K
  icon: IconName
  // The hub (sidebar item) the module lives in, and its position among the hub's tabs.
  hub: HubId
  order: number
  // The module's main page (absolute path): its default tab and the ⌘K «Перейти» target.
  path: string
  scope: ScopeMode
  // The module's tabs in its hub; one tab named navLabelKey at path when absent.
  tabs?: readonly TabDef<K>[]
  // Children of the shell layout route; paths are relative to '/'.
  routes: RouteObject[]
  // Server event kind or pattern ('document.*') -> TanStack Query key prefixes to invalidate.
  eventKinds: Readonly<Record<string, readonly QueryKey[]>>
  // Optional counter on the module's tab and its hub: a hook returning how many items wait;
  // 0 or undefined shows nothing. It runs inside the shell's providers like any component hook.
  // A string such as "50+" says the count is a lower bound (a capped page).
  useNavCount?: () => number | string | undefined
  // Action kind (finance.bulk_edit) -> how the decision queue names its plans.
  decisionKinds?: Readonly<Record<string, DecisionKindDef<K>>>
  // Sheets over any page, opened by ?add=<key> (the cash entry of «＋ Добавить»): the component
  // loads with the first opening. onClose drops ?add= and the sheet's own parameters.
  sheets?: Readonly<Record<string, SheetDef>>
  // The «⚙ Настроить» of the module's hub as a drawer over any of its pages (?configure=<part>,
  // money's rules, saved views and report): the hub's button opens it instead of the menu of its
  // settings pages. onClose drops ?configure=.
  configure?: SheetDef
  // The module's cards on Settings (Google, the banks, the brokers …), in their sections.
  settings?: readonly SettingsSlotDef[]
  // How «Система → Источники» names the background jobs of the server units this module stands
  // for (modules/syshealth/labels.ts): `area.<unit>` names a unit (a job without a name of its own
  // reads «<area>: фоновая задача»), `job.<kind>` one job kind. A key belongs to one manifest.
  health?: Messages<HealthLabelKey>
}

export type HealthLabelKey = `area.${string}` | `job.${string}`

export interface SheetDef {
  load: () => Promise<{ default: ComponentType<{ onClose: () => void }> }>
  // Parameters of the sheet's own (?mode=, ?wallet=), dropped with ?add= when it closes.
  params?: readonly string[]
  // A «Настроить» drawer: the part its hub's button opens (?configure=<part>; 'rules' when absent).
  part?: string
  // The hub's pages that show the button, each with the part it opens (all pages, with part, when
  // absent): «План и капитал»'s budget period and thresholds mean nothing on «Пенсия».
  pages?: Readonly<Record<string, string>>
}

export function defineModule<K extends string>(manifest: ModuleManifest<K>): ModuleManifest {
  return manifest
}

// What a plugin without pages of its own contributes to the shell (ADR 0001 §10): its cards on
// Settings. Its web folder (plugins/<id>/web, which the build copies to web/src/plugins/<id>)
// default-exports one from index.ts; a plugin with pages exports a ModuleManifest instead. The
// cards show while every unit in requires is enabled, the plugin's own id among them, so a plugin
// the installation leaves out (not configured, LIFEHOLDER_DISABLE) has none.
export interface PluginManifest {
  // The plugin's unit id (lifeholder.unit.yaml), unique among modules and plugins.
  id: string
  // The server units the cards need; the registry refuses a plugin that does not name its own id.
  requires: readonly string[]
  settings: readonly SettingsSlotDef[]
}

export function definePlugin(manifest: PluginManifest): PluginManifest {
  return manifest
}

// The module's tabs, the default one filled in.
export function moduleTabs(m: ModuleManifest): readonly TabDef[] {
  return m.tabs ?? [{ id: m.id, labelKey: m.navLabelKey, path: m.path, count: true }]
}
