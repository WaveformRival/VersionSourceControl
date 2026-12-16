// The wizard of a working copy (05 §4).
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { type FormEvent, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { SystemService } from '../../bindings/avcs/desktop/services'
import { call } from '../api/agent'
import { errorText, toAgentError } from '../api/errors'
import { keys } from '../api/keys'
import type {
  AdoptPreviewResult,
  AuthServer,
  BranchesResult,
  Repo,
  ReposResult,
  WorkspaceCreateParams,
  WorkspaceCreateResult,
  WorkspaceMode,
  WorkspacesResult,
} from '../api/types'
import { CreateRepoDialog } from '../components/CreateRepoDialog'
import { Button } from '../components/ui/button'
import { Field, inputClass } from '../components/ui/field'
import { formatBytes } from '../lib/format'
import { useRouter } from '../router'
import { copyAt, filterRepos, isEmptyBranch } from '../wizard/flow'

function ErrorLine({ error }: { error: unknown }) {
  const { t } = useTranslation()
  if (!error) return null
  return (
    <p role="alert" className="text-red-600">
      {errorText(t, toAgentError(error))}
    </p>
  )
}

function Preview({ preview }: { preview: AdoptPreviewResult }) {
  const { t } = useTranslation()
  const rows = [
    ['matching', preview.matching, null],
    ['differing', preview.differing, 'differingHint'],
    ['localOnly', preview.local_only, 'localOnlyHint'],
    ['serverOnly', preview.server_only, 'serverOnlyHint'],
  ] as const
  return (
    <table className="w-full text-sm">
      <tbody>
        {rows.map(([name, count, hint]) => (
          <tr key={name} className="border-b border-zinc-200 dark:border-zinc-800">
            <td className="py-1">{t(`wizard.${name}`)}</td>
            <td className="py-1 text-right font-semibold">{count}</td>
            <td className="py-1 pl-3 text-zinc-500">{hint && count > 0 && t(`wizard.${hint}`)}</td>
          </tr>
        ))}
        <tr>
          <td className="py-1">{t('wizard.upload')}</td>
          <td className="py-1 text-right font-semibold">
            {formatBytes(preview.upload_bytes_estimate)}
          </td>
          <td />
        </tr>
      </tbody>
    </table>
  )
}

function RepoList({
  repos,
  selected,
  onSelect,
}: {
  repos: Repo[]
  selected?: string
  onSelect: (name: string) => void
}) {
  const { t } = useTranslation()
  const [search, setSearch] = useState('')
  const shown = filterRepos(repos, search)
  return (
    <div className="space-y-2">
      <Field
        label={t('wizard.search')}
        value={search}
        onChange={(e) => setSearch(e.target.value)}
      />
      <div
        role="radiogroup"
        aria-label={t('wizard.repo')}
        className="max-h-48 overflow-y-auto rounded-md border border-zinc-300 p-1 dark:border-zinc-700"
      >
        {shown.length === 0 && <p className="p-2 text-zinc-500">{t('wizard.notFound')}</p>}
        {shown.map((r) => (
          <button
            type="button"
            role="radio"
            aria-checked={r.name === selected}
            key={r.id}
            className="flex w-full items-baseline gap-2 rounded px-2 py-1 text-left hover:bg-zinc-100 aria-checked:bg-sky-600 aria-checked:text-white dark:hover:bg-zinc-800"
            onClick={() => onSelect(r.name)}
          >
            <span className="font-medium">{r.name}</span>
            <span className="min-w-0 flex-1 truncate text-xs opacity-70">{r.description}</span>
            <span className="text-xs opacity-70">{t(`role.${r.my_role}`)}</span>
          </button>
        ))}
      </div>
    </div>
  )
}

export function Wizard({
  server,
  servers,
  onServer,
  onAddServer,
}: {
  server: AuthServer
  servers: AuthServer[]
  onServer: (server: AuthServer) => void
  onAddServer: () => void
}) {
  const { t } = useTranslation()
  const go = useRouter((s) => s.go)
  const queryClient = useQueryClient()
  const url = server.url

  const [repoName, setRepoName] = useState<string>()
  const [branchName, setBranchName] = useState<string>()
  const [mode, setMode] = useState<WorkspaceMode>('clone')
  const [folder, setFolder] = useState('')
  const [typedName, setTypedName] = useState<string>()
  const [creatingRepo, setCreatingRepo] = useState(false)

  const repos = useQuery({
    queryKey: keys.repos(url),
    queryFn: () => call<ReposResult>('repos.list', { server_url: url }),
  })
  const repo = repos.data?.repos.find((r) => r.name === repoName)
  const branches = useQuery({
    queryKey: keys.repoBranches(url, repo?.name ?? ''),
    queryFn: () => call<BranchesResult>('repos.branches', { server_url: url, repo: repo?.name }),
    enabled: repo !== undefined,
  })
  const branch = branchName ?? repo?.default_branch ?? ''
  const name = typedName ?? repo?.name ?? ''
  const params = (root: string): WorkspaceCreateParams => ({
    server_url: url,
    repo: repo?.name ?? '',
    branch,
    root_path: root,
    name: name.trim(),
    mode,
    op_id: crypto.randomUUID(),
  })

  const preview = useMutation({
    mutationFn: (p: WorkspaceCreateParams) =>
      call<AdoptPreviewResult>('workspace.adopt_preview', p),
  })
  // A preview is shown only while it is of what is chosen now.
  const of = preview.variables
  const fresh =
    of !== undefined && of.repo === repo?.name && of.branch === branch && of.root_path === folder
  const check = (root: string) => {
    if (repo && mode === 'adopt' && root.trim() !== '') preview.mutate(params(root))
  }

  const create = useMutation({
    mutationFn: (p: WorkspaceCreateParams) => call<WorkspaceCreateResult>('workspace.create', p),
    onSuccess: (result, p) => {
      void queryClient.invalidateQueries({ queryKey: keys.workspaces })
      if (result.warnings?.includes('network_drive')) toast.warning(t('wizard.networkDrive'))
      if (p.mode === 'adopt' && preview.data && isEmptyBranch(preview.data)) {
        toast.info(t('wizard.firstCommit'), { duration: 15000 })
      }
      go({ page: 'workspace', id: result.id, tab: 'changes' })
    },
    // A clone that failed or was canceled while files were fetched leaves the copy.
    onError: async (_, p) => {
      const list = await queryClient.fetchQuery({
        queryKey: keys.workspaces,
        queryFn: () => call<WorkspacesResult>('workspace.list'),
        staleTime: 0,
      })
      const left = copyAt(list.workspaces, p.root_path)
      if (left) {
        toast.warning(t('wizard.kept'), { duration: 15000 })
        go({ page: 'workspace', id: left.id, tab: 'incoming' })
      }
    },
  })

  const browse = async () => {
    const picked = await SystemService.PickFolder(t('wizard.folder'))
    if (!picked) return
    setFolder(picked)
    check(picked)
  }
  const busy = create.isPending || preview.isPending
  const ready =
    repo !== undefined &&
    branch !== '' &&
    folder.trim() !== '' &&
    !busy &&
    (mode === 'clone' || (fresh && preview.data !== undefined))
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (ready) create.mutate(params(folder))
  }
  const isAdmin = server.user?.is_admin === true

  return (
    <div className="h-full overflow-y-auto">
      <form className="mx-auto max-w-lg space-y-4 p-6" onSubmit={submit}>
        <h1 className="text-xl font-semibold">{t('wizard.title')}</h1>

        <div className="flex items-end gap-2">
          <label className="min-w-0 flex-1 space-y-1">
            <span className="block text-sm font-medium">{t('wizard.server')}</span>
            <select
              className={inputClass}
              value={url}
              disabled={busy}
              onChange={(e) => {
                const next = servers.find((s) => s.url === e.target.value)
                if (next) onServer(next)
              }}
            >
              {servers.map((s) => (
                <option key={s.url} value={s.url} className="dark:bg-zinc-900">
                  {s.name || s.url} ({s.url})
                </option>
              ))}
            </select>
          </label>
          <Button type="button" variant="outline" onClick={onAddServer} disabled={busy}>
            + {t('wizard.addServer')}
          </Button>
        </div>

        <fieldset className="space-y-4" disabled={busy}>
          {repos.isPending && <p className="text-zinc-500">{t('common.loading')}</p>}
          <ErrorLine error={repos.error} />
          {repos.data?.repos.length === 0 && <p>{t('wizard.noRepos')}</p>}
          {repos.data !== undefined && repos.data.repos.length > 0 && (
            <RepoList
              repos={repos.data.repos}
              selected={repoName}
              onSelect={(next) => {
                setRepoName(next)
                setBranchName(undefined)
              }}
            />
          )}
          {isAdmin && (
            <Button type="button" variant="outline" size="sm" onClick={() => setCreatingRepo(true)}>
              {t('newRepo.open')}
            </Button>
          )}

          {repo && (
            <>
              <label className="block space-y-1">
                <span className="block text-sm font-medium">{t('wizard.branch')}</span>
                <select
                  className={inputClass}
                  value={branch}
                  onChange={(e) => setBranchName(e.target.value)}
                >
                  {(branches.data?.branches ?? []).map((b) => (
                    <option key={b.name} value={b.name} className="dark:bg-zinc-900">
                      {b.name}
                    </option>
                  ))}
                </select>
              </label>
              <ErrorLine error={branches.error} />

              <div role="radiogroup" aria-label={t('wizard.mode')} className="space-y-1">
                {(['clone', 'adopt'] as const).map((m) => (
                  <label key={m} className="flex items-center gap-2">
                    <input
                      type="radio"
                      name="mode"
                      checked={mode === m}
                      onChange={() => setMode(m)}
                    />
                    {t(`wizard.${m}`)}
                  </label>
                ))}
              </div>

              <div className="flex items-end gap-2">
                <div className="min-w-0 flex-1">
                  <Field
                    label={t('wizard.folder')}
                    value={folder}
                    onChange={(e) => setFolder(e.target.value)}
                  />
                </div>
                <Button type="button" variant="outline" onClick={() => void browse()}>
                  {t('wizard.browse')}
                </Button>
              </div>
              <p className="text-sm text-zinc-500">{t(`wizard.${mode}Hint`)}</p>
              <Field
                label={t('wizard.name')}
                value={name}
                onChange={(e) => setTypedName(e.target.value)}
              />
            </>
          )}
        </fieldset>

        {repo && mode === 'adopt' && (
          <>
            <Button
              type="button"
              variant="outline"
              disabled={busy || folder.trim() === ''}
              onClick={() => check(folder)}
            >
              {t('wizard.check')}
            </Button>
            {fresh && preview.data && <Preview preview={preview.data} />}
            {fresh && <ErrorLine error={preview.error} />}
          </>
        )}
        <ErrorLine error={create.error} />
        {busy && <p className="text-zinc-500">{t('wizard.creating')}</p>}
        {repo && (
          <Button type="submit" disabled={!ready}>
            {t('wizard.create')}
          </Button>
        )}
      </form>
      {creatingRepo && (
        <CreateRepoDialog
          url={url}
          onCreated={(created) => {
            setRepoName(created)
            setBranchName(undefined)
            setCreatingRepo(false)
          }}
          onClose={() => setCreatingRepo(false)}
        />
      )}
    </div>
  )
}
