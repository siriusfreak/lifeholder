import { type ComponentType, lazy, Suspense, useMemo } from 'react'
import type { ModuleManifest, SettingsSlotDef, SettingsSlotSection } from '../../app/module.ts'
import { useNav } from '../../app/nav.tsx'
import { useEnabledModules } from '../../app/units.tsx'
import { plugins } from '../registry.ts'

// The cards other modules and plugins add to Settings (settings slots, ADR 0001 §10): each
// manifest lists its own (inbox's Google, documents' Drive, PDF passwords and Calendar; the
// plugins enablebanking's banks and ibkr's brokers), Settings shows those of the enabled modules
// and plugins in their section, by order. A card loads with the first page that shows it, in its
// own chunk; until then it takes no room.

export interface Slot {
  key: string
  def: SettingsSlotDef
}

// The section's cards of modules (then plugins), by order, then their position in the list, then
// id.
export function settingsSlots(
  modules: readonly Pick<ModuleManifest, 'id' | 'settings'>[],
  section: SettingsSlotSection,
): Slot[] {
  return modules
    .flatMap((m, i) =>
      (m.settings ?? [])
        .filter((def) => def.section === section)
        .map((def) => ({ key: `${m.id}:${def.id}`, def, at: i })),
    )
    .sort((a, b) => a.def.order - b.def.order || a.at - b.at || a.key.localeCompare(b.key))
    .map(({ key, def }) => ({ key, def }))
}

const loaded = new Map<string, ComponentType>()

function component(slot: Slot): ComponentType {
  let c = loaded.get(slot.key)
  if (!c) {
    c = lazy(slot.def.load)
    loaded.set(slot.key, c)
  }
  return c
}

// The cards of the section from the modules and plugins the server enables.
export function SettingsSlots({ section }: { section: SettingsSlotSection }) {
  const { modules } = useNav()
  const enabledPlugins = useEnabledModules(plugins)
  const slots = useMemo(
    () => settingsSlots([...modules, ...enabledPlugins], section),
    [modules, enabledPlugins, section],
  )
  return slots.map((slot) => {
    const Card = component(slot)
    return (
      <Suspense key={slot.key} fallback={null}>
        <Card />
      </Suspense>
    )
  })
}
