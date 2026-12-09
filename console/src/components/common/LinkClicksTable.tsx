import { App, Button, Table, Tooltip } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome'
import { faCopy, faCircleQuestion } from '@fortawesome/free-regular-svg-icons'
import type { LinkClickStats } from '../../services/api/messages_history'
import { formatRate } from '../../lib/format'
import { Count } from './Count'

// Single sequential hue for the magnitude bars — the brand primary at reduced opacity
// (a solid primary reads too bright as a full bar), over a lighter tint of it as the track.
const BAR_FILL = 'rgba(119, 99, 241, 0.5)' // --color-primary @ 50%
const BAR_TRACK = 'rgba(119, 99, 241, 0.12)'

interface LinkClicksTableProps {
  linkStats: LinkClickStats[]
  isLoading?: boolean
  // Denominator for the per-link click rate — the emails whose clicks were tracked
  // (the same figure the owning row's Clicks % is computed from).
  recipients?: number
  // Empty-state text, worded for the source (a broadcast variation, a flow step).
  emptyText: string
  // What the rows belong to, so the tooltips name it: a broadcast's variation, or an
  // automation's email step.
  subject?: 'variation' | 'step'
}

/**
 * The per-link click table a broadcast's variation rows show — extracted so flows
 * can show exactly the same table for their own messages.
 */
export function LinkClicksTable({
  linkStats,
  isLoading = false,
  recipients = 0,
  emptyText,
  subject = 'variation'
}: LinkClicksTableProps) {
  const { t } = useLingui()
  const { message } = App.useApp()

  const maxUnique = linkStats.reduce((max, row) => Math.max(max, row.unique_clicks), 0)

  const copyUrl = (url: string) => {
    navigator.clipboard.writeText(url)
    message.success(t`URL copied to clipboard.`)
  }

  return (
    <div className="py-2">
      <Table
        dataSource={linkStats.map((row) => ({ ...row, key: row.url }))}
        columns={[
          {
            title: (
              <span className="flex items-center gap-2">
                {t`Link`}
                <Tooltip
                  styles={{ root: { maxWidth: 360 } }}
                  title={
                    <div className="space-y-2">
                      <div>
                        {subject === 'step'
                          ? t`Unique clicks counts each recipient once per link: someone who clicks several links appears in every row, so these won't add up to this step's total number of clickers.`
                          : t`Unique clicks counts each recipient once per link: someone who clicks several links appears in every row, so these won't add up to this variation's total number of clickers.`}
                      </div>
                      <div>
                        {subject === 'step'
                          ? t`Only clicks recorded since per-link tracking was enabled appear here; earlier clicks still count toward the step's Clicks total.`
                          : t`Only clicks recorded since per-link tracking was enabled appear here; earlier clicks still count toward the variation's Clicks total.`}
                      </div>
                      <div>
                        {t`Counts may include automated security-scanner and Apple Mail prefetch clicks; Unique clicks is the most reliable human signal.`}
                      </div>
                    </div>
                  }
                >
                  <FontAwesomeIcon
                    icon={faCircleQuestion}
                    className="text-gray-400 cursor-help"
                    style={{ opacity: 0.7 }}
                  />
                </Tooltip>
              </span>
            ),
            dataIndex: 'url',
            key: 'url',
            render: (url: string) => (
              <div className="flex items-center gap-1">
                {/* Plain text on purpose: recorded URLs can be forged by any email
                    recipient (tracking tokens are mintable), so rendering them as
                    clickable links would hand admins a phishing vector. */}
                <Tooltip title={url}>
                  <span className="truncate inline-block align-bottom" style={{ maxWidth: 480 }}>
                    {url}
                  </span>
                </Tooltip>
                <Tooltip title={t`Copy URL`}>
                  <Button
                    type="text"
                    size="small"
                    aria-label={t`Copy URL`}
                    icon={<FontAwesomeIcon icon={faCopy} style={{ opacity: 0.7 }} />}
                    onClick={() => copyUrl(url)}
                  />
                </Tooltip>
              </div>
            )
          },
          {
            title: t`Unique clicks`,
            dataIndex: 'unique_clicks',
            key: 'unique_clicks',
            width: 220,
            defaultSortOrder: 'descend' as const,
            sorter: (a: LinkClickStats, b: LinkClickStats) => a.unique_clicks - b.unique_clicks,
            render: (value: number) => (
              <div className="flex items-center gap-2">
                {/* Inline magnitude bar: width relative to the top link so "which link
                    won" is scannable at a glance. Left-baselined, 4px rounded right end. */}
                <div
                  className="h-2 flex-1 rounded-sm overflow-hidden"
                  style={{ backgroundColor: BAR_TRACK, maxWidth: 140 }}
                >
                  <div
                    data-testid="unique-bar-fill"
                    className="h-2 rounded-sm"
                    style={{
                      backgroundColor: BAR_FILL,
                      width: `${maxUnique > 0 ? (value / maxUnique) * 100 : 0}%`
                    }}
                  />
                </div>
                <span className="text-right" style={{ minWidth: 40 }}>
                  <Count value={value} />
                </span>
              </div>
            )
          },
          {
            title: (
              <Tooltip
                title={
                  subject === 'step'
                    ? t`Unique clicks ÷ recipients of this step whose clicks were tracked.`
                    : t`Unique clicks ÷ recipients of this variation whose clicks were tracked.`
                }
              >
                <span tabIndex={0} className="cursor-help">
                  {t`Click rate`}
                </span>
              </Tooltip>
            ),
            key: 'click_rate',
            width: 110,
            align: 'right' as const,
            render: (_: unknown, record: LinkClickStats) => (
              <span className="tabular-nums">{formatRate(record.unique_clicks, recipients)}</span>
            )
          },
          {
            title: (
              <Tooltip
                title={t`All click events, including repeat clicks. May be inflated by bots and prefetching.`}
              >
                <span tabIndex={0} className="cursor-help">
                  {t`Total clicks`}
                </span>
              </Tooltip>
            ),
            dataIndex: 'total_clicks',
            key: 'total_clicks',
            width: 120,
            align: 'right' as const,
            sorter: (a: LinkClickStats, b: LinkClickStats) => a.total_clicks - b.total_clicks,
            render: (value: number) => (
              <span className="text-gray-500">
                <Count value={value} />
              </span>
            )
          }
        ]}
        size="small"
        loading={isLoading}
        pagination={{ pageSize: 10, hideOnSinglePage: true, showSizeChanger: false }}
        scroll={{ x: 'max-content' }}
        locale={{ emptyText }}
      />
      {linkStats.length >= 200 && (
        <div className="text-xs text-gray-500 mt-1">
          {t`Showing the top 200 links by unique clicks.`}
        </div>
      )}
    </div>
  )
}
