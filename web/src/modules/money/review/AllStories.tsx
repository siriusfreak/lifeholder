import { useQuery } from '@tanstack/react-query'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { Chip } from '../../../ui/kit/Chip.tsx'
import { Skeleton } from '../../../ui/kit/QueryState.tsx'
import { storyMessages } from '../stories/i18n.ts'
import { expectationText, StoryTimeline } from '../stories/StoryTimeline.tsx'
import { type StoryStatus, storyKeys, useStoriesApi } from '../stories/storiesApi.ts'
import { queueMessages } from './messages.ts'
import s from './ReviewQueue.module.css'

// Every story of the caller, open and closed (the old «Истории» tab), under the queue's «Ждём
// денег»: a closed story stays findable, with its bookings in order; a booking opens the drawer,
// where the story is changed or opened again.
export function AllStories({
  filter,
  onFilter,
  onOpen,
}: {
  filter: StoryStatus | 'all'
  onFilter: (f: StoryStatus | 'all' | null) => void
  onOpen: (id: string) => void
}) {
  const t = useT(storyMessages)
  const tq = useT(queueMessages)
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const api = useStoriesApi()
  const q = useQuery({
    queryKey: storyKeys.list(filter),
    queryFn: () => api.list(filter === 'all' ? undefined : filter),
  })
  const stories = q.data ?? []
  return (
    <section className={s.section} aria-labelledby="stories-all-title" data-testid="stories-list">
      <header className={s.sectionHead}>
        <h2 id="stories-all-title" className={s.sectionTitle}>
          {t('story.listTitle')}
          <span className={s.count}>{stories.length}</span>
        </h2>
        <span className={s.sectionHint}>{t('story.listHint')}</span>
        <span className={s.sectionEnd}>
          {(['all', 'open', 'closed'] as const).map((f) => (
            <Button
              key={f}
              size="sm"
              variant={filter === f ? 'pri' : 'ghost'}
              aria-pressed={filter === f}
              data-testid={`stories-filter-${f}`}
              onPress={() => onFilter(f)}
            >
              {f === 'closed' ? t('story.status.closed') : t(`story.filter.${f}`)}
            </Button>
          ))}
          <Button size="sm" variant="ghost" onPress={() => onFilter(null)}>
            {tq('stories.waiting')}
          </Button>
        </span>
      </header>
      {q.isPending ? (
        <Skeleton rows={3} />
      ) : q.isError ? (
        <div className="notice error" role="alert">
          {t('story.error', { reason: errorText(q.error) })}
        </div>
      ) : stories.length === 0 ? (
        <p className={s.lead} data-testid="stories-empty">
          {filter === 'open' ? t('story.emptyOpen') : t('story.empty')}
        </p>
      ) : (
        <ul className={s.items}>
          {stories.map((story) => (
            <li
              key={story.id}
              className={s.story}
              data-testid="story-card"
              data-status={story.status}
            >
              <div className={s.storyHead}>
                <b>{story.title}</b>
                <Chip tone={story.status === 'open' ? 'warn' : 'ok'}>
                  {t(`story.status.${story.status}`)}
                </Chip>
                {!story.shared && <Chip tone="private">{t('story.private')}</Chip>}
              </div>
              {story.status === 'open' && story.expectations[0] && (
                <div className={s.storyExpect} data-testid="story-card-expectation">
                  {expectationText(t, story.expectations[0], fmt.money)}
                </div>
              )}
              <StoryTimeline story={story} onOpen={onOpen} />
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}
