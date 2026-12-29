import { useLocation } from 'react-router'
import { useT } from '../i18n/I18nProvider.tsx'
import { shellMessages } from '../i18n/shell.ts'
import { Icon } from '../ui/icons.tsx'
import { MenuButton, MenuItem, MenuSeparator } from '../ui/kit/Menu.tsx'
import { useAssistant } from './assistant.tsx'
import { QUICK_ADD, quickAddHref } from './quickAdd.ts'

// The header's «＋ Добавить» menu (desktop); loaded beside the first page, not in the main bundle.
export function QuickAddMenu() {
  const t = useT(shellMessages)
  const assistant = useAssistant()
  const { pathname, search } = useLocation()
  return (
    <MenuButton
      label={t('add.label')}
      buttonText={t('header.add')}
      variant="pri"
      size="sm"
      icon={<Icon name="plus" size={16} />}
      onAction={(key) => {
        if (key === 'agent') assistant.ask()
      }}
    >
      {QUICK_ADD.map((a) => (
        <MenuItem
          key={a.id}
          id={a.id}
          href={quickAddHref(a, pathname, search)}
          icon={<Icon name={a.icon} size={16} />}
        >
          {t(`add.${a.id}`)}
        </MenuItem>
      ))}
      <MenuSeparator />
      <MenuItem id="agent" icon={<Icon name="spark" size={16} />} shortcut="⌘J">
        {t('add.agent')}
      </MenuItem>
    </MenuButton>
  )
}
