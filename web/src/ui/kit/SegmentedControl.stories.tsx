import type { Meta, StoryObj } from '@storybook/react-vite'
import { useState } from 'react'
import { expect, fn } from 'storybook/test'
import { Icon } from '../icons.tsx'
import { SegmentedControl } from './SegmentedControl.tsx'
import { inCompact, inDark } from './showcase/modes.ts'
import { Showcase, Variant } from './showcase/Showcase.tsx'

type Whose = 'mine' | 'shared' | 'all'

const meta = {
  title: 'Kit/SegmentedControl',
  component: SegmentedControl<Whose>,
  args: {
    label: 'Чьи',
    value: 'shared',
    onChange: fn(),
    size: 'md',
    options: [
      { value: 'mine', label: 'Мои' },
      { value: 'shared', label: 'Общие', count: 12 },
      { value: 'all', label: 'Все' },
    ],
  },
  render: function Render(args) {
    const [value, setValue] = useState(args.value)
    return (
      <SegmentedControl
        {...args}
        value={value}
        onChange={(v) => {
          setValue(v)
          args.onChange(v)
        }}
      />
    )
  },
} satisfies Meta<typeof SegmentedControl<Whose>>

export default meta
type Story = StoryObj<typeof meta>

// A radio group: ←/→ move and select.
export const Playground: Story = {
  play: async ({ args, canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole('radio', { name: /Общие/ }))
    await userEvent.keyboard('{ArrowRight}')
    await expect(canvas.getByRole('radio', { name: 'Все' })).toBeChecked()
    await expect(args.onChange).toHaveBeenLastCalledWith('all')
  },
}

export const Variants: Story = {
  render: (args) => (
    <Showcase>
      <Variant title="Обычный и маленький">
        <SegmentedControl {...args} />
        <SegmentedControl {...args} size="sm" />
      </Variant>
      <Variant title="Иконки и недоступный сегмент">
        <SegmentedControl
          label="Вид"
          value="list"
          onChange={fn()}
          options={[
            {
              value: 'list',
              label: '',
              'aria-label': 'Список',
              icon: <Icon name="bars" size={16} />,
            },
            {
              value: 'grid',
              label: '',
              'aria-label': 'Плитка',
              icon: <Icon name="grid" size={16} />,
            },
            { value: 'chart', label: 'График', isDisabled: true },
          ]}
        />
        <SegmentedControl {...args} isDisabled />
      </Variant>
      <Variant title="Во всю ширину" layout="stack">
        <SegmentedControl {...args} block />
      </Variant>
    </Showcase>
  ),
}

export const VariantsDark = inDark(Variants)
export const VariantsCompact = inCompact(Variants)
