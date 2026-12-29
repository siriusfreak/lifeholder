import type { Meta, StoryObj } from '@storybook/react-vite'
import { expect } from 'storybook/test'
import { Icon } from '../icons.tsx'
import { inCompact, inDark } from './showcase/modes.ts'
import { Showcase, Variant } from './showcase/Showcase.tsx'
import { TextField } from './TextField.tsx'

const meta = {
  title: 'Kit/TextField',
  component: TextField,
  args: { label: 'Название', placeholder: 'Например, REWE → Продукты' },
} satisfies Meta<typeof TextField>

export default meta
type Story = StoryObj<typeof meta>

export const Playground: Story = {
  play: async ({ canvas, userEvent }) => {
    const input = canvas.getByRole('textbox', { name: 'Название' })
    await userEvent.type(input, 'Аренда')
    await expect(input).toHaveValue('Аренда')
  },
}

export const Variants: Story = {
  render: () => (
    <Showcase>
      <Variant title="Поля" layout="grid">
        <TextField label="Название" defaultValue="Netflix" />
        <TextField label="Заметка" optional description="Видна только вам." />
        <TextField
          label="IBAN"
          mono
          defaultValue="DE89 3704 0044 0532 0130"
          errorMessage="В IBAN не хватает двух цифр"
        />
        <TextField label="Недоступно" isDisabled defaultValue="Только чтение" />
      </Variant>
      <Variant title="С иконкой и единицей" layout="grid">
        <TextField
          aria-label="Поиск"
          placeholder="Поиск по транзакциям"
          start={<Icon name="search" size={16} />}
        />
        <TextField label="Площадь" defaultValue="14,5" end="м²" />
      </Variant>
      <Variant title="Многострочное" layout="grid">
        <TextField label="Комментарий" multiline rows={3} defaultValue="Оплачено наличными." />
      </Variant>
    </Showcase>
  ),
}

export const VariantsDark = inDark(Variants)
export const VariantsCompact = inCompact(Variants)
