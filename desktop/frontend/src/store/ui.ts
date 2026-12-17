// The settings of the window from desktop.json and their effect (05 §13).
import { create } from 'zustand'

import { SystemService } from '../../bindings/avcs/desktop/services'
import type { UISettings } from '../../bindings/avcs/desktop/services'
import i18n from '../i18n'
import { isDark, resolveLanguage } from '../settings/model'

const systemDark = () => window.matchMedia('(prefers-color-scheme: dark)')

function apply(settings: UISettings) {
  const language = resolveLanguage(settings.language, navigator.language)
  if (i18n.language !== language) void i18n.changeLanguage(language)
  document.documentElement.lang = language
  const dark = isDark(settings.theme, systemDark().matches)
  document.documentElement.classList.toggle('dark', dark)
  // The native parts: lists of select, scroll bars.
  document.documentElement.style.colorScheme = dark ? 'dark' : 'light'
}

interface UIState {
  settings: UISettings
  load: () => Promise<void>
  save: (patch: Partial<UISettings>) => Promise<void>
}

export const useUI = create<UIState>((set, get) => ({
  settings: { language: '', theme: 'system', minimize_to_tray: true },
  load: async () => {
    const settings = await SystemService.UISettings()
    set({ settings })
    apply(settings)
  },
  save: async (patch) => {
    const settings = { ...get().settings, ...patch }
    await SystemService.SaveUISettings(settings)
    set({ settings })
    apply(settings)
  },
}))

/** Applies the settings at the start and when the theme of the system changes. */
export function startUI(): () => void {
  const onChange = () => apply(useUI.getState().settings)
  const media = systemDark()
  media.addEventListener('change', onChange)
  onChange()
  // Without the file the defaults stay.
  useUI.getState().load().catch(console.error)
  return () => media.removeEventListener('change', onChange)
}
