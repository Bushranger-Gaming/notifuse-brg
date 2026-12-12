import { useState } from 'react'
import { useParams } from '@tanstack/react-router'
import { Segmented, Select, Space } from 'antd'
import { useAuth } from '../contexts/AuthContext'
import { AnalyticsDashboard } from '../components/analytics/AnalyticsDashboard'
import { dashboardTimeRange, type DashboardPeriod } from '../components/analytics/dashboardRange'
import { TIMEZONE_OPTIONS } from '../lib/timezones'
import { useSessionTimezone } from '../hooks/useWorkspaceTimezone'
import { useLingui } from '@lingui/react/macro'

export function AnalyticsPage() {
  const { t } = useLingui()
  const { workspaceId } = useParams({ from: '/console/workspace/$workspaceId' })
  const { workspaces } = useAuth()

  const [selectedPeriod, setSelectedPeriod] = useState<DashboardPeriod>('14D')
  // The dashboard opens on the workspace's own timezone; a pick lasts until the page is reloaded
  const { timezone: selectedTimezone, setTimezone } = useSessionTimezone(workspaceId)

  const workspace = workspaces.find((w) => w.id === workspaceId)

  // Days are counted on the wall clock of the selected timezone, not of the browser
  const timeRange = dashboardTimeRange(selectedPeriod, selectedTimezone)

  const handlePeriodChange = (value: DashboardPeriod) => {
    setSelectedPeriod(value)
  }

  const handleTimezoneChange = (value: string) => {
    setTimezone(value)
  }

  if (!workspace) {
    return (
      <div style={{ padding: '24px', textAlign: 'center' }}>
        <h2>{t`Workspace not found`}</h2>
        <p>{t`The requested workspace could not be found.`}</p>
      </div>
    )
  }

  return (
    <div className="p-6">
      <div className="flex flex-wrap justify-between items-center gap-3 mb-6">
        <div className="text-2xl font-medium">{t`Dashboard`}</div>
        <Space wrap>
          <Select
            value={selectedTimezone}
            onChange={handleTimezoneChange}
            options={TIMEZONE_OPTIONS}
            optionFilterProp="label"
            variant="filled"
            style={{ width: 170 }}
            placeholder={t`Select timezone`}
            showSearch
            filterOption={(input, option) =>
              (option?.label ?? '').toString().toLowerCase().includes(input.toLowerCase())
            }
          />
          <Segmented
            value={selectedPeriod}
            onChange={handlePeriodChange}
            options={[
              { label: '7D', value: '7D' },
              { label: '14D', value: '14D' },
              { label: '30D', value: '30D' },
              { label: '90D', value: '90D' }
            ]}
          />
        </Space>
      </div>
      <AnalyticsDashboard workspace={workspace} timeRange={timeRange} timezone={selectedTimezone} />
    </div>
  )
}
