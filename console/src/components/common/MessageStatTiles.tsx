import { Row, Col, Statistic, Space, Tooltip, Spin } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome'
import {
  faPaperPlane,
  faCircleCheck,
  faEye,
  faCircleXmark,
  faFaceFrown
} from '@fortawesome/free-regular-svg-icons'
import { faArrowPointer, faTriangleExclamation, faBan } from '@fortawesome/free-solid-svg-icons'
import type { MessageHistoryStatusSum } from '../../services/api/messages_history'
import { isPartiallyTracked, trackedBase } from '../../lib/emailTracking'
import { TrackedTooltipTitle } from './TrackedTooltipTitle'
import { NO_DATA, formatCount, formatRate } from '../../lib/format'

// What a tile's value is when the sending service reported nothing: words, never a figure.
const NOT_REPORTED = 'not-reported'

// Per-metric feedback availability: true means that tile reads "Not reported" because no
// message in scope has the feedback. Some sending services (our Postal) report none.
export interface FeedbackUnavailable {
  delivered: boolean
  bounced: boolean
  complained: boolean
}

interface MessageStatTilesProps {
  stats: MessageHistoryStatusSum
  isLoading?: boolean
  // True when the sending provider gives no delivery feedback (SMTP): the
  // Delivered, Bounced and Complaints tiles read "Not reported" instead of a rate. Flows pass
  // the per-metric form instead, deciding from their own data.
  feedbackUnavailable?: boolean | FeedbackUnavailable
  // Drill into the logs filtered by this status. Absent for sources the logs page
  // cannot filter on (flows): the tiles render inert.
  onFilterClick?: (filterType: string) => void
  // For a narrow container (the flow stats drawer): two rows of four tiles instead of
  // eight across, so no label has to fit in an eighth of the width.
  compact?: boolean
}

/**
 * The eight delivery tiles a broadcast's detail view shows — Sent, Delivered,
 * Opens, Clicks, Failed, Bounced, Complaints, Unsub. — extracted so flows can show
 * exactly the same tiles for their own messages. Rates use the same bases as the
 * broadcast view: opens and clicks are shares of the emails that carried the pixel
 * or tracked links, the rest of the total sent.
 */
export function MessageStatTiles({
  stats,
  isLoading = false,
  feedbackUnavailable = false,
  onFilterClick,
  compact = false
}: MessageStatTilesProps) {
  const { t } = useLingui()

  // Opens and clicks are shares of the emails that carried the pixel or tracked links.
  const opensBase = trackedBase(stats.total_sent, stats.total_opens_tracked)
  const clicksBase = trackedBase(stats.total_sent, stats.total_clicks_tracked)

  const navigate = (filterType: string) => {
    if (onFilterClick) {
      onFilterClick(filterType)
    }
  }

  // Without a drill-down the tile is a readout, not a control: no pointer, no hover,
  // and no "Click to view details" tooltip.
  const interactive = onFilterClick !== undefined
  const tileClass = interactive
    ? 'cursor-pointer hover:bg-gray-50 p-2 rounded transition-colors'
    : 'p-2 rounded'

  // The boolean form gates all three feedback tiles at once (the broadcast view);
  // the per-metric form decides each tile from the flow's own data.
  const unavailable = (metric: keyof FeedbackUnavailable): boolean =>
    typeof feedbackUnavailable === 'object'
      ? feedbackUnavailable[metric]
      : feedbackUnavailable === true

  // An unavailable feedback tile explains itself: the SMTP wording when the whole
  // workspace is gated, the data-driven wording when only this flow lacks feedback.
  const unavailableTitle = (metric: keyof FeedbackUnavailable): string => {
    if (typeof feedbackUnavailable !== 'object') {
      return {
        delivered: t`SMTP provider doesn't support delivery webhooks, so delivery status cannot be tracked`,
        bounced: t`SMTP provider doesn't support bounce webhooks, so bounce status cannot be tracked`,
        complained: t`SMTP provider doesn't support complaint webhooks, so spam complaints cannot be tracked`
      }[metric]
    }
    return {
      delivered: t`The sending service reported no deliveries for these emails. Some services never do.`,
      bounced: t`The sending service reported no bounces for these emails. Some services never do.`,
      complained: t`The sending service reported no complaints for these emails. Some services never do.`
    }[metric]
  }

  // Emails went out and nothing came back about them; with none sent there is nothing to report
  const missing = stats.total_sent > 0 ? NOT_REPORTED : NO_DATA

  // Formatter function for statistics that handles loading state
  const formatStat = (value: number | string) => {
    if (isLoading) {
      return <Spin size="small" />
    }
    if (value === NOT_REPORTED) {
      return <span className="text-xs text-gray-500">{t`Not reported`}</span>
    }
    // No data is one quiet glyph, never a figure (a counter that did not arrive reads the same)
    if (value === NO_DATA || value === undefined || value === null) {
      return <span className="text-gray-500">{NO_DATA}</span>
    }
    return typeof value === 'number' ? formatCount(value) : value
  }

  // Eight across by default (the broadcast view). Compact: outcomes on the first row
  // (Sent, Delivered, Opens, Clicks), problems on the second (Failed, Bounced,
  // Complaints, Unsub.), each column a quarter of the width.
  const colSpan = compact ? 6 : 3

  return (
    <Row gutter={[16, 16]} wrap className={compact ? undefined : 'flex-nowrap overflow-x-auto'}>
      <Col span={colSpan}>
        <Tooltip
          title={
            interactive
              ? t`${formatCount(stats.total_sent)} total emails sent - Click to view details`
              : t`${formatCount(stats.total_sent)} total emails sent`
          }
        >
          <div
            className={tileClass}
            onClick={() => navigate('sent')}
            // The tooltip holds the count (or why the tile is empty): reachable without a mouse
            tabIndex={!interactive ? 0 : undefined}
          >
            <Statistic
              title={
                <Space className="font-medium">
                  <FontAwesomeIcon
                    icon={faPaperPlane}
                    style={{ opacity: 0.7 }}
                    className="text-blue-500"
                  />
                  {t`Sent`}
                </Space>
              }
              value={stats.total_sent}
              styles={{ content: { fontSize: '16px' } }}
              formatter={formatStat}
            />
          </div>
        </Tooltip>
      </Col>
      <Col span={colSpan}>
        <Tooltip
          title={
            unavailable('delivered')
              ? unavailableTitle('delivered')
              : interactive
                ? t`${formatCount(stats.total_delivered)} emails successfully delivered - Click to view details`
                : t`${formatCount(stats.total_delivered)} emails successfully delivered`
          }
        >
          <div
            className={`p-2 rounded transition-colors ${
              unavailable('delivered')
                ? 'cursor-not-allowed opacity-50'
                : interactive
                  ? 'cursor-pointer hover:bg-gray-50'
                  : ''
            }`}
            onClick={unavailable('delivered') ? undefined : () => navigate('is_delivered')}
            // The tooltip holds the count (or why the tile is empty): reachable without a mouse
            tabIndex={!interactive || unavailable('delivered') ? 0 : undefined}
          >
            <Statistic
              title={
                <Space className="font-medium">
                  <FontAwesomeIcon
                    icon={faCircleCheck}
                    style={{ opacity: 0.7 }}
                    className="text-green-500"
                  />
                  {t`Delivered`}
                </Space>
              }
              value={unavailable('delivered') ? missing : formatRate(stats.total_delivered, stats.total_sent)}
              styles={{ content: { fontSize: '16px' } }}
              formatter={formatStat}
            />
          </div>
        </Tooltip>
      </Col>
      <Col span={colSpan}>
        <Tooltip
          title={
            <TrackedTooltipTitle
              title={
                interactive
                  ? t`${formatCount(stats.total_opened)} total opens - Click to view details`
                  : t`${formatCount(stats.total_opened)} total opens`
              }
              tracked={isPartiallyTracked(stats.total_sent, stats.total_opens_tracked) ? opensBase : undefined}
            />
          }
        >
          <div
            className={tileClass}
            onClick={() => navigate('is_opened')}
            // The tooltip holds the count (or why the tile is empty): reachable without a mouse
            tabIndex={!interactive ? 0 : undefined}
          >
            <Statistic
              title={
                <Space className="font-medium">
                  <FontAwesomeIcon
                    icon={faEye}
                    style={{ opacity: 0.7 }}
                    className="text-purple-500"
                  />
                  {t`Opens`}
                </Space>
              }
              value={formatRate(stats.total_opened, opensBase)}
              styles={{ content: { fontSize: '16px' } }}
              formatter={formatStat}
            />
          </div>
        </Tooltip>
      </Col>
      <Col span={colSpan}>
        <Tooltip
          title={
            <TrackedTooltipTitle
              title={
                interactive
                  ? t`${formatCount(stats.total_clicked)} total clicks - Click to view details`
                  : t`${formatCount(stats.total_clicked)} total clicks`
              }
              tracked={isPartiallyTracked(stats.total_sent, stats.total_clicks_tracked) ? clicksBase : undefined}
            />
          }
        >
          <div
            className={tileClass}
            onClick={() => navigate('is_clicked')}
            // The tooltip holds the count (or why the tile is empty): reachable without a mouse
            tabIndex={!interactive ? 0 : undefined}
          >
            <Statistic
              title={
                <Space className="font-medium">
                  <FontAwesomeIcon
                    icon={faArrowPointer}
                    style={{ opacity: 0.7 }}
                    className="text-cyan-500 mr-1"
                  />
                  {t`Clicks`}
                </Space>
              }
              value={formatRate(stats.total_clicked, clicksBase)}
              styles={{ content: { fontSize: '16px' } }}
              formatter={formatStat}
            />
          </div>
        </Tooltip>
      </Col>
      <Col span={colSpan}>
        <Tooltip
          title={
            interactive
              ? t`${formatCount(stats.total_failed)} emails failed to send - Click to view details`
              : t`${formatCount(stats.total_failed)} emails failed to send`
          }
        >
          <div
            className={tileClass}
            onClick={() => navigate('is_failed')}
            // The tooltip holds the count (or why the tile is empty): reachable without a mouse
            tabIndex={!interactive ? 0 : undefined}
          >
            <Statistic
              title={
                <Space className="font-medium">
                  <FontAwesomeIcon
                    icon={faCircleXmark}
                    style={{ opacity: 0.7 }}
                    className="text-orange-500"
                  />
                  {t`Failed`}
                </Space>
              }
              value={stats.total_failed}
              suffix={
                stats.total_sent > 0 ? (
                  <span className="text-xs text-gray-500">
                    {formatRate(stats.total_failed, stats.total_sent + stats.total_failed)}
                  </span>
                ) : undefined
              }
              styles={{ content: { fontSize: '16px' } }}
              formatter={formatStat}
            />
          </div>
        </Tooltip>
      </Col>
      <Col span={colSpan}>
        <Tooltip
          title={
            unavailable('bounced')
              ? unavailableTitle('bounced')
              : interactive
                ? t`${formatCount(stats.total_bounced)} emails bounced back - Click to view details`
                : t`${formatCount(stats.total_bounced)} emails bounced back`
          }
        >
          <div
            className={`p-2 rounded transition-colors ${
              unavailable('bounced')
                ? 'cursor-not-allowed opacity-50'
                : interactive
                  ? 'cursor-pointer hover:bg-gray-50'
                  : ''
            }`}
            onClick={unavailable('bounced') ? undefined : () => navigate('is_bounced')}
            // The tooltip holds the count (or why the tile is empty): reachable without a mouse
            tabIndex={!interactive || unavailable('bounced') ? 0 : undefined}
          >
            <Statistic
              title={
                <Space className="font-medium">
                  <FontAwesomeIcon
                    icon={faTriangleExclamation}
                    style={{ opacity: 0.7 }}
                    className="text-orange-500"
                  />
                  {t`Bounced`}
                </Space>
              }
              value={unavailable('bounced') ? missing : formatRate(stats.total_bounced, stats.total_sent)}
              styles={{ content: { fontSize: '16px' } }}
              formatter={formatStat}
            />
          </div>
        </Tooltip>
      </Col>
      <Col span={colSpan}>
        <Tooltip
          title={
            unavailable('complained')
              ? unavailableTitle('complained')
              : interactive
                ? t`${formatCount(stats.total_complained)} total complaints - Click to view details`
                : t`${formatCount(stats.total_complained)} total complaints`
          }
        >
          <div
            className={`p-2 rounded transition-colors ${
              unavailable('complained')
                ? 'cursor-not-allowed opacity-50'
                : interactive
                  ? 'cursor-pointer hover:bg-gray-50'
                  : ''
            }`}
            onClick={unavailable('complained') ? undefined : () => navigate('is_complained')}
            // The tooltip holds the count (or why the tile is empty): reachable without a mouse
            tabIndex={!interactive || unavailable('complained') ? 0 : undefined}
          >
            <Statistic
              title={
                <Space className="font-medium">
                  <FontAwesomeIcon
                    icon={faFaceFrown}
                    style={{ opacity: 0.7 }}
                    className="text-orange-500"
                  />
                  {t`Complaints`}
                </Space>
              }
              value={unavailable('complained') ? missing : formatRate(stats.total_complained, stats.total_sent)}
              styles={{ content: { fontSize: '16px' } }}
              formatter={formatStat}
            />
          </div>
        </Tooltip>
      </Col>
      <Col span={colSpan}>
        <Tooltip
          title={
            interactive
              ? t`${formatCount(stats.total_unsubscribed)} total unsubscribes - Click to view details`
              : t`${formatCount(stats.total_unsubscribed)} total unsubscribes`
          }
        >
          <div
            className={tileClass}
            onClick={() => navigate('is_unsubscribed')}
            // The tooltip holds the count (or why the tile is empty): reachable without a mouse
            tabIndex={!interactive ? 0 : undefined}
          >
            <Statistic
              title={
                <Space className="font-medium">
                  <FontAwesomeIcon
                    icon={faBan}
                    style={{ opacity: 0.7 }}
                    className="text-orange-500"
                  />
                  {t`Unsub.`}
                </Space>
              }
              value={formatRate(stats.total_unsubscribed, stats.total_sent)}
              styles={{ content: { fontSize: '16px' } }}
              formatter={formatStat}
            />
          </div>
        </Tooltip>
      </Col>
    </Row>
  )
}
