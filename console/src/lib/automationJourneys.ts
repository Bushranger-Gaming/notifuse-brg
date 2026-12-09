import type { AutomationStats } from '../services/api/automation'

// The journeys still running. active, completed, exited and failed are the complete set of
// journey statuses (ContactAutomationStatus), and enrolled counts every journey ever
// started, so the active ones are exactly the remainder. The wire stats carry no active
// counter of their own. One definition for every table that shows an Active column.
export const activeJourneys = (stats?: AutomationStats): number =>
  stats ? stats.enrolled - stats.completed - stats.exited - stats.failed : 0
