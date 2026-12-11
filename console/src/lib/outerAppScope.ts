/**
 * The class that marks the outer-app content area, the part of the console that fills in the page
 * between the header and the footer for the pages BRG staff use day to day. The stylesheet hangs
 * the behaviour that outer pages share (src/index.css, "Wide content scrolls inside its own box")
 * off it, so that behaviour never reaches a place that does not carry the class.
 *
 * The automations routes do not carry it: the automations list and the flow builder stay exactly as
 * they were, whatever the outer pages gain.
 */
export const OUTER_APP_CONTENT_CLASS = 'workspace-outer-content'

/** True on the automations list and everything under it, the flow builder and editor included. */
export function isAutomationsPath(pathname: string): boolean {
  return /\/automations(\/|$|\?)/.test(pathname)
}

/** The class for the content area at `pathname`: the marker everywhere except the automations routes. */
export function outerAppContentClass(pathname: string): string | undefined {
  return isAutomationsPath(pathname) ? undefined : OUTER_APP_CONTENT_CLASS
}
