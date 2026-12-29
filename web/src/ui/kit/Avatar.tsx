import './Avatar.css'

// The members' palette (ADR 0008 §6): a member's tone is their place in the household's member list,
// a (accent) for the first, b (info) for the second, then c, d and e, and round again from a for a
// sixth. agent and rule are the tones of the non-human actors.
export const MEMBER_TONES = ['a', 'b', 'c', 'd', 'e'] as const
export type MemberTone = (typeof MEMBER_TONES)[number]
export type AvatarTone = MemberTone | 'agent' | 'rule'

// toneAt is the tone of the member at index i of the household's member list (a for none).
export function toneAt(i: number): MemberTone {
  const n = MEMBER_TONES.length
  return MEMBER_TONES[i < 0 ? 0 : i % n] ?? 'a'
}

// A person's (or an agent's) round initial: ds.css .avatar. Members take their tone by their place in
// the household (toneAt), so they read apart in every author chip and menu. The initial is
// decorative; the name stands next to it or in the control's label.
export function Avatar({
  name,
  tone = 'a',
  size = 'md',
}: {
  name: string
  tone?: AvatarTone
  size?: 'sm' | 'md'
}) {
  const initial = name.trim().charAt(0).toLocaleUpperCase() || '·'
  return (
    <span className="kit-avatar" data-tone={tone} data-size={size} aria-hidden="true">
      {initial}
    </span>
  )
}
