// The steps of the connection to a server (05 §3), free of the UI.
import type { AuthProbeResult, AuthServer, CertInfo, User } from '../api/types'

export type Step =
  | { name: 'address' }
  | { name: 'trust' | 'changed'; url: string; serverId: string; cert: CertInfo }
  | { name: 'login'; url: string; serverId: string }
  | { name: 'password'; url: string; serverId: string; oldPassword: string }
  | { name: 'done'; serverId: string }

/** A changed certificate never gets the ordinary "trust" question. */
export function stepAfterProbe(url: string, probe: AuthProbeResult): Step {
  const serverId = probe.server_info.server_id
  if (probe.cert.trusted) return { name: 'login', url, serverId }
  const name = probe.cert.pinned_fingerprint ? 'changed' : 'trust'
  return { name, url, serverId, cert: probe.cert }
}

export function stepAfterLogin(
  { url, serverId }: { url: string; serverId: string },
  user: User,
  password: string,
): Step {
  if (user.must_change_password) return { name: 'password', url, serverId, oldPassword: password }
  return { name: 'done', serverId }
}

export const minPasswordLength = 8

export function passwordProblem(password: string, repeat: string): 'short' | 'mismatch' | null {
  if ([...password].length < minPasswordLength) return 'short'
  return password === repeat ? null : 'mismatch'
}

/** The fingerprint in groups of 4, as people compare it: "AB12 CD34 …". */
export function groupFingerprint(fingerprint: string): string {
  const hex = fingerprint.replace(/[\s:-]/g, '').toUpperCase()
  return hex.match(/.{1,4}/g)?.join(' ') ?? ''
}

/** The word that has to be typed to trust a changed certificate, in every language. */
export const trustWord = 'ДОВЕРЯЮ'

export const isTrustWord = (typed: string) => typed.trim() === trustWord

/** The first server with a changed certificate that the person has not put off. */
export function changedServer(
  servers: readonly AuthServer[],
  dismissed: ReadonlySet<string>,
): AuthServer | undefined {
  return servers.find((s) => s.state === 'cert_changed' && !dismissed.has(s.url))
}
