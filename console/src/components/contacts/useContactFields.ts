import { useLingui } from '@lingui/react/macro'
import type { Workspace } from '../../services/api/types'
import { getCustomFieldLabel } from '../../hooks/useCustomFieldLabel'

/** One contact field a CSV column can be matched to. */
export interface ContactFieldOption {
  key: string
  label: string
  required?: boolean
}

/**
 * The contact fields a CSV column can be matched to, with the workspace's own labels for the
 * custom ones. The import drawer and the Import and validation page match columns the same way.
 */
export function useContactFields(workspace: Workspace | null | undefined): ContactFieldOption[] {
  const { t } = useLingui()
  const currentWorkspace = workspace
  return [
    { key: 'email', label: t`Email`, required: true },
    { key: 'external_id', label: t`External ID` },
    { key: 'first_name', label: t`First Name` },
    { key: 'last_name', label: t`Last Name` },
    { key: 'phone', label: t`Phone` },
    { key: 'country', label: t`Country` },
    { key: 'timezone', label: t`Timezone` },
    { key: 'language', label: t`Language` },
    { key: 'address_line_1', label: t`Address Line 1` },
    { key: 'address_line_2', label: t`Address Line 2` },
    { key: 'postcode', label: t`Postcode` },
    { key: 'state', label: t`State` },
    { key: 'job_title', label: t`Job Title` },
    { key: 'tracking_opens_consent', label: t`Opens tracking consent (granted or denied)` },
    { key: 'tracking_clicks_consent', label: t`Clicks tracking consent (granted or denied)` },
    { key: 'custom_string_1', label: getCustomFieldLabel('custom_string_1', currentWorkspace) },
    { key: 'custom_string_2', label: getCustomFieldLabel('custom_string_2', currentWorkspace) },
    { key: 'custom_string_3', label: getCustomFieldLabel('custom_string_3', currentWorkspace) },
    { key: 'custom_string_4', label: getCustomFieldLabel('custom_string_4', currentWorkspace) },
    { key: 'custom_string_5', label: getCustomFieldLabel('custom_string_5', currentWorkspace) },
    { key: 'custom_string_6', label: getCustomFieldLabel('custom_string_6', currentWorkspace) },
    { key: 'custom_string_7', label: getCustomFieldLabel('custom_string_7', currentWorkspace) },
    { key: 'custom_string_8', label: getCustomFieldLabel('custom_string_8', currentWorkspace) },
    { key: 'custom_string_9', label: getCustomFieldLabel('custom_string_9', currentWorkspace) },
    { key: 'custom_string_10', label: getCustomFieldLabel('custom_string_10', currentWorkspace) },
    { key: 'custom_string_11', label: getCustomFieldLabel('custom_string_11', currentWorkspace) },
    { key: 'custom_string_12', label: getCustomFieldLabel('custom_string_12', currentWorkspace) },
    { key: 'custom_string_13', label: getCustomFieldLabel('custom_string_13', currentWorkspace) },
    { key: 'custom_string_14', label: getCustomFieldLabel('custom_string_14', currentWorkspace) },
    { key: 'custom_string_15', label: getCustomFieldLabel('custom_string_15', currentWorkspace) },
    { key: 'custom_number_1', label: getCustomFieldLabel('custom_number_1', currentWorkspace) },
    { key: 'custom_number_2', label: getCustomFieldLabel('custom_number_2', currentWorkspace) },
    { key: 'custom_number_3', label: getCustomFieldLabel('custom_number_3', currentWorkspace) },
    { key: 'custom_number_4', label: getCustomFieldLabel('custom_number_4', currentWorkspace) },
    { key: 'custom_number_5', label: getCustomFieldLabel('custom_number_5', currentWorkspace) },
    { key: 'custom_number_6', label: getCustomFieldLabel('custom_number_6', currentWorkspace) },
    { key: 'custom_number_7', label: getCustomFieldLabel('custom_number_7', currentWorkspace) },
    { key: 'custom_number_8', label: getCustomFieldLabel('custom_number_8', currentWorkspace) },
    { key: 'custom_number_9', label: getCustomFieldLabel('custom_number_9', currentWorkspace) },
    { key: 'custom_number_10', label: getCustomFieldLabel('custom_number_10', currentWorkspace) },
    { key: 'custom_number_11', label: getCustomFieldLabel('custom_number_11', currentWorkspace) },
    { key: 'custom_number_12', label: getCustomFieldLabel('custom_number_12', currentWorkspace) },
    { key: 'custom_number_13', label: getCustomFieldLabel('custom_number_13', currentWorkspace) },
    { key: 'custom_number_14', label: getCustomFieldLabel('custom_number_14', currentWorkspace) },
    { key: 'custom_number_15', label: getCustomFieldLabel('custom_number_15', currentWorkspace) },
    { key: 'custom_datetime_1', label: getCustomFieldLabel('custom_datetime_1', currentWorkspace) },
    { key: 'custom_datetime_2', label: getCustomFieldLabel('custom_datetime_2', currentWorkspace) },
    { key: 'custom_datetime_3', label: getCustomFieldLabel('custom_datetime_3', currentWorkspace) },
    { key: 'custom_datetime_4', label: getCustomFieldLabel('custom_datetime_4', currentWorkspace) },
    { key: 'custom_datetime_5', label: getCustomFieldLabel('custom_datetime_5', currentWorkspace) },
    { key: 'custom_datetime_6', label: getCustomFieldLabel('custom_datetime_6', currentWorkspace) },
    { key: 'custom_datetime_7', label: getCustomFieldLabel('custom_datetime_7', currentWorkspace) },
    { key: 'custom_datetime_8', label: getCustomFieldLabel('custom_datetime_8', currentWorkspace) },
    { key: 'custom_datetime_9', label: getCustomFieldLabel('custom_datetime_9', currentWorkspace) },
    { key: 'custom_datetime_10', label: getCustomFieldLabel('custom_datetime_10', currentWorkspace) },
    { key: 'custom_datetime_11', label: getCustomFieldLabel('custom_datetime_11', currentWorkspace) },
    { key: 'custom_datetime_12', label: getCustomFieldLabel('custom_datetime_12', currentWorkspace) },
    { key: 'custom_datetime_13', label: getCustomFieldLabel('custom_datetime_13', currentWorkspace) },
    { key: 'custom_datetime_14', label: getCustomFieldLabel('custom_datetime_14', currentWorkspace) },
    { key: 'custom_datetime_15', label: getCustomFieldLabel('custom_datetime_15', currentWorkspace) },
    { key: 'custom_json_1', label: getCustomFieldLabel('custom_json_1', currentWorkspace) },
    { key: 'custom_json_2', label: getCustomFieldLabel('custom_json_2', currentWorkspace) },
    { key: 'custom_json_3', label: getCustomFieldLabel('custom_json_3', currentWorkspace) },
    { key: 'custom_json_4', label: getCustomFieldLabel('custom_json_4', currentWorkspace) },
    { key: 'custom_json_5', label: getCustomFieldLabel('custom_json_5', currentWorkspace) }
  ]
}
