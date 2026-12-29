import type { Meta, StoryObj } from '@storybook/react-vite'
import { expect, fn, waitFor, within } from 'storybook/test'
import { Icon } from '../icons.tsx'
import { MenuButton, MenuItem, MenuSection, MenuSeparator } from './Menu.tsx'
import { inCompact, inDark } from './showcase/modes.ts'
import { Showcase, Variant } from './showcase/Showcase.tsx'

const meta = {
  title: 'Kit/Menu',
  component: MenuButton,
  args: { label: 'Действия', onAction: fn(), children: null },
  parameters: { layout: 'padded' },
  render: (args) => (
    <Showcase>
      <Variant title="Кнопка с текстом и иконкой">
        <MenuButton {...args}>
          <MenuSection title="Запись">
            <MenuItem id="edit" icon={<Icon name="doc" size={16} />} shortcut="E">
              Изменить
            </MenuItem>
            <MenuItem id="split" icon={<Icon name="split" size={16} />} hint="На две категории">
              Разделить
            </MenuItem>
            <MenuItem id="share" isDisabled hint="Только для общих записей">
              Поделиться
            </MenuItem>
          </MenuSection>
          <MenuSeparator />
          <MenuItem id="delete" tone="danger" icon={<Icon name="trash" size={16} />}>
            Удалить
          </MenuItem>
        </MenuButton>
        <MenuButton label="Ещё у строки" iconOnly size="sm">
          <MenuItem id="open">Открыть</MenuItem>
          <MenuItem id="copy">Скопировать ссылку</MenuItem>
        </MenuButton>
        <MenuButton label="Вид" buttonText="Плотно" variant="ghost" size="sm">
          <MenuItem id="x">Удобно</MenuItem>
          <MenuItem id="y">Плотно</MenuItem>
        </MenuButton>
      </Variant>
    </Showcase>
  ),
} satisfies Meta<typeof MenuButton>

export default meta
type Story = StoryObj<typeof meta>

// Enter opens the menu with focus on the first item; ↓ moves, Enter picks and closes it.
export const Open: Story = {
  play: async ({ args, canvas, canvasElement, userEvent }) => {
    const body = within(canvasElement.ownerDocument.body)
    const trigger = canvas.getByRole('button', { name: 'Действия' })
    trigger.focus()
    await userEvent.keyboard('{Enter}')
    const menu = await body.findByRole('menu')
    await waitFor(() =>
      expect(within(menu).getByRole('menuitem', { name: /Изменить/ })).toHaveFocus(),
    )
    await userEvent.keyboard('{ArrowDown}{Enter}')
    await expect(args.onAction).toHaveBeenCalledWith('split', undefined)
    await waitFor(() => expect(trigger).toHaveFocus())
    await userEvent.click(trigger)
    await body.findByRole('menu')
  },
}

export const OpenDark = inDark(Open)
export const OpenCompact = inCompact(Open)

// A bar short of room sets --kit-menu-text: none: the trigger keeps its icon and its name, and
// still opens the menu (the shell header's «Добавить» beside a docked panel).
export const IconWhenShortOfRoom: Story = {
  render: (args) => (
    <div style={{ ['--kit-menu-text' as string]: 'none' }}>
      <MenuButton
        {...args}
        label="Быстро добавить"
        buttonText="Добавить"
        variant="pri"
        size="sm"
        icon={<Icon name="plus" size={16} />}
      >
        <MenuItem id="receipt">Чек</MenuItem>
        <MenuItem id="cash">Наличные</MenuItem>
      </MenuButton>
    </div>
  ),
  play: async ({ canvas, canvasElement, userEvent }) => {
    const trigger = canvas.getByRole('button', { name: 'Быстро добавить' })
    await expect(within(trigger).getByText('Добавить')).not.toBeVisible()
    await expect(trigger.getBoundingClientRect().width).toBeLessThanOrEqual(
      trigger.getBoundingClientRect().height + 8,
    )
    await userEvent.click(trigger)
    const menu = await within(canvasElement.ownerDocument.body).findByRole('menu')
    await expect(within(menu).getByRole('menuitem', { name: 'Чек' })).toBeInTheDocument()
  },
}
