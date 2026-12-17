// «Настройки» (05 §13): of the window in desktop.json, of the agent in the agent.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { type FormEvent, type ReactNode, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { SystemService } from '../../bindings/avcs/desktop/services'
import { call, serverCall } from '../api/agent'
import { errorText, toAgentError } from '../api/errors'
import { useServers } from '../api/hooks'
import { keys } from '../api/keys'
import type { ServerInfo, Settings as AgentSettings, SettingsPatch } from '../api/types'
import { Check, Loading } from '../components/admin/common'
import { Button } from '../components/ui/button'
import { Field, inputClass } from '../components/ui/field'
import { cn } from '../lib/utils'
import { limits, parseSetting, type NumberSetting } from '../settings/model'
import { useUI } from '../store/ui'

const message = (error: unknown) => (error instanceof Error ? error.message : String(error))

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="max-w-md space-y-2">
      <h2 className="font-semibold">{title}</h2>
      {children}
    </section>
  )
}

function Select({
  label,
  value,
  options,
  onChange,
}: {
  label: string
  value: string
  options: [string, string][]
  onChange: (value: string) => void
}) {
  return (
    <label className="block space-y-1 text-sm font-medium">
      {label}
      <select
        className={cn(inputClass, 'block')}
        value={value}
        onChange={(e) => onChange(e.target.value)}
      >
        {options.map(([v, name]) => (
          <option key={v} value={v}>
            {name}
          </option>
        ))}
      </select>
    </label>
  )
}

function Window() {
  const { t } = useTranslation()
  const { settings, save } = useUI()
  const change = (patch: Parameters<typeof save>[0]) =>
    save(patch).catch((error: unknown) => toast.error(message(error)))
  return (
    <Section title={t('settings.window')}>
      <Select
        label={t('settings.language')}
        value={settings.language}
        // The names of the languages are not translated.
        options={[
          ['', t('settings.system')],
          ['ru', 'Русский'],
          ['en', 'English'],
        ]}
        onChange={(language) => void change({ language })}
      />
      <Select
        label={t('settings.theme')}
        value={settings.theme}
        options={[
          ['system', t('settings.system')],
          ['light', t('settings.light')],
          ['dark', t('settings.dark')],
        ]}
        onChange={(theme) => void change({ theme })}
      />
      <Check
        label={t('settings.tray')}
        checked={settings.minimize_to_tray}
        onChange={(e) => void change({ minimize_to_tray: e.target.checked })}
      />
    </Section>
  )
}

const numbers = Object.keys(limits) as NumberSetting[]

function AgentForm({
  settings,
  save,
  pending,
}: {
  settings: AgentSettings
  save: (patch: SettingsPatch) => void
  pending: boolean
}) {
  const { t } = useTranslation()
  const [texts, setTexts] = useState(() => ({
    transfer_parallelism: String(settings.transfer_parallelism),
    bandwidth_limit_mbps: String(settings.bandwidth_limit_mbps),
    full_rescan_minutes: String(settings.full_rescan_minutes),
  }))
  const parsed = numbers.map((n) => [n, parseSetting(n, texts[n])] as const)
  const valid = parsed.every(([, value]) => value !== null)
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (valid) save(Object.fromEntries(parsed) as SettingsPatch)
  }
  return (
    <>
      <Check
        label={t('settings.autostart')}
        checked={settings.autostart}
        onChange={(e) => save({ autostart: e.target.checked })}
      />
      <Check
        label={t('settings.notifications')}
        checked={settings.notifications}
        onChange={(e) => save({ notifications: e.target.checked })}
      />
      <form className="space-y-2" onSubmit={submit} noValidate>
        {numbers.map((n) => (
          <Field
            key={n}
            label={t(`settings.${n}`)}
            type="number"
            {...limits[n]}
            value={texts[n]}
            aria-invalid={parseSetting(n, texts[n]) === null}
            onChange={(e) => setTexts((old) => ({ ...old, [n]: e.target.value }))}
          />
        ))}
        <Button type="submit" size="sm" disabled={!valid || pending}>
          {t('admin.save')}
        </Button>
      </form>
    </>
  )
}

function Agent() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const settings = useQuery({
    queryKey: keys.agentSettings,
    queryFn: () => call<AgentSettings>('agent.settings.get'),
  })
  const save = useMutation({
    mutationFn: (patch: SettingsPatch) => call<AgentSettings>('agent.settings.set', patch),
    onSuccess: (data) => queryClient.setQueryData(keys.agentSettings, data),
    onError: (error) => toast.error(errorText(t, toAgentError(error))),
  })
  const diagnostics = useMutation({
    mutationFn: async () => {
      const dest = await SystemService.PickSaveFile('avcs-diagnostics.zip')
      if (!dest) return undefined
      return call<{ written_path: string }>('agent.diagnostics', { dest_path: dest })
    },
    onSuccess: (result) => {
      if (result) toast.success(t('settings.diagnosticsDone', { path: result.written_path }))
    },
    onError: (error) => toast.error(errorText(t, toAgentError(error))),
  })
  return (
    <Section title={t('settings.agent')}>
      {settings.data ? (
        <AgentForm settings={settings.data} save={save.mutate} pending={save.isPending} />
      ) : (
        <Loading error={settings.error} />
      )}
      <Button
        variant="outline"
        size="sm"
        disabled={diagnostics.isPending}
        onClick={() => diagnostics.mutate()}
      >
        {t('settings.diagnostics')}
      </Button>
    </Section>
  )
}

function About() {
  const { t } = useTranslation()
  const info = useQuery({ queryKey: keys.appInfo, queryFn: () => SystemService.AppInfo() })
  const servers = useServers().data?.servers ?? []
  return (
    <Section title={t('settings.about')}>
      <p>{t('settings.desktopVersion', { version: info.data?.desktop_version ?? '…' })}</p>
      <p>{t('settings.agentVersion', { version: info.data?.agent_version || '—' })}</p>
      {servers.map((s) => (
        <ServerVersion key={s.url} url={s.url} name={s.name || s.url} />
      ))}
    </Section>
  )
}

function ServerVersion({ url, name }: { url: string; name: string }) {
  const { t } = useTranslation()
  const info = useQuery({
    queryKey: keys.serverInfo(url),
    queryFn: () => serverCall<ServerInfo>(url, 'GET', '/api/v1/server/info'),
  })
  return <p>{t('settings.serverVersion', { name, version: info.data?.version ?? '—' })}</p>
}

export function Settings() {
  const { t } = useTranslation()
  return (
    <div className="h-full space-y-6 overflow-auto p-6">
      <h1 className="text-lg font-semibold">{t('pages.settings')}</h1>
      <Window />
      <Agent />
      <About />
    </div>
  )
}
