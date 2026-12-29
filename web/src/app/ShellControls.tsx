import { useT } from '../i18n/I18nProvider.tsx'
import { shellMessages } from '../i18n/shell.ts'
import { Icon } from '../ui/icons.tsx'
import { IconToggle } from '../ui/kit/Button.tsx'
import { Chip } from '../ui/kit/Chip.tsx'
import { SegmentedControl } from '../ui/kit/SegmentedControl.tsx'
import { Switch } from '../ui/kit/Toggle.tsx'
import { calmMessages } from './calmMessages.ts'
import { useNav } from './nav.tsx'
import { usePrivacy } from './privacy.tsx'
import { SCOPES, type Scope, useScope } from './scope.tsx'

// What the header says about whose data the page shows.
export function ScopeControl({ block }: { block?: boolean }) {
  const t = useT(shellMessages)
  const nav = useNav()
  const { scope, setScope } = useScope()
  if (nav.scopeMode === 'private')
    return (
      <span data-testid="scope-private">
        <Chip tone="private" icon={<Icon name="lock" size={12} />} title={t('scope.privateHint')}>
          {t('scope.private')}
        </Chip>
      </span>
    )
  if (nav.scopeMode !== 'scoped') return null
  return (
    <span data-testid="scope-switcher">
      <SegmentedControl<Scope>
        label={t('scope.label')}
        size={block ? 'md' : 'sm'}
        block={block ?? false}
        value={scope}
        onChange={setScope}
        options={SCOPES.map((v) => ({ value: v, label: t(`scope.${v}`) }))}
      />
    </span>
  )
}

export function PrivacyButton() {
  const privacy = usePrivacy()
  const t = useT(calmMessages)
  const label = privacy.on ? t('privacy.show') : t('privacy.hide')
  return (
    <IconToggle
      label={`${label} (${t('privacy.shortcut')})`}
      icon={<Icon name={privacy.on ? 'eyeOff' : 'eye'} />}
      isSelected={privacy.on}
      onChange={privacy.set}
    />
  )
}

// The privacy mask as a switch (the phone's profile menu and «Ещё» sheet, mobile/mobile-home.html).
export function PrivacySwitch() {
  const privacy = usePrivacy()
  const t = useT(calmMessages)
  return (
    <Switch isSelected={privacy.on} onChange={privacy.set} description={t('prefs.privacyHint')}>
      {t('privacy.hide')}
    </Switch>
  )
}
