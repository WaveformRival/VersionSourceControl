import { create } from 'zustand'

import type { Progress } from '../api/types'

export interface RunningOp extends Progress {
  /** Bytes per second, 0 while unknown. */
  speed: number
  /** The report that the speed is measured from. */
  sample: { at: number; bytes: number; stage: string }
}

interface OpsState {
  ops: Record<string, RunningOp>
  progress: (progress: Progress, now?: number) => void
  finished: (opId: string) => void
  clear: () => void
}

export const useOps = create<OpsState>((set) => ({
  ops: {},
  progress: (progress, now = Date.now()) =>
    set(({ ops }) => {
      const prev = ops[progress.op_id]
      let speed = prev?.speed ?? 0
      let sample = prev?.sample
      if (!sample || sample.stage !== progress.stage) {
        speed = 0
        sample = { at: now, bytes: progress.bytes_done, stage: progress.stage }
      } else if (now - sample.at >= 1000) {
        // At most once a second, so that the number stays readable.
        speed = Math.max(0, ((progress.bytes_done - sample.bytes) * 1000) / (now - sample.at))
        sample = { at: now, bytes: progress.bytes_done, stage: progress.stage }
      }
      return { ops: { ...ops, [progress.op_id]: { ...progress, speed, sample } } }
    }),
  finished: (opId) =>
    set(({ ops }) => {
      const rest = { ...ops }
      delete rest[opId]
      return { ops: rest }
    }),
  clear: () => set({ ops: {} }),
}))
