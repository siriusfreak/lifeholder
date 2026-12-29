import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { MeSchema } from '../../gen/lifeholder/identity/v1/identity_pb.ts'
import { householdMembers } from './members.ts'

// A household of three: the tasks page tones its members by their place, as every page does (the
// members' palette, ADR 0008 §6), so the third member is not drawn as the first.
describe('householdMembers', () => {
  it('tones members by their place in the household', () => {
    const ids = ['m1', 'm2', 'm3']
    const me = create(MeSchema, {
      id: 'm1',
      household: {
        members: ids.map((id, i) => ({ id, displayName: `Member ${i + 1}`, isMe: i === 0 })),
      },
    })
    const hm = householdMembers(me)
    expect([...ids, 'stranger', undefined].map((id) => hm.tone(id))).toEqual([
      'a',
      'b',
      'c',
      'a',
      'a',
    ])
    expect(hm.others.map((m) => m.id)).toEqual(['m2', 'm3'])
  })
})
