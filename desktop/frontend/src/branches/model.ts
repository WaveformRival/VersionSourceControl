// The input of «+ Новая ветка» (05 §10).

/** The number of a commit typed by hand: undefined for the current head, null when it is not one. */
export function parseCommit(text: string): number | undefined | null {
  const trimmed = text.trim().replace(/^#/, '')
  if (trimmed === '') return undefined
  const id = Number(trimmed)
  return /^\d+$/.test(trimmed) && Number.isSafeInteger(id) && id > 0 ? id : null
}

/** The server checks the name itself; only an empty one is not sent. */
export const canCreate = (name: string, commit: string) =>
  name.trim() !== '' && parseCommit(commit) !== null
