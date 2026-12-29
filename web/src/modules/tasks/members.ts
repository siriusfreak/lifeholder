import { type Me, type Member, memberName, useMe } from '../../app/me.ts'
import { type AvatarTone, toneAt } from '../../ui/kit/Avatar.tsx'
import { Assignee, type Task } from './queries.ts'

// The household's members as the tasks page names them (ADR 0008 §4, §6): a household chore names
// its member by id (Task.assigneeMemberId, a round robin's rotationMemberIds), so the page shows
// who it is by name, in a tone by the member's place in the household (the members' palette,
// toneAt), and offers every member in its pickers.
export interface HouseholdMembers {
  // Every member, in GetMe's order (the owner first).
  all: readonly Member[]
  // The members other than the caller, in the same order.
  others: readonly Member[]
  // The caller's id ('' until the profile loaded).
  meId: string
  // A member's name by id: the display name, else the address; undefined for an unknown id.
  name(id: string | undefined): string | undefined
  // A member's avatar tone by id (a for an unknown one).
  tone(id: string | undefined): AvatarTone
  // The member a shared task is assigned to: its assigneeMemberId, or from a server that sends
  // none the caller or the only other member; undefined when not assigned or not known.
  assigneeOf(task: Pick<Task, 'assignee' | 'assigneeMemberId'>): string | undefined
}

export function householdMembers(me: Me | undefined): HouseholdMembers {
  const all = me?.household?.members ?? []
  const index = new Map(all.map((m, i) => [m.id, i]))
  const others = all.filter((m) => !m.isMe)
  const meId = all.find((m) => m.isMe)?.id ?? me?.id ?? ''
  return {
    all,
    others,
    meId,
    assigneeOf: (task) => {
      if (task.assignee === undefined || task.assignee === Assignee.UNSPECIFIED) return undefined
      if (task.assigneeMemberId) return task.assigneeMemberId
      if (task.assignee === Assignee.ME) return meId || undefined
      return others.length === 1 ? others[0]?.id : undefined
    },
    name: (id) => {
      const i = id === undefined ? undefined : index.get(id)
      const m = i === undefined ? undefined : all[i]
      return m ? memberName(m) : undefined
    },
    tone: (id) => toneAt(id === undefined ? 0 : (index.get(id) ?? 0)),
  }
}

// useHouseholdMembers is householdMembers of the signed-in profile.
export function useHouseholdMembers(): HouseholdMembers {
  return householdMembers(useMe().data)
}
