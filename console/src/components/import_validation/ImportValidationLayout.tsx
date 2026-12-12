import { Link, Outlet, useLinkProps, useParams } from '@tanstack/react-router'
import { Button } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { Plus } from 'lucide-react'
import { ValidatorStatusChip } from './ValidatorStatusChip'
import { HISTORY_LIMIT, useImportJobs } from './hooks'

/**
 * The Import and validation area: one header (the validator chip and the Import contacts button
 * stay on every tab) over three tabs. The tabs are routes, so each has its own address; the page
 * under them is whatever the route puts in the Outlet.
 */
export function ImportValidationLayout() {
  const { t } = useLingui()
  const { workspaceId } = useParams({ from: '/console/workspace/$workspaceId' })
  const { data: jobs } = useImportJobs(workspaceId)
  const newImport = useLinkProps({
    to: '/console/workspace/$workspaceId/contacts/import/new',
    params: { workspaceId }
  })

  const count = jobs ? (jobs.length >= HISTORY_LIMIT ? `${HISTORY_LIMIT}+` : String(jobs.length)) : null
  const tabClass =
    'flex items-center gap-1.5 border-0 border-b border-solid py-3 text-sm leading-[22px] no-underline'
  const activeProps = {
    className: '!border-b-2 !border-[#7763f1] !font-medium !text-[#7763f1] hover:!text-[#7763f1]',
    'aria-current': 'page' as const
  }
  const inactiveProps = {
    className: 'border-[#f0f0f0] !font-normal !text-[#1e1e1e] hover:!text-[#1e1e1e]'
  }

  return (
    <div className="flex flex-col gap-4" data-testid="import-validation-area">
      <div className="flex flex-col gap-3 md:flex-row md:items-center md:justify-between">
        <div className="flex flex-col gap-1.5">
          <h1 className="!m-0 !text-2xl !leading-8 font-medium text-[#1e1e1e]">
            {t`Import and validation`}
          </h1>
          <p className="!m-0 max-w-[640px] text-sm leading-[22px] text-[#5f6775]">
            {t`Add contacts from a file. Cold imports check addresses before they go into a list, except at a provider whose checks are off.`}
          </p>
        </div>
        <div className="flex flex-col items-start gap-3 md:flex-row md:items-center">
          <ValidatorStatusChip workspaceId={workspaceId} />
          <Button
            type="primary"
            icon={<Plus aria-hidden size={14} strokeWidth={2} />}
            href={newImport.href}
            onClick={(event) => {
              newImport.onClick?.(event as never)
            }}
            data-testid="import-contacts-button"
          >
            {t`Import contacts`}
          </Button>
        </div>
      </div>

      <nav
        aria-label={t`Import and validation sections`}
        className="flex items-end gap-8 border-0 border-b border-solid border-[#f0f0f0]"
      >
        <Link
          to="/console/workspace/$workspaceId/contacts/import"
          params={{ workspaceId }}
          activeOptions={{ exact: true }}
          className={tabClass}
          activeProps={activeProps}
          inactiveProps={inactiveProps}
          data-testid="tab-imports"
        >
          {t`Imports`}
          {count ? (
            <span className="inline-flex h-[18px] items-center rounded-[9px] bg-[#f3f4f6] px-1.5 text-xs font-normal leading-[18px] text-[#4b5563]">
              {count}
            </span>
          ) : null}
        </Link>
        <Link
          to="/console/workspace/$workspaceId/contacts/import/check"
          params={{ workspaceId }}
          className={tabClass}
          activeProps={activeProps}
          inactiveProps={inactiveProps}
          data-testid="tab-check"
        >
          {t`Check a list`}
        </Link>
        <Link
          to="/console/workspace/$workspaceId/contacts/import/status"
          params={{ workspaceId }}
          className={tabClass}
          activeProps={activeProps}
          inactiveProps={inactiveProps}
          data-testid="tab-status"
        >
          {t`Validation status`}
        </Link>
      </nav>

      <Outlet />
    </div>
  )
}
