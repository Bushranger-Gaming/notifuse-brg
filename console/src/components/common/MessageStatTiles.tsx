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

interface MessageStatTilesProps {
  stats: MessageHistoryStatusSum
  isLoading?: boolean
  // True when the sending provider gives no delivery feedback (SMTP): the
  // Delivered, Bounced and Complaints tiles show "-" instead of a rate.
  feedbackUnavailable?: boolean
  // Drill into the logs filtered by this status. Absent for sources the logs page
  // cannot filter on (flows): the tiles render inert.
  onFilterClick?: (filterType: string) => void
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
  onFilterClick
}: MessageStatTilesProps) {
  const { t } = useLingui()

  // Opens and clicks are shares of the emails that carried the pixel or tracked links.
  const opensBase = trackedBase(stats.total_sent, stats.total_opens_tracked)
  const clicksBase = trackedBase(stats.total_sent, stats.total_clicks_tracked)

  const getRate = (numerator: number, denominator: number) => {
    if (denominator === 0) return '-'
    const percentage = (numerator / denominator) * 100
    if (percentage === 0 || percentage >= 10) {
      return `${Math.round(percentage)}%`
    }
    return `${percentage.toFixed(1)}%`
  }

  const navigate = (filterType: string) => {
    if (onFilterClick) {
      onFilterClick(filterType)
    }
  }

  // Without a drill-down the tile is a readout, not a control: no pointer, no hover.
  const interactive = onFilterClick !== undefined
  const tileClass = interactive
    ? 'cursor-pointer hover:bg-gray-50 p-2 rounded transition-colors'
    : 'p-2 rounded'

  // Formatter function for statistics that handles loading state
  const formatStat = (value: number | string) => {
    if (isLoading) {
      return <Spin size="small" />
    }
    return value
  }

  return (
    <Row gutter={[16, 16]} wrap className="flex-nowrap overflow-x-auto">
      <Col span={3}>
        <Tooltip title={t`${stats.total_sent} total emails sent - Click to view details`}>
          <div
            className={tileClass}
            onClick={() => navigate('sent')}
          >
            <Statistic
              title={
                <Space className="font-medium">
                  <FontAwesomeIcon
                    icon={faPaperPlane}
                    style={{ opacity: 0.7 }}
                    className="text-blue-500"
                  />{' '}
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
      <Col span={3}>
        <Tooltip
          title={
            feedbackUnavailable
              ? t`SMTP provider doesn't support delivery webhooks, so delivery status cannot be tracked`
              : t`${stats.total_delivered} emails successfully delivered - Click to view details`
          }
        >
          <div
            className={`p-2 rounded transition-colors ${
              feedbackUnavailable
                ? 'cursor-not-allowed opacity-50'
                : interactive
                  ? 'cursor-pointer hover:bg-gray-50'
                  : ''
            }`}
            onClick={feedbackUnavailable ? undefined : () => navigate('is_delivered')}
          >
            <Statistic
              title={
                <Space className="font-medium">
                  <FontAwesomeIcon
                    icon={faCircleCheck}
                    style={{ opacity: 0.7 }}
                    className="text-green-500"
                  />{' '}
                  {t`Delivered`}
                </Space>
              }
              value={feedbackUnavailable ? '-' : getRate(stats.total_delivered, stats.total_sent)}
              styles={{ content: { fontSize: '16px' } }}
              formatter={formatStat}
            />
          </div>
        </Tooltip>
      </Col>
      <Col span={3}>
        <Tooltip
          title={
            <TrackedTooltipTitle
              title={t`${stats.total_opened} total opens - Click to view details`}
              tracked={isPartiallyTracked(stats.total_sent, stats.total_opens_tracked) ? opensBase : undefined}
            />
          }
        >
          <div
            className={tileClass}
            onClick={() => navigate('is_opened')}
          >
            <Statistic
              title={
                <Space className="font-medium">
                  <FontAwesomeIcon
                    icon={faEye}
                    style={{ opacity: 0.7 }}
                    className="text-purple-500"
                  />{' '}
                  {t`Opens`}
                </Space>
              }
              value={getRate(stats.total_opened, opensBase)}
              styles={{ content: { fontSize: '16px' } }}
              formatter={formatStat}
            />
          </div>
        </Tooltip>
      </Col>
      <Col span={3}>
        <Tooltip
          title={
            <TrackedTooltipTitle
              title={t`${stats.total_clicked} total clicks - Click to view details`}
              tracked={isPartiallyTracked(stats.total_sent, stats.total_clicks_tracked) ? clicksBase : undefined}
            />
          }
        >
          <div
            className={tileClass}
            onClick={() => navigate('is_clicked')}
          >
            <Statistic
              title={
                <Space className="font-medium">
                  <FontAwesomeIcon
                    icon={faArrowPointer}
                    style={{ opacity: 0.7 }}
                    className="text-cyan-500 mr-1"
                  />{' '}
                  {t`Clicks`}
                </Space>
              }
              value={getRate(stats.total_clicked, clicksBase)}
              styles={{ content: { fontSize: '16px' } }}
              formatter={formatStat}
            />
          </div>
        </Tooltip>
      </Col>
      <Col span={3}>
        <Tooltip title={t`${stats.total_failed} emails failed to send - Click to view details`}>
          <div
            className={tileClass}
            onClick={() => navigate('is_failed')}
          >
            <Statistic
              title={
                <Space className="font-medium">
                  <FontAwesomeIcon
                    icon={faCircleXmark}
                    style={{ opacity: 0.7 }}
                    className="text-orange-500"
                  />{' '}
                  {t`Failed`}
                </Space>
              }
              value={stats.total_failed}
              suffix={
                stats.total_sent > 0 ? (
                  <span className="text-xs text-gray-400">
                    {getRate(stats.total_failed, stats.total_sent + stats.total_failed)}
                  </span>
                ) : undefined
              }
              styles={{ content: { fontSize: '16px' } }}
              formatter={formatStat}
            />
          </div>
        </Tooltip>
      </Col>
      <Col span={3}>
        <Tooltip
          title={
            feedbackUnavailable
              ? t`SMTP provider doesn't support bounce webhooks, so bounce status cannot be tracked`
              : t`${stats.total_bounced} emails bounced back - Click to view details`
          }
        >
          <div
            className={`p-2 rounded transition-colors ${
              feedbackUnavailable
                ? 'cursor-not-allowed opacity-50'
                : interactive
                  ? 'cursor-pointer hover:bg-gray-50'
                  : ''
            }`}
            onClick={feedbackUnavailable ? undefined : () => navigate('is_bounced')}
          >
            <Statistic
              title={
                <Space className="font-medium">
                  <FontAwesomeIcon
                    icon={faTriangleExclamation}
                    style={{ opacity: 0.7 }}
                    className="text-orange-500"
                  />{' '}
                  {t`Bounced`}
                </Space>
              }
              value={feedbackUnavailable ? '-' : getRate(stats.total_bounced, stats.total_sent)}
              styles={{ content: { fontSize: '16px' } }}
              formatter={formatStat}
            />
          </div>
        </Tooltip>
      </Col>
      <Col span={3}>
        <Tooltip
          title={
            feedbackUnavailable
              ? t`SMTP provider doesn't support complaint webhooks, so spam complaints cannot be tracked`
              : t`${stats.total_complained} total complaints - Click to view details`
          }
        >
          <div
            className={`p-2 rounded transition-colors ${
              feedbackUnavailable
                ? 'cursor-not-allowed opacity-50'
                : interactive
                  ? 'cursor-pointer hover:bg-gray-50'
                  : ''
            }`}
            onClick={feedbackUnavailable ? undefined : () => navigate('is_complained')}
          >
            <Statistic
              title={
                <Space className="font-medium">
                  <FontAwesomeIcon
                    icon={faFaceFrown}
                    style={{ opacity: 0.7 }}
                    className="text-orange-500"
                  />{' '}
                  {t`Complaints`}
                </Space>
              }
              value={feedbackUnavailable ? '-' : getRate(stats.total_complained, stats.total_sent)}
              styles={{ content: { fontSize: '16px' } }}
              formatter={formatStat}
            />
          </div>
        </Tooltip>
      </Col>
      <Col span={3}>
        <Tooltip title={t`${stats.total_unsubscribed} total unsubscribes - Click to view details`}>
          <div
            className={tileClass}
            onClick={() => navigate('is_unsubscribed')}
          >
            <Statistic
              title={
                <Space className="font-medium">
                  <FontAwesomeIcon
                    icon={faBan}
                    style={{ opacity: 0.7 }}
                    className="text-orange-500"
                  />{' '}
                  {t`Unsub.`}
                </Space>
              }
              value={getRate(stats.total_unsubscribed, stats.total_sent)}
              styles={{ content: { fontSize: '16px' } }}
              formatter={formatStat}
            />
          </div>
        </Tooltip>
      </Col>
    </Row>
  )
}
