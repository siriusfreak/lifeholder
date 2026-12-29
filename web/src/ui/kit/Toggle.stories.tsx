import type { Meta, StoryObj } from '@storybook/react-vite'
import { expect } from 'storybook/test'
import { inCompact, inDark } from './showcase/modes.ts'
import { Showcase, Variant } from './showcase/Showcase.tsx'
import { Checkbox, Switch } from './Toggle.tsx'

const meta = {
  title: 'Kit/Checkbox and Switch',
  component: Checkbox,
  args: { children: 'Только непрочитанные' },
} satisfies Meta<typeof Checkbox>

export default meta
type Story = StoryObj<typeof meta>

export const Playground: Story = {
  play: async ({ canvas, userEvent }) => {
    const box = canvas.getByRole('checkbox', { name: 'Только непрочитанные' })
    await userEvent.click(box)
    await expect(box).toBeChecked()
  },
}

export const Variants: Story = {
  render: () => (
    <Showcase>
      <Variant title="Checkbox">
        <Checkbox>Не выбран</Checkbox>
        <Checkbox defaultSelected>Выбран</Checkbox>
        <Checkbox isIndeterminate>Выбрать все</Checkbox>
        <Checkbox isDisabled>Недоступен</Checkbox>
        <Checkbox isInvalid>С ошибкой</Checkbox>
        <Checkbox aria-label="Выбрать строку" />
      </Variant>
      <Variant title="Switch" layout="stack">
        <Switch
          defaultSelected
          description="Суммы скрыты на всех страницах, пока не включите снова."
        >
          Скрывать суммы
        </Switch>
        <Switch>Уведомлять о новых письмах</Switch>
        <Switch isDisabled>Недоступно</Switch>
      </Variant>
    </Showcase>
  ),
}

export const VariantsDark = inDark(Variants)
export const VariantsCompact = inCompact(Variants)

// Space toggles a switch from the keyboard.
export const SwitchKeyboard: Story = {
  render: () => <Switch>Скрывать суммы</Switch>,
  play: async ({ canvas, userEvent }) => {
    await userEvent.tab()
    await userEvent.keyboard(' ')
    await expect(canvas.getByRole('switch', { name: 'Скрывать суммы' })).toBeChecked()
  },
}
