import { expect, test } from 'vitest'

import source from '../../../../pkg/core/lockpolicy/lockpolicy.go?raw'
import type { AuthServer, Repo, Role } from '../api/types'
import {
  adminServers,
  defaultLockable,
  diskLow,
  formatUptime,
  gbFromMb,
  generatePassword,
  mbFromGb,
  parsePatterns,
  passwordAlphabet,
} from './model'

test('the default patterns are the ones of the server', () => {
  const list = /DefaultLockable = "([^"]+)"/.exec(source)?.[1]
  expect(defaultLockable.join(' ')).toBe(list)
})

test('a generated password has 12 characters of the alphabet', () => {
  const password = generatePassword()
  expect(password).toHaveLength(12)
  for (const c of password) expect(passwordAlphabet).toContain(c)
  expect(generatePassword()).not.toBe(password)
})

test('a byte past the last full round of the alphabet is not used', () => {
  let call = 0
  const password = generatePassword((bytes) => bytes.fill(call++ === 0 ? 255 : 1))
  expect(password).toBe('B'.repeat(12))
})

test('patterns are lines without the empty ones', () => {
  expect(parsePatterns(' *.uasset \r\n\n*.umap\n')).toEqual(['*.uasset', '*.umap'])
})

test('the size is shown in gigabytes and sent in megabytes', () => {
  expect(gbFromMb(51200)).toBe(50)
  expect(mbFromGb('50')).toBe(51200)
  expect(mbFromGb('1,5')).toBe(1536)
  expect(mbFromGb('0')).toBeNull()
  expect(mbFromGb('many')).toBeNull()
})

test('a disk is low below a tenth of free space', () => {
  expect(diskLow({ disk_free_bytes: 9, disk_total_bytes: 100 })).toBe(true)
  expect(diskLow({ disk_free_bytes: 10, disk_total_bytes: 100 })).toBe(false)
  expect(diskLow({ disk_free_bytes: 0, disk_total_bytes: 0 })).toBe(false)
})

test('the uptime is split into days, hours and minutes', () => {
  expect(formatUptime(90_061)).toEqual({ days: 1, hours: 1, minutes: 1 })
})

test('a server is administered by its admin or a maintainer of a repository', () => {
  const server = (url: string, isAdmin: boolean | null): AuthServer => ({
    url,
    name: '',
    server_id: url,
    login: 'u',
    state: 'online',
    user:
      isAdmin === null
        ? null
        : {
            id: 1,
            login: 'u',
            display_name: 'U',
            email: '',
            is_admin: isAdmin,
            disabled: false,
            must_change_password: false,
            created_at: '',
          },
  })
  const repo = (role: Role) => ({ my_role: role }) as Repo
  const found = adminServers(
    [server('a', true), server('b', false), server('c', false), server('d', null)],
    [undefined, [repo('writer'), repo('maintainer')], [repo('writer')], [repo('admin')]],
  )
  expect(found.map((s) => [s.url, s.isAdmin])).toEqual([
    ['a', true],
    ['b', false],
  ])
})
