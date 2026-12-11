import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, it, expect } from 'vitest'
import { OUTER_APP_CONTENT_CLASS, isAutomationsPath, outerAppContentClass } from './outerAppScope'

const WS = '/console/workspace/ws1'

describe('isAutomationsPath', () => {
  it('is true on the automations list and anything under it', () => {
    for (const path of [
      `${WS}/automations`,
      `${WS}/automations/`,
      `${WS}/automations/auto-123`,
      `${WS}/automations/auto-123/edit`,
      `${WS}/automations?status=live`
    ]) {
      expect(isAutomationsPath(path), path).toBe(true)
    }
  })

  it('is false on every other page, including ones that merely contain the word', () => {
    for (const path of [
      `${WS}`,
      `${WS}/`,
      `${WS}/contacts`,
      `${WS}/lists`,
      `${WS}/broadcasts`,
      `${WS}/templates`,
      `${WS}/logs`,
      `${WS}/deliverability`,
      `${WS}/settings/team`,
      `${WS}/settings/sending-rules`,
      `${WS}/transactional-notifications`,
      `${WS}/web-analytics/dashboard`,
      `${WS}/blog`,
      `${WS}/file-manager`,
      '/console/workspace/my-automations-ws/contacts',
      `${WS}/contacts/automationsish`
    ]) {
      expect(isAutomationsPath(path), path).toBe(false)
    }
  })
})

describe('outerAppContentClass', () => {
  it('marks the outer pages and leaves the automations routes unmarked', () => {
    expect(outerAppContentClass(`${WS}/contacts`)).toBe(OUTER_APP_CONTENT_CLASS)
    expect(outerAppContentClass(`${WS}/settings/team`)).toBe(OUTER_APP_CONTENT_CLASS)
    expect(outerAppContentClass(`${WS}/automations`)).toBeUndefined()
    expect(outerAppContentClass(`${WS}/automations/auto-123`)).toBeUndefined()
  })
})

// The stylesheet is the other half of the scope: a rule on `.ant-table-content` that is not under a
// scope class would reach every table in the console, the automations list included. Read the file
// that ships and refuse any such selector that is not.
describe('src/index.css table-scroll rules', () => {
  const css = readFileSync(join(import.meta.dirname, '..', 'index.css'), 'utf8').replace(
    /\/\*[\s\S]*?\*\//g,
    ''
  )
  const selectors = Array.from(css.matchAll(/([^{}]+)\{/g)).map((match) => match[1].trim())
  const tableContentSelectors = selectors
    .flatMap((group) => group.split(','))
    .map((selector) => selector.trim())
    .filter((selector) => selector.includes('.ant-table-content'))

  it('has the rules this check exists for', () => {
    // A parser that found nothing would pass the next test for the wrong reason.
    expect(tableContentSelectors.length).toBeGreaterThanOrEqual(2)
    expect(tableContentSelectors).toContain(
      `.${OUTER_APP_CONTENT_CLASS} .ant-table-wrapper .ant-table-content`
    )
  })

  it('never matches a table content box outside a page-specific or outer-app scope', () => {
    const scoped = tableContentSelectors.filter(
      (selector) =>
        selector.startsWith(`.${OUTER_APP_CONTENT_CLASS} `) || selector.startsWith('.contacts-table ')
    )
    expect(tableContentSelectors.filter((selector) => !scoped.includes(selector))).toEqual([])
  })
})
