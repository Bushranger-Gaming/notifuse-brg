import { describe, it, expect } from 'vitest'
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'

// The console shows every date in the workspace's timezone (lib/workspaceTimezone.ts), and the
// browser's zone is only the fallback for a workspace that has none. A page that read the
// browser's zone itself would quietly bring back the bug this guards: a dashboard and its
// timezone picker opening on the browser's zone (Europe/Malta) while the workspace is set to
// Australia/Brisbane. tsc cannot see it, because reading the browser's zone is valid code.
const SRC = join(__dirname, '..')

function sourceFiles(dir: string): string[] {
  return readdirSync(dir).flatMap((name) => {
    const path = join(dir, name)
    if (statSync(path).isDirectory()) return name === '__tests__' ? [] : sourceFiles(path)
    return /\.(ts|tsx)$/.test(name) && !/\.test\.(ts|tsx)$/.test(name) ? [path] : []
  })
}

const rel = (file: string) => relative(SRC, file).split('\\').join('/')

// Where reading the browser's zone is the intended behaviour:
// - the helper that owns the fallback;
// - the screens that create a workspace, which has no timezone yet, so its first setting is the
//   zone of the person creating it.
const MAY_READ_THE_BROWSER_ZONE = [
  'lib/timezoneNormalizer.ts',
  'lib/workspaceTimezone.ts',
  'pages/CreateWorkspacePage.tsx',
  'pages/SetupWizard.tsx'
]

describe('timezone defaults', () => {
  it('reads the browser timezone only where a workspace has none to give', () => {
    const offenders = sourceFiles(SRC)
      .filter((file) => !MAY_READ_THE_BROWSER_ZONE.includes(rel(file)))
      .filter((file) =>
        /getBrowserTimezone\s*\(|\.tz\.guess\s*\(|resolvedOptions\s*\(\s*\)\s*\.timeZone/.test(
          readFileSync(file, 'utf8')
        )
      )
      .map(rel)
    expect(offenders).toEqual([])
  })

  it('names the files it allows, so a rename cannot leave the guard checking nothing', () => {
    for (const allowed of MAY_READ_THE_BROWSER_ZONE) {
      expect(sourceFiles(SRC).map(rel)).toContain(allowed)
    }
  })
})
