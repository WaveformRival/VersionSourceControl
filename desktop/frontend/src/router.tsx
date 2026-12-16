// The routes of the single window: no addresses and no history, so a store is enough.
import { create } from 'zustand'

export const tabs = ['changes', 'incoming', 'history', 'files', 'locks'] as const
export type Tab = (typeof tabs)[number]

export type Route =
  // path: the file whose history is asked for («История файла»).
  | { page: 'workspace'; id?: string; tab: Tab; path?: string }
  | { page: 'onboarding' | 'settings' | 'admin' | 'unreal' }

export const useRouter = create<{ route: Route; go: (route: Route) => void }>((set) => ({
  route: { page: 'workspace', tab: 'changes' },
  go: (route) => set({ route }),
}))
