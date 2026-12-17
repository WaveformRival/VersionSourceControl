import { expect, test } from 'vitest'

import { isDark, parseSetting, resolveLanguage } from './model'

test('the language is the chosen one, else that of the system', () => {
  expect(resolveLanguage('en', 'ru-RU')).toBe('en')
  expect(resolveLanguage('', 'ru-RU')).toBe('ru')
  expect(resolveLanguage('', 'de-DE')).toBe('en')
})

test('the system decides the theme unless one is chosen', () => {
  expect(isDark('system', true)).toBe(true)
  expect(isDark('system', false)).toBe(false)
  expect(isDark('dark', false)).toBe(true)
  expect(isDark('light', true)).toBe(false)
})

test('a number of the agent is whole and within its limits', () => {
  expect(parseSetting('transfer_parallelism', '32')).toBe(32)
  expect(parseSetting('transfer_parallelism', '33')).toBeNull()
  expect(parseSetting('transfer_parallelism', '0')).toBeNull()
  expect(parseSetting('bandwidth_limit_mbps', '0')).toBe(0)
  expect(parseSetting('bandwidth_limit_mbps', '')).toBeNull()
  expect(parseSetting('full_rescan_minutes', '1.5')).toBeNull()
})
