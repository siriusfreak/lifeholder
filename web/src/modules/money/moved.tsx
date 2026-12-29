import { MoveTo } from './MoveTo.tsx'

// The pages of Деньги that became parts of others (PLAN §3 Этап 3), as route components.
export const ToCategoryCheck = () => <MoveTo pathname="/money/review" set={{ kind: 'groups' }} />
// The old «Истории» tab listed every story, closed ones too: so does its new place.
export const ToStories = () => (
  <MoveTo pathname="/money/review" set={{ kind: 'stories', stories: 'all' }} />
)
export const ToRules = () => <MoveTo pathname="/money" set={{ configure: 'rules' }} />
