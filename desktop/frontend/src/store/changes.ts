// What the tabs «Изменения» and «Входящие» keep while another tab or working
// copy is shown.
import { create } from 'zustand'

import type { FailureLine, Grouping } from '../changes/model'

export interface Draft {
  selected: ReadonlySet<string>
  toggled: ReadonlySet<string>
  message: string
  keepLocks: boolean
  /** The paths marked on the tab «Входящие». */
  incoming: ReadonlySet<string>
  /** commit.create or sync.run started here runs. */
  running: boolean
  failure: Failure | null
}

export interface Failure {
  code: string
  text: string
  lines: FailureLine[]
  /** What else to say under the title. */
  note?: string
  /** «Получить и повторить» of OUT_OF_DATE. */
  retry?: () => void
  /** «Забыть коммит» of PENDING_COMMIT (05 §5). */
  forget?: () => void
}

export const emptyDraft: Draft = {
  selected: new Set(),
  toggled: new Set(),
  message: '',
  keepLocks: false,
  incoming: new Set(),
  running: false,
  failure: null,
}

interface ChangesState {
  grouping: Grouping
  drafts: Record<string, Draft>
  setGrouping: (grouping: Grouping) => void
  update: (id: string, change: (draft: Draft) => Partial<Draft>) => void
  select: (id: string, paths: string[], on: boolean) => void
  toggle: (id: string, group: string) => void
}

export const useChangesStore = create<ChangesState>((set, get) => ({
  grouping: 'list',
  drafts: {},
  setGrouping: (grouping) => set({ grouping }),
  update: (id, change) =>
    set(({ drafts }) => {
      const draft = drafts[id] ?? emptyDraft
      return { drafts: { ...drafts, [id]: { ...draft, ...change(draft) } } }
    }),
  select: (id, paths, on) =>
    get().update(id, ({ selected }) => {
      const next = new Set(selected)
      for (const path of paths) {
        if (on) next.add(path)
        else next.delete(path)
      }
      return { selected: next }
    }),
  toggle: (id, group) =>
    get().update(id, ({ toggled }) => {
      const next = new Set(toggled)
      if (!next.delete(group)) next.add(group)
      return { toggled: next }
    }),
}))
