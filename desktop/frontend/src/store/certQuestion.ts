// Set while the connection screen asks about a certificate itself, so that the
// alarm of CertGuard does not open a second dialog over it.
import { create } from 'zustand'

export const useCertQuestion = create<{ asking: boolean; set: (asking: boolean) => void }>(
  (set) => ({
    asking: false,
    set: (asking) => set({ asking }),
  }),
)
