import { create, isMessage } from '@bufbuild/protobuf'
import type { Transport } from '@connectrpc/connect'
import { createConnectQueryKey, useQuery } from '@connectrpc/connect-query'
import type { QueryClient } from '@tanstack/react-query'
import {
  GetMeResponseSchema,
  IdentityService,
  type Me,
  type Member,
  type Person,
  Locale as ProtoLocale,
  type Relationship,
  Role,
} from '../gen/lifeholder/identity/v1/identity_pb.ts'
import { isLocale, type Locale } from '../i18n/messages.ts'
import { type MemberTone, toneAt } from '../ui/kit/Avatar.tsx'

// The caller, their household, its members and its persons (lifeholder.identity.v1.IdentityService.GetMe).
export type { Me, Member, Person, Relationship }
export { Role }

export function useMe() {
  return useQuery(IdentityService.method.getMe, {}, { staleTime: 5 * 60_000, select: (r) => r.me })
}

// Stores a Me an update answered with as the cached GetMe answer, so every reader follows at once.
export function setMe(queryClient: QueryClient, transport: Transport, me: Me | undefined): void {
  if (!me) return
  queryClient.setQueryData(
    createConnectQueryKey({
      schema: IdentityService.method.getMe,
      input: {},
      transport,
      cardinality: 'finite',
    }),
    create(GetMeResponseSchema, { me }),
  )
}

// Follows the household's time zone (Me.household.timezone) into setZone, the kit's dates'
// setHouseholdZone: what the cache already holds, then every GetMe answer it receives (a refetch,
// the profile an update answered with), before the components reading it render. Answers the
// unsubscribe, which puts the default zone back.
export function followHouseholdZone(
  queryClient: QueryClient,
  setZone: (tz: string | undefined) => void,
): () => void {
  const cache = queryClient.getQueryCache()
  const apply = (data: unknown) => {
    if (isMessage(data, GetMeResponseSchema)) setZone(data.me?.household?.timezone)
  }
  for (const q of cache.getAll()) apply(q.state.data)
  const unsubscribe = cache.subscribe((e) => {
    if (e.type === 'updated') apply(e.query.state.data)
  })
  return () => {
    unsubscribe()
    setZone(undefined)
  }
}

// The UI language a profile stores, undefined when it stores none.
export function meLocale(me: Me | undefined): Locale | undefined {
  // A locale the deprecated enum cannot name (de) comes as locale_tag only; en and ru read the
  // enum as before.
  const tag = me?.localeTag
  if (tag && tag !== 'en' && tag !== 'ru' && isLocale(tag)) return tag
  if (me?.locale === ProtoLocale.RU) return 'ru'
  if (me?.locale === ProtoLocale.EN) return 'en'
  return undefined
}

export function protoLocale(locale: Locale): ProtoLocale {
  return locale === 'ru' ? ProtoLocale.RU : ProtoLocale.EN
}

// The UpdateMe fields of a UI language switch: locale_tag, and the deprecated enum beside it for en
// and ru (a server that only reads the enum keeps working for them).
export function localeUpdate(locale: Locale): { locale?: ProtoLocale; localeTag: string } {
  if (locale === 'en' || locale === 'ru') return { locale: protoLocale(locale), localeTag: locale }
  return { localeTag: locale }
}

// Name to show for a member: the display name, else the address (a first login without a name
// in the token leaves displayName empty).
export function memberName(m: { displayName: string; email: string }): string {
  return m.displayName.trim() || m.email
}

// A member's avatar tone, by their place in the household's member list (the members' palette, toneAt:
// a for the first, b for the second, …), the same everywhere; without id the caller's.
export function memberTone(me: Me | undefined, id?: string): MemberTone {
  if (!me) return 'a'
  const i = me.household?.members.findIndex((m) => (id === undefined ? m.isMe : m.id === id)) ?? -1
  return toneAt(i)
}

// The household's members, empty until the profile loaded.
export function members(me: Me | undefined): readonly Member[] {
  return me?.household?.members ?? []
}

// The members other than the caller, in member order: whom a question, a review or a share goes to.
export function otherMembers(me: Me | undefined): readonly Member[] {
  return members(me).filter((m) => !m.isMe)
}

// The household's persons (ADR 0008 §1): every member's person first, then those without a login.
export function persons(me: Me | undefined): readonly Person[] {
  return me?.household?.persons ?? []
}

// Every relationship of the household once, with its two persons.
export function relationships(
  me: Me | undefined,
): readonly { rel: Relationship; person: Person; other: Person | undefined }[] {
  const ps = persons(me)
  return ps.flatMap((p) =>
    p.relationships.map((rel) => ({
      rel,
      person: p,
      other: ps.find((x) => x.id === rel.otherPersonId),
    })),
  )
}

// The relationships that wait for their one-time confirmation (a household of two the tax return
// already treats as a married couple, Relationship.needsConfirmation).
export function pendingRelationships(me: Me | undefined) {
  return relationships(me).filter((r) => r.rel.needsConfirmation)
}
