import type { Meta, StoryObj } from '@storybook/react-vite'
import { useState } from 'react'
import { expect, fn, waitFor, within } from 'storybook/test'
import { Icon } from '../icons.tsx'
import { Button } from './Button.tsx'
import { Chip, RiskChip } from './Chip.tsx'
import { CommandPalette, type PaletteSection } from './CommandPalette.tsx'
import { Kbd, KbdHints } from './Kbd.tsx'
import { inCompact, inDark } from './showcase/modes.ts'

// Design mock-up «palette», artboard 1: records, commands and «Спросить агента» (Ask the agent).
const sections: PaletteSection[] = [
  {
    id: 'records',
    title: 'Записи',
    items: [
      {
        id: 'sub',
        icon: <Icon name="repeat" size={16} />,
        title: (
          <>
            <mark>Netfl</mark>ix Standard
          </>
        ),
        subtitle: 'Подписка · общая · след. 3 дек.',
        end: (
          <>
            <Chip tone="info">новая цена ждёт решения</Chip>
            <span>13,99 € / мес.</span>
          </>
        ),
      },
      {
        id: 'mail',
        tone: 'private',
        icon: <Icon name="mail" size={16} />,
        title: 'Письмо: новая цена Netflix с января',
        subtitle: 'Почта Анны · видно только вам',
        end: <Chip tone="private">Приватно</Chip>,
      },
      {
        id: 'plan',
        tone: 'agent',
        icon: <Icon name="spark" size={16} />,
        title: 'Решение: Netflix — новая цена в общей подписке',
        subtitle: 'Ждёт вас · Claude',
        end: <RiskChip risk="C2" compact />,
      },
    ],
  },
  {
    id: 'commands',
    title: 'Команды',
    items: [
      {
        id: 'go',
        icon: <Icon name="arrowRight" size={16} />,
        title: 'Перейти: Обязательства → Подписки',
        end: <Kbd keys={['G', 'S']} />,
      },
    ],
  },
  {
    id: 'ask',
    title: 'Спросить агента',
    items: [
      {
        id: 'ask',
        ask: true,
        tone: 'agent',
        icon: <Icon name="spark" size={16} />,
        title: '«netfl» — спросить Помощника',
        subtitle: 'с контекстом: Деньги → Транзакции, общие',
        end: <Kbd keys="⌘↵" />,
      },
    ],
  },
]

function Demo({ onAction }: { onAction: (id: string, alt: boolean) => void }) {
  const [open, setOpen] = useState(false)
  const [value, setValue] = useState('netfl')
  return (
    <>
      <Button onPress={() => setOpen(true)}>Поиск ⌘K</Button>
      <CommandPalette
        label="Командная палитра"
        isOpen={open}
        onOpenChange={setOpen}
        value={value}
        onValueChange={setValue}
        inputLabel="Поиск"
        placeholder="Найти запись, команду или спросить агента"
        sections={sections}
        onAction={(item, { alt }) => {
          onAction(item.id, alt)
          setOpen(false)
        }}
        footer={
          <KbdHints
            items={[
              { keys: ['↑', '↓'], text: 'выбрать' },
              { keys: '↵', text: 'открыть' },
              { keys: '⌘↵', text: 'спросить агента' },
              { keys: 'Esc', text: 'закрыть' },
            ]}
          />
        }
      />
    </>
  )
}

const meta = {
  title: 'Kit/CommandPalette',
  component: Demo,
  args: { onAction: fn() },
} satisfies Meta<typeof Demo>

export default meta
type Story = StoryObj<typeof meta>

// The field keeps the focus; ↓ moves the active option, Enter runs it, Esc closes and focus
// returns to the button.
export const Keyboard: Story = {
  play: async ({ args, canvas, canvasElement, userEvent }) => {
    const body = within(canvasElement.ownerDocument.body)
    const trigger = canvas.getByRole('button', { name: 'Поиск ⌘K' })
    await userEvent.click(trigger)
    const dialog = await body.findByRole('dialog', { name: 'Командная палитра' })
    const input = within(dialog).getByRole('combobox', { name: 'Поиск' })
    await expect(input).toHaveFocus()
    await userEvent.keyboard('{ArrowDown}{ArrowDown}{Enter}')
    await expect(args.onAction).toHaveBeenCalledWith('plan', false)
    await userEvent.click(trigger)
    await body.findByRole('dialog')
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(trigger).toHaveFocus())
  },
}

export const KeyboardDark = inDark(Keyboard)
export const KeyboardCompact = inCompact(Keyboard)
