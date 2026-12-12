import { render, screen } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { EmailValidationJob } from '../../../services/api/emailValidation'
import type { EmailValidationJobStatus, EmailValidationRow } from '../../../services/api/emailValidationJob'
import { JobPage } from './JobPage'
import { feedRows, poll } from './jobFixtures'
import { calls } from './jobPageMocks'

// The page itself is imported here and nowhere in jobPageMocks: a mock factory that is itself
// waiting on the page would wait on itself.
export { calls, env, resetKit } from './jobPageMocks'

export function renderPage(
  answer?: EmailValidationJobStatus | Error,
  feed: EmailValidationRow[] | Error = feedRows(),
  client: QueryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
) {
  if (answer instanceof Error) calls.getJob.mockRejectedValue(answer)
  else if (answer) calls.getJob.mockResolvedValue(answer)
  if (feed instanceof Error) calls.getFeed.mockRejectedValue(feed)
  else calls.getFeed.mockResolvedValue(feed)
  const tree = () => (
    <QueryClientProvider client={client}>
      <JobPage />
    </QueryClientProvider>
  )
  const view = render(tree())
  // Renders the page again from a fresh element, as the router does when only the id in the address changes
  // (the same element object would be skipped by React).
  return { ...view, again: () => view.rerender(tree()) }
}

export const withJob = (job: EmailValidationJob, validator = {}) => poll(job, validator)
export const stat = (id: string) => screen.getByTestId(`stat-${id}`)
export const filterOption = (name: string) => screen.getByText(name, { selector: '.ant-segmented-item-label' })
export const pausedPoll = () => poll({ state: 'paused', waiting_reason: 'paused', eta: undefined })
