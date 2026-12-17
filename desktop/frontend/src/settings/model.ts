// The rules of «Настройки» (05 §13).

export type Language = 'ru' | 'en'

/** The chosen language, or that of the system: Russian for Russian, else English. */
export function resolveLanguage(chosen: string, system: string): Language {
  if (chosen === 'ru' || chosen === 'en') return chosen
  return system.startsWith('ru') ? 'ru' : 'en'
}

export const isDark = (theme: string, systemDark: boolean) =>
  theme === 'dark' || (theme !== 'light' && systemDark)

/** The numbers of the agent and their limits; max is absent where there is none. */
export const limits = {
  transfer_parallelism: { min: 1, max: 32 },
  bandwidth_limit_mbps: { min: 0 },
  full_rescan_minutes: { min: 1 },
} as const

export type NumberSetting = keyof typeof limits

/** null when the text is not a whole number within the limits. */
export function parseSetting(name: NumberSetting, text: string): number | null {
  const limit: { min: number; max?: number } = limits[name]
  const value = Number(text.trim())
  if (text.trim() === '' || !Number.isInteger(value)) return null
  if (value < limit.min || (limit.max !== undefined && value > limit.max)) return null
  return value
}
