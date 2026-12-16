import i18next from 'i18next'
import { expect, test } from 'vitest'

import codes from '../../../../pkg/rpcproto/testdata/rpc/error_codes.json'
import en from '../i18n/en.json'
import ru from '../i18n/ru.json'
import { errorText, toAgentError, toServerError } from './errors'

test('every code of the server and of the agent has a text', () => {
  for (const [language, dictionary] of Object.entries({ ru, en })) {
    const missing = codes.filter((code) => !(code in dictionary.errors))
    expect(missing, language).toEqual([])
  }
})

test('both languages have the same keys', () => {
  const keys = (value: object, prefix = ''): string[] =>
    Object.entries(value).flatMap(([k, v]) =>
      typeof v === 'string' ? [prefix + k] : keys(v as object, `${prefix}${k}.`),
    )
  // The languages have different forms of the plural.
  const base = (all: string[]) =>
    [...new Set(all.map((k) => k.replace(/_(one|few|many|other)$/, '')))].sort()
  expect(base(keys(en))).toEqual(base(keys(ru)))
})

test('the error of a call is read and translated', async () => {
  const i18n = i18next.createInstance()
  await i18n.init({ lng: 'ru', resources: { ru: { translation: ru } } })

  const error = toAgentError(
    new Error('{"code":"WORKSPACE_BUSY","message":"busy","details":{"op_id":"1"}}'),
  )
  expect(error.details).toEqual({ op_id: '1' })
  expect(errorText(i18n.t, error)).toBe(ru.errors.WORKSPACE_BUSY)

  const unknown = toAgentError(new Error('{"code":"NEW_CODE","message":"text of the agent"}'))
  expect(errorText(i18n.t, unknown)).toBe('text of the agent')
  expect(toAgentError(new Error('plain')).code).toBe('INTERNAL')
})

test('the pause after too many attempts is told in minutes', async () => {
  const i18n = i18next.createInstance()
  await i18n.init({ lng: 'ru', resources: { ru: { translation: ru } } })
  const error = toAgentError(
    new Error('{"code":"RATE_LIMITED","message":"wait","details":{"retry_after_sec":841}}'),
  )
  expect(errorText(i18n.t, error)).toBe('Слишком много попыток, повторите через 15 мин')
})

test('a refusal of the server is read from the body of server.call', () => {
  const body = { error: { code: 'ALREADY_EXISTS', message: 'exists', details: {} } }
  expect(toServerError({ status: 409, body }).code).toBe('ALREADY_EXISTS')
  expect(toServerError({ status: 502, body: 'bad gateway' }).code).toBe('INTERNAL')
})
