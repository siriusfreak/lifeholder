import { Icon } from '../ui/icons.tsx'
import { ButtonLink } from '../ui/kit/Button.tsx'
import { MenuButton, MenuItem } from '../ui/kit/Menu.tsx'
import s from './Shell.module.css'

// A hub's «Настроить» (PLAN §2.2: rules and saved views leave the tabs): its configuration pages.
export function ConfigureMenu({
  label,
  items,
}: {
  label: string
  items: readonly { id: string; label: string; href: string }[]
}) {
  return (
    <MenuButton label={label} variant="ghost" size="sm" icon={<Icon name="sliders" size={16} />}>
      {items.map((it) => (
        <MenuItem key={it.id} id={it.id} href={it.href}>
          {it.label}
        </MenuItem>
      ))}
    </MenuButton>
  )
}

// The «Настроить» of a hub whose module draws it as a drawer (Деньги): a link to ?configure=.
// On a phone only its icon shows (mobile/mobile-money.html), so the tabs keep the width.
export function ConfigureLink({ label, href }: { label: string; href: string }) {
  return (
    <ButtonLink
      variant="ghost"
      size="sm"
      icon={<Icon name="sliders" size={16} />}
      href={href}
      data-testid="hub-configure"
    >
      <span className={s.configureLabel}>{label}</span>
    </ButtonLink>
  )
}
