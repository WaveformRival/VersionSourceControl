import { describe, expect, it } from 'vitest'

import type { AuthProbeResult, AuthServer, CertInfo, User } from '../api/types'
import {
  changedServer,
  groupFingerprint,
  isTrustWord,
  passwordProblem,
  stepAfterLogin,
  stepAfterProbe,
} from './flow'

const probe = (cert: Partial<CertInfo>): AuthProbeResult => ({
  server_info: {
    product: 'AVCS',
    version: '1.0.0',
    api_version: 1,
    min_client_version: '1.0.0',
    server_id: 'id',
    server_name: 'Studio',
    time: '2026-12-16T10:00:00Z',
  },
  cert: {
    fingerprint: 'AB:CD',
    subject: 'CN=vcs',
    not_after: '2027-12-16T10:00:00Z',
    trusted: false,
    ...cert,
  },
})

describe('onboarding', () => {
  // D2: a self-signed certificate is confirmed by the person before the login.
  it('asks about an untrusted certificate and goes to the login with a trusted one', () => {
    expect(stepAfterProbe('vcs', probe({})).name).toBe('trust')
    expect(stepAfterProbe('vcs', probe({ trusted: true })).name).toBe('login')
  })

  it('treats a certificate that differs from the pinned one as an alarm', () => {
    expect(stepAfterProbe('vcs', probe({ pinned_fingerprint: 'EF:01' })).name).toBe('changed')
  })

  // D3: the first login requires a new password.
  it('requires a new password when the server says so', () => {
    const user = { must_change_password: true } as User
    const at = { url: 'vcs', serverId: 'id' }
    expect(stepAfterLogin(at, user, 'old')).toEqual({
      name: 'password',
      url: 'vcs',
      serverId: 'id',
      oldPassword: 'old',
    })
    expect(stepAfterLogin(at, { ...user, must_change_password: false }, 'old').name).toBe('done')
  })

  it('accepts a new password of 8 characters typed twice', () => {
    expect(passwordProblem('1234567', '1234567')).toBe('short')
    expect(passwordProblem('12345678', '12345679')).toBe('mismatch')
    expect(passwordProblem('пароль12', 'пароль12')).toBeNull()
  })

  it('shows the fingerprint in groups of 4', () => {
    expect(groupFingerprint('AB:CD:EF:01:23:45')).toBe('ABCD EF01 2345')
    expect(groupFingerprint('abcdef')).toBe('ABCD EF')
  })

  it('trusts a changed certificate only after the exact word', () => {
    expect(isTrustWord(' ДОВЕРЯЮ ')).toBe(true)
    expect(isTrustWord('доверяю')).toBe(false)
    expect(isTrustWord('ДОВЕРЯ')).toBe(false)
  })

  it('finds the server whose certificate changed', () => {
    const server = (url: string, state: AuthServer['state']) => ({ url, state }) as AuthServer
    const list = [server('a', 'online'), server('b', 'cert_changed')]
    expect(changedServer(list, new Set())?.url).toBe('b')
    expect(changedServer(list, new Set(['b']))).toBeUndefined()
  })
})
