import { describe, expect, it } from 'vitest'

import { canCreate, parseCommit } from './model'

describe('a new branch', () => {
  it('reads the number of a commit', () => {
    expect(['', ' 12 ', '#7', '0', '-1', '1.5', 'main'].map(parseCommit)).toEqual([
      undefined,
      12,
      7,
      null,
      null,
      null,
      null,
    ])
  })

  it('needs a name and a readable commit', () => {
    expect(canCreate('feature/roof', '')).toBe(true)
    expect(canCreate('  ', '3')).toBe(false)
    expect(canCreate('roof', 'x')).toBe(false)
  })
})
