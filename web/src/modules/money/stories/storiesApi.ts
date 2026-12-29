import { useMemo } from 'react'
import type { components } from '../../../api/gen/finance.ts'
import { enumOf } from '../../../api/restShape.ts'
import { useRpcClient } from '../../../api/rpcClient.ts'
import {
  type ExpectationKind,
  ExpectationKindSchema,
  SetStoryExpectationRequestSchema,
  StoryRoleSchema,
  type StoryRole as StoryRoleValue,
  StorySchema,
  StoryService,
  StoryStatusSchema,
  type StoryStatus as StoryStatusValue,
  TxStorySchema,
} from '../../../gen/lifeholder/finance/v1/stories_pb.ts'
import { restOf, restRequest } from '../restBridge.ts'

// «Истории» (internal/finance/stories*.go): chains of bookings that belong together — a
// purchase, a person's reimbursement, money sent back, the merchant's refund.
export type Story = components['schemas']['Story']
export type StoryMember = components['schemas']['StoryMember']
export type StoryLink = components['schemas']['StoryLink']
export type StoryExpectation = components['schemas']['StoryExpectation']
export type StoryCandidate = components['schemas']['StoryCandidate']
export type StoryRole = components['schemas']['StoryRole']
export type StoryStatus = components['schemas']['StoryStatus']
export type TxStory = components['schemas']['TxStory']
export type ExpectationRequest = components['schemas']['StoryExpectationRequest']

// Under ['finance'], so every finance.* event refreshes them (money/index.ts).
export const storyKeys = {
  all: ['finance', 'stories'] as const,
  list: (status: StoryStatus | 'all') => ['finance', 'stories', status] as const,
  tx: (id: string) => ['finance', 'stories', 'tx', id] as const,
}

export interface StoriesApi {
  list(status?: StoryStatus): Promise<Story[]>
  tx(id: string): Promise<TxStory>
  link(a: string, b: string, role?: StoryRole): Promise<TxStory>
  remove(txId: string): Promise<void>
  expect(id: string, body: ExpectationRequest): Promise<TxStory>
  clearExpectation(id: string, kind: 'refund' | 'owed'): Promise<TxStory>
  close(id: string, closed: boolean): Promise<TxStory>
  namePerson(txId: string, name: string): Promise<void>
}

// lifeholder.finance.v1.StoryService, answered in the REST shape the story views are written
// against (restBridge.ts).
export function useStoriesApi(): StoriesApi {
  const c = useRpcClient(StoryService)
  return useMemo<StoriesApi>(
    () => ({
      async list(status) {
        const res = await c.listStories(
          status ? { status: enumOf(StoryStatusSchema, status) as StoryStatusValue } : {},
        )
        return res.stories.map((x) => restOf<Story>(StorySchema, x))
      },
      async tx(id) {
        return restOf<TxStory>(TxStorySchema, (await c.getTransactionStory({ id })).story)
      },
      async link(a, b, role) {
        const res = await c.linkStory({
          aId: a,
          bId: b,
          ...(role ? { role: enumOf(StoryRoleSchema, role) as StoryRoleValue } : {}),
        })
        return restOf<TxStory>(TxStorySchema, res.story)
      },
      async remove(txId) {
        await c.removeFromStory({ txId })
      },
      async expect(id, body) {
        const req = restRequest(SetStoryExpectationRequestSchema, { id, ...body })
        return restOf<TxStory>(TxStorySchema, (await c.setStoryExpectation(req)).story)
      },
      async clearExpectation(id, kind) {
        const res = await c.clearStoryExpectation({
          id,
          kind: enumOf(ExpectationKindSchema, kind) as ExpectationKind,
        })
        return restOf<TxStory>(TxStorySchema, res.story)
      },
      async close(id, closed) {
        return restOf<TxStory>(TxStorySchema, (await c.closeStory({ id, closed })).story)
      },
      async namePerson(txId, name) {
        await c.namePerson({ txId, name })
      },
    }),
    [c],
  )
}
