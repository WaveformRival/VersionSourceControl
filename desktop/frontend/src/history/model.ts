// What the tab «История» shows and allows (05 §7).
import { format, formatDistanceToNow } from 'date-fns'
import { enUS, ru } from 'date-fns/locale'

import type { Change, Lock } from '../api/types'

const localeOf = (language: string) => (language.startsWith('ru') ? ru : enUS)

export const relativeTime = (iso: string, language: string): string =>
  formatDistanceToNow(new Date(iso), { addSuffix: true, locale: localeOf(language) })

export const exactTime = (iso: string, language: string): string =>
  format(new Date(iso), 'PPpp', { locale: localeOf(language) })

export const firstLine = (message: string): string => message.split('\n', 1)[0].trim()

/** A deletion has no version of the file to open, save or return to. */
export const hasVersion = (change: Change): boolean => change.action !== 'delete'

/** The lock of another user that forbids to change the file. */
export function lockOfOther(path: string, locks: Lock[], login: string): Lock | undefined {
  const key = path.toLowerCase()
  return locks.find((l) => l.path.toLowerCase() === key && l.owner.login !== login)
}

/** The path of a file of the working copy on the disk. */
export const absPath = (root: string, path: string): string =>
  `${root.replace(/[\\/]+$/, '')}\\${path.replaceAll('/', '\\')}`

export const filterChanges = (changes: Change[], filter: string): Change[] => {
  const needle = filter.trim().toLowerCase()
  return needle ? changes.filter((c) => c.path.toLowerCase().includes(needle)) : changes
}
