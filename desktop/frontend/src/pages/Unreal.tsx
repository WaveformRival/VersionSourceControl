// «Unreal Engine» (05 §11): the engines and the installation of the plugin.
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { UEPluginService } from '../../bindings/avcs/desktop/services'
import { useWorkspaces } from '../api/hooks'
import { keys } from '../api/keys'
import { Loading } from '../components/admin/common'
import { Button } from '../components/ui/button'
import { inputClass } from '../components/ui/field'
import { cn } from '../lib/utils'

const columns = 'grid grid-cols-[4rem_1fr_7rem_7rem_12rem] items-center gap-2'

export function Unreal() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  // The editor is started and closed outside, so the state is asked again.
  const state = useQuery({
    queryKey: keys.engines,
    queryFn: () => UEPluginService.State(),
    refetchInterval: 3000,
  })
  const workspaces = useWorkspaces().data?.workspaces ?? []
  const [workspace, setWorkspace] = useState('')
  const [version, setVersion] = useState('')
  const onError = (error: unknown) =>
    toast.error(error instanceof Error ? error.message : String(error))
  const onSettled = () => queryClient.invalidateQueries({ queryKey: keys.engines })
  const toEngine = useMutation({
    mutationFn: (v: string) => UEPluginService.InstallToEngine(v),
    onSuccess: () => toast.success(t('unreal.installed')),
    onError,
    onSettled,
  })
  const toProject = useMutation({
    mutationFn: (p: { version: string; root: string }) =>
      UEPluginService.InstallToProject(p.version, p.root),
    onSuccess: (path) => toast.success(t('unreal.installedTo', { path })),
    onError,
    onSettled,
  })
  if (!state.data) return <Loading error={state.error} />
  const { editor_running: running } = state.data
  // A slice of Go is typed as nullable.
  const engines = state.data.engines ?? []
  const builds = engines.filter((e) => e.available_version !== '')
  const chosen = builds.find((e) => e.version === version) ?? builds.at(-1)
  const target = workspaces.find((w) => w.id === workspace) ?? workspaces[0]
  return (
    <div className="h-full space-y-6 overflow-auto p-6">
      <h1 className="text-lg font-semibold">{t('pages.unreal')}</h1>
      {running && (
        <p role="alert" className="font-semibold text-red-600">
          {t('unreal.closeEditor')}
        </p>
      )}
      <section className="space-y-2">
        <h2 className="font-semibold">{t('unreal.engines')}</h2>
        {engines.length === 0 ? (
          <p className="text-zinc-500">{t('unreal.noEngines')}</p>
        ) : (
          <>
            <div className={cn(columns, 'text-xs font-semibold text-zinc-500')}>
              <span>{t('unreal.version')}</span>
              <span>{t('unreal.path')}</span>
              <span>{t('unreal.installedVersion')}</span>
              <span>{t('unreal.availableVersion')}</span>
            </div>
            {engines.map((e) => (
              <div key={e.version} className={columns}>
                <span className="font-medium">{e.version}</span>
                <span className="truncate" title={e.path}>
                  {e.path}
                </span>
                <span>{e.installed_version || '—'}</span>
                <span>{e.available_version || '—'}</span>
                <Button
                  size="sm"
                  disabled={running || e.available_version === '' || toEngine.isPending}
                  onClick={() => toEngine.mutate(e.version)}
                >
                  {t(e.installed_version ? 'unreal.update' : 'unreal.install')}
                </Button>
              </div>
            ))}
          </>
        )}
      </section>
      <section className="max-w-md space-y-2">
        <h2 className="font-semibold">{t('unreal.project')}</h2>
        <p className="text-sm text-zinc-500">{t('unreal.projectHint')}</p>
        {!chosen ? (
          <p className="text-zinc-500">{t('unreal.noBuilds')}</p>
        ) : !target ? (
          <p className="text-zinc-500">{t('sidebar.empty')}</p>
        ) : (
          <div className="flex gap-2">
            <select
              aria-label={t('unreal.workspace')}
              className={cn(inputClass, 'min-w-0 flex-1')}
              value={target.id}
              onChange={(e) => setWorkspace(e.target.value)}
            >
              {workspaces.map((w) => (
                <option key={w.id} value={w.id}>
                  {w.name}
                </option>
              ))}
            </select>
            <select
              aria-label={t('unreal.version')}
              className={cn(inputClass, 'w-auto')}
              value={chosen.version}
              onChange={(e) => setVersion(e.target.value)}
            >
              {builds.map((e) => (
                <option key={e.version} value={e.version}>
                  UE {e.version}
                </option>
              ))}
            </select>
            <Button
              size="sm"
              disabled={running || toProject.isPending}
              onClick={() => toProject.mutate({ version: chosen.version, root: target.root_path })}
            >
              {t('unreal.install')}
            </Button>
          </div>
        )}
      </section>
      <section className="space-y-2">
        <h2 className="font-semibold">{t('unreal.howTitle')}</h2>
        <p className="text-sm">{t('unreal.how')}</p>
      </section>
    </div>
  )
}
