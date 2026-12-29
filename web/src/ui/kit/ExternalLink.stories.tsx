import type { Meta, StoryObj } from '@storybook/react-vite'
import { ExternalLink } from './ExternalLink.tsx'
import { Showcase, Variant } from './showcase/Showcase.tsx'

const meta = {
  title: 'Kit/ExternalLink',
  component: ExternalLink,
  args: {
    href: 'https://www.stadtwerke-berlin.de/tarife',
    children: 'сайте',
    open: () => {},
  },
} satisfies Meta<typeof ExternalLink>

export default meta
type Story = StoryObj<typeof meta>

export const Playground: Story = {}

export const InAnAnswer: Story = {
  render: (args) => (
    <Showcase>
      <Variant title="В ответе Помощника">
        <p>
          Тариф сверял на <ExternalLink {...args} /> — откроется после подтверждения.
        </p>
      </Variant>
      <Variant title="Не http(s): только текст (mailto)">
        <p>
          <ExternalLink href="mailto:post@example.org">ссылка</ExternalLink>
        </p>
      </Variant>
    </Showcase>
  ),
}
