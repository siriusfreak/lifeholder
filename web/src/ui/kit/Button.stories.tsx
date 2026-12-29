import type { Meta, StoryObj } from '@storybook/react-vite'
import { expect, fn } from 'storybook/test'
import { Icon } from '../icons.tsx'
import { Button, ButtonLink, IconButton, IconToggle } from './Button.tsx'
import { inCompact, inDark } from './showcase/modes.ts'
import { Showcase, Variant } from './showcase/Showcase.tsx'

const meta = {
  title: 'Kit/Button',
  component: Button,
  args: { children: 'Сохранить', variant: 'default', size: 'md', onPress: fn() },
  argTypes: {
    variant: {
      control: 'inline-radio',
      options: ['default', 'pri', 'ghost', 'danger', 'danger-soft', 'link'],
    },
    size: { control: 'inline-radio', options: ['sm', 'md'] },
  },
} satisfies Meta<typeof Button>

export default meta
type Story = StoryObj<typeof meta>

export const Playground: Story = {
  play: async ({ args, canvas, userEvent }) => {
    const button = canvas.getByRole('button', { name: 'Сохранить' })
    await userEvent.click(button)
    await userEvent.keyboard('{Enter}')
    await expect(args.onPress).toHaveBeenCalledTimes(2)
  },
}

export const Variants: Story = {
  render: () => (
    <Showcase>
      <Variant title="Варианты">
        <Button variant="pri">Утвердить</Button>
        <Button>Изменить</Button>
        <Button variant="ghost">Отмена</Button>
        <Button variant="danger-soft">Удалить</Button>
        <Button variant="danger">Удалить навсегда</Button>
        <Button variant="link">Подробнее</Button>
      </Variant>
      <Variant title="Маленькие">
        <Button variant="pri" size="sm">
          Утвердить
        </Button>
        <Button size="sm">Изменить</Button>
        <Button variant="ghost" size="sm">
          Отмена
        </Button>
        <Button variant="danger-soft" size="sm">
          Удалить
        </Button>
      </Variant>
      <Variant title="С иконкой">
        <Button variant="pri" icon={<Icon name="plus" size={16} />}>
          Добавить
        </Button>
        <Button icon={<Icon name="upload" size={16} />}>Загрузить</Button>
        <Button variant="ghost" size="sm" icon={<Icon name="refresh" size={16} />}>
          Повторить
        </Button>
      </Variant>
      <Variant title="Состояния">
        <Button isDisabled>Недоступно</Button>
        <Button variant="pri" isDisabled>
          Утвердить
        </Button>
        <Button variant="pri" isPending>
          Сохраняю
        </Button>
      </Variant>
      <Variant title="Ссылка-кнопка">
        <ButtonLink href="/money">Все транзакции</ButtonLink>
        <ButtonLink href="/money" variant="ghost" size="sm">
          Открыть
        </ButtonLink>
      </Variant>
      <Variant title="Во всю ширину" layout="stack">
        <Button variant="pri" block>
          Утвердить и применить
        </Button>
      </Variant>
      <Variant title="Иконки">
        <IconButton label="Ещё" icon={<Icon name="more" size={16} />} />
        <IconButton label="Поиск" icon={<Icon name="search" size={16} />} variant="filled" />
        <IconButton label="Добавить" icon={<Icon name="plus" size={16} />} variant="pri" />
        <IconButton label="Закрыть" icon={<Icon name="x" size={16} />} size="sm" />
        <IconToggle label="Скрыть суммы" icon={<Icon name="eyeOff" size={16} />} />
        <IconToggle label="Закрепить" icon={<Icon name="star" size={16} />} defaultSelected />
      </Variant>
    </Showcase>
  ),
}

export const VariantsDark = inDark(Variants)
export const VariantsCompact = inCompact(Variants)

export const Toggle: Story = {
  render: () => <IconToggle label="Скрыть суммы" icon={<Icon name="eyeOff" size={16} />} />,
  play: async ({ canvas, userEvent }) => {
    const toggle = canvas.getByRole('button', { name: 'Скрыть суммы' })
    await expect(toggle).toHaveAttribute('aria-pressed', 'false')
    await userEvent.click(toggle)
    await expect(toggle).toHaveAttribute('aria-pressed', 'true')
  },
}
