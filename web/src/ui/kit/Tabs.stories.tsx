import type { Meta, StoryObj } from '@storybook/react-vite'
import { useState } from 'react'
import { expect, fn } from 'storybook/test'
import { Button } from './Button.tsx'
import { SectionTabs } from './SectionTabs.tsx'
import { inCompact, inDark } from './showcase/modes.ts'
import { Showcase, Variant } from './showcase/Showcase.tsx'
import { TabPanel, Tabs, type TabsProps } from './Tabs.tsx'

type View = 'overview' | 'history' | 'docs' | 'archive'

const ITEMS: TabsProps<View>['items'] = [
  { id: 'overview', label: 'Обзор' },
  { id: 'history', label: 'История', count: 12 },
  { id: 'docs', label: 'Документы', count: 2, attn: true },
  { id: 'archive', label: 'Архив', isDisabled: true },
]

function Controlled(props: Omit<TabsProps<View>, 'children'>) {
  const [key, setKey] = useState(props.selectedKey)
  return (
    <Tabs
      {...props}
      selectedKey={key}
      onSelectionChange={(k) => {
        setKey(k)
        props.onSelectionChange(k)
      }}
    >
      <TabPanel id="overview">Сводка по подписке.</TabPanel>
      <TabPanel id="history">Двенадцать списаний.</TabPanel>
      <TabPanel id="docs">Два документа ждут разбора.</TabPanel>
      <TabPanel id="archive">Архив.</TabPanel>
    </Tabs>
  )
}

const meta = {
  title: 'Kit/Tabs',
  component: Tabs<View>,
  args: {
    label: 'Разделы подписки',
    items: ITEMS,
    selectedKey: 'overview',
    onSelectionChange: fn(),
    size: 'md',
    children: null,
  },
  render: (args) => <Controlled {...args} />,
} satisfies Meta<typeof Tabs<View>>

export default meta
type Story = StoryObj<typeof meta>

// ←/→ move between tabs and select them; a disabled tab is skipped.
export const Keyboard: Story = {
  play: async ({ args, canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole('tab', { name: 'Обзор' }))
    await userEvent.keyboard('{ArrowRight}')
    await expect(canvas.getByRole('tab', { name: /История/ })).toHaveAttribute(
      'aria-selected',
      'true',
    )
    await expect(canvas.getByRole('tabpanel')).toHaveTextContent('Двенадцать списаний.')
    await expect(args.onSelectionChange).toHaveBeenLastCalledWith('history')
  },
}

export const Variants: Story = {
  render: (args) => (
    <Showcase>
      <Variant title="Tabs" layout="stack">
        <Controlled {...args} end={<Button size="sm">Настроить</Button>} />
        <Controlled {...args} size="sm" label="Разделы, маленькие" />
      </Variant>
      <Variant title="SectionTabs (маршруты)" layout="stack">
        <SectionTabs
          label="Деньги"
          items={[
            { id: 'home', label: 'Обзор', to: '/', end: true },
            { id: 'tx', label: 'Транзакции', to: '/money/transactions', count: 14, attn: true },
            { id: 'budget', label: 'Бюджет', to: '/money/budget' },
            { id: 'rules', label: 'Правила', to: '/money/rules', count: 31 },
          ]}
        />
      </Variant>
    </Showcase>
  ),
}

export const VariantsDark = inDark(Variants)
export const VariantsCompact = inCompact(Variants)
