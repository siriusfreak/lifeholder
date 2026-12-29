import { Link } from 'react-router'
import { logoutHref, useAuthConfig } from '../api/authConfig.ts'
import { useLocale, useT } from '../i18n/I18nProvider.tsx'
import { LOCALES, type Locale } from '../i18n/messages.ts'
import { shellMessages } from '../i18n/shell.ts'
import { Icon } from '../ui/icons.tsx'
import { Avatar } from '../ui/kit/Avatar.tsx'
import { IconButton } from '../ui/kit/Button.tsx'
import { Popover, PopoverTrigger } from '../ui/kit/Popover.tsx'
import { SegmentedControl } from '../ui/kit/SegmentedControl.tsx'
import { type Density, useDensity } from './density.tsx'
import { links } from './links.ts'
import { type Me, memberName, memberTone, useMe } from './me.ts'
import s from './Shell.module.css'
import { PrivacySwitch, ScopeControl } from './ShellControls.tsx'
import { type ThemePref, useTheme } from './theme.tsx'

// The profile menu (shell/shell-home.html, artboard 2): who is signed in and the household, the
// theme, language and density (they live only here, PLAN §2.2), connections, «Система» and sign
// out. On a phone it also holds whose data and the privacy mask, which have no room in the
// one-row header there.
export function ProfileMenu() {
  const t = useT(shellMessages)
  const me = useMe()
  const name = me.data ? memberName(me.data) : me.isPending ? t('user.loading') : t('user.unknown')
  return (
    <PopoverTrigger>
      <IconButton
        label={t('profile.label', { name })}
        icon={<Avatar name={me.data ? name : '·'} tone={memberTone(me.data)} />}
      />
      <Popover label={t('profile.label', { name })} placement="bottom end">
        {(close) => <ProfilePanel name={name} me={me.data} onClose={close} />}
      </Popover>
    </PopoverTrigger>
  )
}

function ProfilePanel({
  name,
  me,
  onClose,
}: {
  name: string
  me: Me | undefined
  onClose: () => void
}) {
  const t = useT(shellMessages)
  const { locale, setLocale } = useLocale()
  const theme = useTheme()
  const density = useDensity()
  const names = me?.household?.members.map((m) => memberName(m)).join(', ')
  const logout = logoutHref(useAuthConfig())
  return (
    <div className={s.profile} data-testid="profile-menu">
      <div className={s.profileHead}>
        <Avatar name={name} tone={memberTone(me)} />
        <div className={s.grow}>
          <div className={s.profileName} data-testid="user-name">
            {name}
          </div>
          {names && <div className={s.profileSub}>{t('profile.household', { names })}</div>}
        </div>
      </div>
      <div className={s.mobileOnly}>
        <div className={s.profileGroup}>
          <ScopeControl block />
          <PrivacySwitch />
        </div>
      </div>
      <div className={s.profileGroup}>
        <div className={s.profileLabel}>{t('profile.theme')}</div>
        <SegmentedControl<ThemePref>
          label={t('profile.theme')}
          size="sm"
          block
          value={theme.pref}
          onChange={theme.setPref}
          options={[
            { value: 'light', label: t('theme.light'), icon: <Icon name="sun" size={14} /> },
            { value: 'dark', label: t('theme.dark'), icon: <Icon name="moon" size={14} /> },
            { value: 'system', label: t('theme.system') },
          ]}
        />
        <div className={s.profileLabel}>{t('profile.language')}</div>
        <SegmentedControl<Locale>
          label={t('profile.language')}
          size="sm"
          block
          value={locale}
          onChange={setLocale}
          options={LOCALES.map((l) => ({ value: l, label: t(`lang.${l}`) }))}
        />
        <div className={s.profileLabel}>{t('profile.density')}</div>
        <SegmentedControl<Density>
          label={t('profile.density')}
          size="sm"
          block
          value={density.density}
          onChange={density.setDensity}
          options={[
            { value: 'comfortable', label: t('density.comfortable') },
            { value: 'compact', label: t('density.compact') },
          ]}
        />
      </div>
      <ul className={s.profileLinks}>
        <li>
          {/* «Система → Агенты», whose first tab is «Подключения» (the MCP tokens and clients). */}
          <Link
            className={s.profileLink}
            to={links.hub('system', { tab: 'agents' })}
            onClick={onClose}
            data-testid="profile-connections"
          >
            <Icon name="link" size={16} />
            {t('profile.connections')}
          </Link>
        </li>
        <li>
          <Link className={s.profileLink} to={links.hub('system')} onClick={onClose}>
            <Icon name="gear" size={16} />
            {t('profile.system')}
          </Link>
        </li>
        {logout && (
          <li>
            {/* Behind a proxy its logout path clears the OIDC cookies; with the app's own login
                /auth/logout ends the session (and the provider's); dev mode has none. */}
            <a className={s.profileLink} href={logout}>
              <Icon name="logout" size={16} />
              {t('user.logout')}
            </a>
          </li>
        )}
      </ul>
    </div>
  )
}
