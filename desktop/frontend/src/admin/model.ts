// The rules of the forms of the administration (05 §12). The server checks
// everything again (03 §5, §6); these only spare a round trip.
import type { AdminStatus, AuthServer, Repo, Role } from '../api/types'

export const loginPattern = /^[A-Za-z0-9][A-Za-z0-9._-]{1,31}$/
export const repoNamePattern = /^[a-z0-9][a-z0-9._-]{0,63}$/
export const minPasswordLength = 8

/** A member of a repository has one of these; «admin» is a flag of the user. */
export const memberRoles: Role[] = ['reader', 'writer', 'maintainer']

// Without the look-alikes 0 O 1 l I: the password is dictated or retyped.
export const passwordAlphabet = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnpqrstuvwxyz23456789'

/** A temporary password of 12 characters. */
export function generatePassword(
  random: (bytes: Uint8Array<ArrayBuffer>) => void = (bytes) => void crypto.getRandomValues(bytes),
): string {
  const n = passwordAlphabet.length
  // Bytes past the last full round of the alphabet would favour its beginning.
  const limit = 256 - (256 % n)
  const bytes = new Uint8Array(32)
  let password = ''
  while (password.length < 12) {
    random(bytes)
    for (const b of bytes) {
      if (b < limit && password.length < 12) password += passwordAlphabet.charAt(b % n)
    }
  }
  return password
}

// The copy of DefaultLockable of pkg/core/lockpolicy (02 §8.1); a test compares them.
export const defaultLockable =
  '*.uasset *.umap *.upk *.ubulk *.uexp *.fbx *.obj *.abc *.glb *.usd *.usdc *.usdz *.max *.ma *.mb *.blend *.c4d *.skp *.rvt *.rfa *.3dm *.3ds *.dwg *.psd *.psb *.tif *.tiff *.exr *.hdr *.tga *.png *.jpg *.jpeg *.bmp *.dds *.webp *.mp4 *.mov *.avi *.mkv *.wav *.mp3 *.ogg *.flac *.zip *.7z *.rar *.pdf *.docx *.xlsx *.pptx'.split(
    ' ',
  )

/** The patterns of a textarea: one per line. */
export const parsePatterns = (text: string) =>
  text
    .split('\n')
    .map((line) => line.trim())
    .filter((line) => line !== '')

export const gbFromMb = (mb: number) => Math.round((mb / 1024) * 1000) / 1000

/** null when the text is not a positive number of gigabytes. */
export function mbFromGb(text: string): number | null {
  const gb = Number(text.trim().replace(',', '.'))
  if (!Number.isFinite(gb) || gb <= 0) return null
  return Math.max(1, Math.round(gb * 1024))
}

/** Less than 10 % of the disk of the server is free; false while it is unknown. */
export const diskLow = (s: Pick<AdminStatus, 'disk_free_bytes' | 'disk_total_bytes'>) =>
  s.disk_total_bytes > 0 && s.disk_free_bytes * 10 < s.disk_total_bytes

export interface AdminServer {
  url: string
  name: string
  isAdmin: boolean
  /** The signed in user: an administrator cannot disable himself. */
  userId: number
}

export const manages = (role: Role) => role === 'maintainer' || role === 'admin'

/** The servers that have something to administer for their user (05 §2). */
export function adminServers(servers: AuthServer[], repos: (Repo[] | undefined)[]): AdminServer[] {
  return servers.flatMap((s, i) => {
    if (!s.user) return []
    const isAdmin = s.user.is_admin
    if (!isAdmin && !repos[i]?.some((r) => manages(r.my_role))) return []
    return [{ url: s.url, name: s.name || s.url, isAdmin, userId: s.user.id }]
  })
}

export function formatUptime(seconds: number): { days: number; hours: number; minutes: number } {
  return {
    days: Math.floor(seconds / 86400),
    hours: Math.floor((seconds % 86400) / 3600),
    minutes: Math.floor((seconds % 3600) / 60),
  }
}
