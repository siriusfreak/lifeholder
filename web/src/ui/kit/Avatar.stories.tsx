import type { Meta, StoryObj } from '@storybook/react-vite'
import { Avatar } from './Avatar.tsx'
import { Kbd, KbdHints } from './Kbd.tsx'
import { inDark } from './showcase/modes.ts'
import { Showcase, Variant } from './showcase/Showcase.tsx'

const meta = {
  title: 'Kit/Avatar & Kbd',
  component: Avatar,
  args: { name: 'Анна', tone: 'a', size: 'md' },
  argTypes: {
    tone: { control: 'select', options: ['a', 'b', 'agent', 'rule'] },
    size: { control: 'select', options: ['sm', 'md'] },
  },
} satisfies Meta<typeof Avatar>

export default meta
type Story = StoryObj<typeof meta>

export const Playground: Story = {}

// The two members read apart (a accent, b info), an agent and a rule have their own tone; the
// key caps of the header, the menus and the palette footer.
export const All: Story = {
  render: () => (
    <Showcase>
      <Variant title="Avatar">
        <Avatar name="Анна" />
        <Avatar name="Борис" tone="b" />
        <Avatar name="Claude" tone="agent" />
        <Avatar name="Правило" tone="rule" />
        <Avatar name="Анна" size="sm" />
      </Variant>
      <Variant title="Kbd">
        <Kbd keys="⌘K" />
        <Kbd keys={['G', 'M']} />
        <Kbd keys="Esc" label="Escape" />
      </Variant>
      <Variant title="KbdHints" layout="stack">
        <KbdHints
          items={[
            { keys: ['↑', '↓'], text: 'выбрать' },
            { keys: '↵', text: 'открыть' },
            { keys: '⌘↵', text: 'спросить агента' },
          ]}
        />
      </Variant>
    </Showcase>
  ),
}

export const AllDark = inDark(All)
