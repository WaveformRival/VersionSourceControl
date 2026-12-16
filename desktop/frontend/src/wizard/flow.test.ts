import { describe, expect, it } from 'vitest'

import type { AdoptPreviewResult, AuthServer, Repo, WorkspaceInfo } from '../api/types'
import { copyAt, filterRepos, isEmptyBranch, isUsable } from './flow'

const server = (state: AuthServer['state'], mustChange = false) =>
  ({ state, user: { must_change_password: mustChange } }) as AuthServer

const preview = (part: Partial<AdoptPreviewResult>): AdoptPreviewResult => ({
  matching: 0,
  differing: 0,
  local_only: 0,
  server_only: 0,
  upload_bytes_estimate: 0,
  ...part,
})

describe('the wizard of a working copy', () => {
  it('offers only the servers that can be asked', () => {
    expect(isUsable(server('online'))).toBe(true)
    expect(isUsable(server('offline'))).toBe(true)
    expect(isUsable(server('auth_required'))).toBe(false)
    expect(isUsable(server('cert_changed'))).toBe(false)
    expect(isUsable(server('online', true))).toBe(false)
    expect(isUsable({ state: 'online', user: null } as AuthServer)).toBe(false)
  })

  it('searches the repositories by name and description', () => {
    const repos = [
      { name: 'villa', description: 'Сочи' },
      { name: 'office', description: '' },
    ] as Repo[]
    expect(filterRepos(repos, ' СОЧ ').map((r) => r.name)).toEqual(['villa'])
    expect(filterRepos(repos, '')).toHaveLength(2)
  })

  // D5: the first commit is suggested only when the server has no files.
  it('knows an empty branch from the preview', () => {
    expect(isEmptyBranch(preview({ local_only: 5 }))).toBe(true)
    expect(isEmptyBranch(preview({ server_only: 1 }))).toBe(false)
    expect(isEmptyBranch(preview({ matching: 1 }))).toBe(false)
  })

  // D4: a canceled clone leaves a working copy that has to be found.
  it('finds the working copy of a folder however it is written', () => {
    const list = [{ root_path: 'D:\\Projects\\Villa' }] as WorkspaceInfo[]
    expect(copyAt(list, 'd:/projects/villa/')).toBe(list[0])
    expect(copyAt(list, 'D:\\Projects\\Villa2')).toBeUndefined()
  })
})
