import { useState, useEffect } from 'react'
import { t } from '@lingui/core/macro'
import { useLingui } from '@lingui/react/macro'
import { Modal, Button, Form, Radio, DatePicker, Select, Row, Col, Space, message } from 'antd'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { blogPostsApi, BlogPost } from '../../services/api/blog'
import type { Workspace } from '../../services/api/types'
import dayjs from '../../lib/dayjs'
import { TIMEZONE_OPTIONS } from '../../lib/timezones'
import { localWallTimeExists, resolveWorkspaceTimezone } from '../../lib/workspaceTimezone'

interface PublishModalProps {
  post: BlogPost | null
  visible: boolean
  onClose: () => void
  workspaceId: string
  workspace: Workspace
}

type PublishMode = 'now' | 'custom'

interface PublicationFormValues {
  publication_date?: dayjs.Dayjs | null
  publication_time?: string
  timezone?: string
}

/**
 * What a custom publication time saves: `{payload}` with the ISO 8601 instant and the zone,
 * or `{problem}` — a translated refusal — when the wall time does not exist. A zone that
 * springs forward skips its wall times whole (New York's 02:30 on the change morning never
 * happens) and serialising it anyway would save 03:30 an hour later without anyone choosing
 * that; a repeated fall-back time is accepted and read as its later, standard-time
 * occurrence.
 */
export function publicationPayload(values: PublicationFormValues):
  | { payload: { published_at: string; timezone: string } }
  | { problem: string } {
  const date = dayjs(values.publication_date).format('YYYY-MM-DD')
  const time = values.publication_time ?? ''
  const timezone = values.timezone ?? ''

  if (!localWallTimeExists(date, time, timezone)) {
    return {
      problem: t`"${time}" on ${date} does not exist in ${timezone}: the clocks change then. Pick another time.`
    }
  }
  return {
    payload: {
      published_at: dayjs.tz(`${date} ${time}`, timezone).toISOString(),
      timezone
    }
  }
}

export function PublishModal({ post, visible, onClose, workspaceId, workspace }: PublishModalProps) {
  const { t } = useLingui()
  const [form] = Form.useForm()
  // The zone a publication time is read in: starts as the workspace's own, and the form names it
  const workspaceTimezone = resolveWorkspaceTimezone(workspace?.settings?.timezone)
  const selectedTimezone: string | undefined = Form.useWatch('timezone', form)
  const scheduleTimezone = selectedTimezone || workspaceTimezone
  const [publishMode, setPublishMode] = useState<PublishMode>('now')
  const queryClient = useQueryClient()

  const publishMutation = useMutation({
    mutationFn: async (params: { id: string; published_at?: string; timezone?: string }) => {
      return blogPostsApi.publish(workspaceId, params)
    },
    onSuccess: () => {
      message.success(t`Post published successfully`)
      queryClient.invalidateQueries({ queryKey: ['blog-posts', workspaceId] })
      onClose()
      form.resetFields()
    },
    onError: (error: Error) => {
      const errorMsg = error?.message || t`Failed to publish post`
      message.error(errorMsg)
    }
  })

  // Reset form when modal opens
  useEffect(() => {
    if (visible) {
      form.setFieldsValue({
        publish_mode: 'now',
        publication_date: null,
        publication_time: '12:00',
        timezone: workspaceTimezone
      })
    }
    // Reset publish mode to 'now' when modal opens - this is intentional initial state setup
    if (visible) {
      setPublishMode('now')
    }
  }, [visible, form, workspaceTimezone])

  const handleSubmit = async () => {
    if (!post) return

    try {
      const values = form.getFieldsValue()

      if (values.publish_mode === 'now') {
        // Publish immediately - backend will use current timestamp
        await publishMutation.mutateAsync({ id: post.id })
      } else {
        // Validate fields for custom publication date
        await form.validateFields()

        const saved = publicationPayload(values)
        if ('problem' in saved) {
          message.error(saved.problem)
          return
        }

        await publishMutation.mutateAsync({
          id: post.id,
          ...saved.payload
        })
      }
    } catch (error) {
      // Form validation error or other error
      console.error('Publish error:', error)
    }
  }

  if (!post) return null

  return (
    <Modal
      title={t`Publish Post`}
      open={visible}
      onCancel={onClose}
      footer={null}
      destroyOnHidden
      width={500}
    >
      <Form form={form} layout="vertical" onFinish={handleSubmit}>
        <div className="mb-4">
          <p>{t`Choose when to publish "${post.settings.title}"`}</p>
        </div>

        <Form.Item name="publish_mode" label={t`Publication`}>
          <Radio.Group
            onChange={(e) => setPublishMode(e.target.value)}
            className="w-full"
          >
            <Space orientation="vertical" className="w-full">
              <Radio value="now">{t`Publish Now`}</Radio>
              <Radio value="custom">{t`Set Publication Date`}</Radio>
            </Space>
          </Radio.Group>
        </Form.Item>

        {publishMode === 'custom' && (
          <>
            <Row gutter={16}>
              <Col span={12}>
                <Form.Item
                  name="publication_date"
                  label={t`Date`}
                  rules={[
                    {
                      required: publishMode === 'custom',
                      message: t`Please select a date`
                    }
                  ]}
                >
                  <DatePicker
                    format="YYYY-MM-DD"
                    style={{ width: '100%' }}
                    placeholder={t`Select date`}
                  />
                </Form.Item>
              </Col>
              <Col span={12}>
                <Form.Item
                  name="publication_time"
                  label={t`Time (${scheduleTimezone})`}
                  rules={[
                    {
                      required: publishMode === 'custom',
                      message: t`Please select a time`
                    }
                  ]}
                >
                  <Select
                    showSearch
                    style={{ width: '100%' }}
                    placeholder={t`Select time`}
                    optionFilterProp="children"
                  >
                    {Array.from({ length: 24 * 4 }, (_, i) => {
                      const hour = Math.floor(i / 4)
                      const minute = (i % 4) * 15
                      const hourStr = hour.toString().padStart(2, '0')
                      const minuteStr = minute.toString().padStart(2, '0')
                      return {
                        value: `${hourStr}:${minuteStr}`,
                        label: `${hourStr}:${minuteStr}`
                      }
                    }).map((option) => (
                      <Select.Option key={option.value} value={option.value}>
                        {option.label}
                      </Select.Option>
                    ))}
                  </Select>
                </Form.Item>
              </Col>
            </Row>

            <Form.Item
              name="timezone"
              label={t`Timezone`}
              rules={[
                {
                  required: publishMode === 'custom',
                  message: t`Please select a timezone`
                }
              ]}
            >
              <Select
                showSearch
                style={{ width: '100%' }}
                placeholder={t`Select timezone`}
                optionFilterProp="label"
                options={TIMEZONE_OPTIONS}
              />
            </Form.Item>
          </>
        )}

        <div className="flex justify-end space-x-2 mt-6">
          <Space>
            <Button onClick={onClose}>{t`Cancel`}</Button>
            <Button type="primary" htmlType="submit" loading={publishMutation.isPending}>
              {publishMode === 'now' ? t`Publish Now` : t`Publish`}
            </Button>
          </Space>
        </div>
      </Form>
    </Modal>
  )
}
