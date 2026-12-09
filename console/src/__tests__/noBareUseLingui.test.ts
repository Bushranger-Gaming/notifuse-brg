import { describe, it, expect } from 'vitest'
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'

// The Lingui macro removes `import { useLingui } from '@lingui/react/macro'` and rewrites
// `const { t } = useLingui()`, but a bare `useLingui()` statement is left behind with its
// import gone: the page then throws "useLingui is not defined" at render (Broadcasts page,
// 9 Dec 2026). tsc cannot see it, because the source does import the name.
function sourceFiles(dir: string): string[] {
  return readdirSync(dir).flatMap((name) => {
    const path = join(dir, name)
    if (statSync(path).isDirectory()) return name === '__tests__' ? [] : sourceFiles(path)
    return /\.(ts|tsx)$/.test(name) && !/\.test\.(ts|tsx)$/.test(name) ? [path] : []
  })
}

describe('Lingui macro usage', () => {
  it('has no bare useLingui() statement the macro would leave unbound', () => {
    const offenders = sourceFiles(join(__dirname, '..')).filter((file) =>
      /^\s*useLingui\(\)\s*;?\s*$/m.test(readFileSync(file, 'utf8'))
    )
    expect(offenders).toEqual([])
  })
})
