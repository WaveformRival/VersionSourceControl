// The card of a repository (05 §12): settings, members, branches, danger zone.
import { type FormEvent, type ReactNode, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { useAdminAction, useAdminData } from '../../admin/hooks'
import { defaultLockable, gbFromMb, mbFromGb, memberRoles, parsePatterns } from '../../admin/model'
import type { Branch, Member, Repo, Role, UserShort } from '../../api/types'
import { cn } from '../../lib/utils'
import { ConfirmDialog } from '../ConfirmDialog'
import { Button } from '../ui/button'
import { Dialog } from '../ui/dialog'
import { Field, inputClass } from '../ui/field'
import { Check, Loading } from './common'

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="space-y-2 border-b border-zinc-200 p-4 dark:border-zinc-800">
      <h3 className="font-semibold">{title}</h3>
      {children}
    </section>
  )
}

function Settings({ url, repo }: { url: string; repo: Repo }) {
  const { t } = useTranslation()
  const action = useAdminAction(url)
  const [patterns, setPatterns] = useState(repo.settings.lockable_patterns.join('\n'))
  const [readonly, setReadonly] = useState(repo.settings.enforce_readonly)
  const [size, setSize] = useState(String(gbFromMb(repo.settings.max_file_size_mb)))
  const mb = mbFromGb(size)
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (mb === null) return
    // The server replaces the settings as a whole.
    const settings = {
      ...repo.settings,
      lockable_patterns: parsePatterns(patterns),
      enforce_readonly: readonly,
      max_file_size_mb: mb,
    }
    action.mutate({ method: 'PATCH', path: `/api/v1/repos/${repo.name}`, body: { settings } })
  }
  return (
    <Section title={t('admin.repos.settings')}>
      <form className="max-w-md space-y-2" onSubmit={submit}>
        <label className="block text-sm font-medium">
          {t('admin.repos.patterns')}
          <textarea
            className={cn(inputClass, 'h-40 py-1 font-mono')}
            spellCheck={false}
            value={patterns}
            onChange={(e) => setPatterns(e.target.value)}
          />
        </label>
        <Button
          type="button"
          variant="outline"
          size="sm"
          onClick={() => setPatterns(defaultLockable.join('\n'))}
        >
          {t('admin.repos.defaults')}
        </Button>
        <Check
          label={t('admin.repos.readonly')}
          checked={readonly}
          onChange={(e) => setReadonly(e.target.checked)}
        />
        <Field
          label={t('admin.repos.maxSize')}
          value={size}
          inputMode="decimal"
          onChange={(e) => setSize(e.target.value)}
        />
        <Button type="submit" size="sm" disabled={mb === null || action.isPending}>
          {t('admin.save')}
        </Button>
      </form>
    </Section>
  )
}

function RoleSelect({
  label,
  value,
  onChange,
}: {
  label: string
  value: Role
  onChange: (role: Role) => void
}) {
  const { t } = useTranslation()
  return (
    <select
      aria-label={label}
      className={cn(inputClass, 'w-auto')}
      value={value}
      onChange={(e) => onChange(e.target.value as Role)}
    >
      {memberRoles.map((r) => (
        <option key={r} value={r}>
          {t(`role.${r}`)}
        </option>
      ))}
    </select>
  )
}

function Members({ url, repo }: { url: string; repo: Repo }) {
  const { t } = useTranslation()
  const action = useAdminAction(url)
  const path = `/api/v1/repos/${repo.name}/members`
  const members = useAdminData<{ members: Member[] }>(url, ['members', repo.name], path)
  const users = useAdminData<{ users: UserShort[] }>(url, ['userNames'], '/api/v1/users')
  const [added, setAdded] = useState('')
  const [role, setRole] = useState<Role>('writer')
  const [removing, setRemoving] = useState<UserShort>()
  if (!members.data || !users.data) return <Loading error={members.error ?? users.error} />
  const taken = new Set(members.data.members.map((m) => m.user.id))
  const rest = users.data.users.filter((u) => !taken.has(u.id))
  const set = (id: number, r: Role) =>
    action.mutate({ method: 'PUT', path: `${path}/${id}`, body: { role: r } })
  return (
    <Section title={t('admin.repos.members')}>
      <ul className="max-w-xl space-y-1">
        {members.data.members.map((m) => (
          <li key={m.user.id} className="flex items-center gap-2 text-sm">
            <span className="min-w-0 flex-1 truncate">
              {m.user.display_name} ({m.user.login})
            </span>
            <RoleSelect
              label={t('admin.repos.roleOf', { login: m.user.login })}
              value={m.role}
              onChange={(r) => set(m.user.id, r)}
            />
            <Button variant="ghost" size="sm" onClick={() => setRemoving(m.user)}>
              {t('admin.repos.remove')}
            </Button>
          </li>
        ))}
      </ul>
      <div className="flex max-w-xl gap-2">
        <select
          aria-label={t('admin.repos.user')}
          className={cn(inputClass, 'min-w-0 flex-1')}
          value={added}
          onChange={(e) => setAdded(e.target.value)}
        >
          <option value="">{t('admin.repos.chooseUser')}</option>
          {rest.map((u) => (
            <option key={u.id} value={u.id}>
              {u.display_name} ({u.login})
            </option>
          ))}
        </select>
        <RoleSelect label={t('admin.repos.role')} value={role} onChange={setRole} />
        <Button
          size="sm"
          disabled={added === ''}
          onClick={() => {
            set(Number(added), role)
            setAdded('')
          }}
        >
          {t('admin.repos.add')}
        </Button>
      </div>
      {removing && (
        <ConfirmDialog
          title={t('admin.repos.removeTitle', { login: removing.login })}
          description={t('admin.repos.removeText', { repo: repo.name })}
          confirm={t('admin.repos.remove')}
          onConfirm={() => action.mutate({ method: 'DELETE', path: `${path}/${removing.id}` })}
          onClose={() => setRemoving(undefined)}
        />
      )}
    </Section>
  )
}

function Branches({ url, repo }: { url: string; repo: Repo }) {
  const { t } = useTranslation()
  const action = useAdminAction(url)
  const path = `/api/v1/repos/${repo.name}/branches`
  const branches = useAdminData<{ branches: Branch[] }>(url, ['branches', repo.name], path)
  const [deleting, setDeleting] = useState<string>()
  if (!branches.data) return <Loading error={branches.error} />
  return (
    <Section title={t('admin.repos.branches')}>
      <ul className="max-w-xl space-y-1">
        {branches.data.branches.map((b) => (
          <li key={b.name} className="flex items-center gap-2 text-sm">
            <span className="min-w-0 flex-1 truncate">
              {b.name}
              {b.is_default && ` · ${t('admin.repos.isDefault')}`}
              {b.protected && ` · ${t('admin.repos.isProtected')}`}
            </span>
            <Button
              variant="ghost"
              size="sm"
              onClick={() =>
                action.mutate({
                  method: 'PATCH',
                  path: `${path}/${b.name}`,
                  body: { protected: !b.protected },
                })
              }
            >
              {t(b.protected ? 'admin.repos.unprotect' : 'admin.repos.protect')}
            </Button>
            {!b.is_default && (
              <Button variant="ghost" size="sm" onClick={() => setDeleting(b.name)}>
                {t('admin.delete')}
              </Button>
            )}
          </li>
        ))}
      </ul>
      {deleting && (
        <ConfirmDialog
          title={t('admin.repos.deleteBranchTitle', { branch: deleting })}
          description={t('admin.repos.deleteBranchText')}
          confirm={t('admin.delete')}
          onConfirm={() => action.mutate({ method: 'DELETE', path: `${path}/${deleting}` })}
          onClose={() => setDeleting(undefined)}
        />
      )}
    </Section>
  )
}

function DeleteRepo({ url, repo, onClose }: { url: string; repo: Repo; onClose: () => void }) {
  const { t } = useTranslation()
  const action = useAdminAction(url)
  const [name, setName] = useState('')
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (name !== repo.name) return
    action.mutate(
      { method: 'DELETE', path: `/api/v1/repos/${repo.name}`, query: { confirm: name } },
      { onSuccess: onClose },
    )
  }
  return (
    <Dialog
      title={t('admin.repos.deleteTitle', { repo: repo.name })}
      description={t('admin.repos.deleteText')}
      danger
      onClose={onClose}
    >
      <form className="space-y-3" onSubmit={submit}>
        <Field
          label={t('admin.repos.typeName', { repo: repo.name })}
          value={name}
          onChange={(e) => setName(e.target.value)}
        />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="outline" onClick={onClose}>
            {t('common.cancel')}
          </Button>
          <Button type="submit" disabled={name !== repo.name || action.isPending}>
            {t('admin.delete')}
          </Button>
        </div>
      </form>
    </Dialog>
  )
}

function Danger({ url, repo }: { url: string; repo: Repo }) {
  const { t } = useTranslation()
  const action = useAdminAction(url)
  const [open, setOpen] = useState<'archive' | 'delete'>()
  const archive = (archived: boolean) =>
    action.mutate({
      method: 'POST',
      path: `/api/v1/repos/${repo.name}/archive`,
      body: { archived },
    })
  return (
    <Section title={t('admin.repos.danger')}>
      <div className="flex gap-2">
        <Button
          variant="outline"
          size="sm"
          onClick={() => (repo.archived ? archive(false) : setOpen('archive'))}
        >
          {t(repo.archived ? 'admin.repos.unarchive' : 'admin.repos.archive')}
        </Button>
        <Button
          variant="outline"
          size="sm"
          className="text-red-600"
          onClick={() => setOpen('delete')}
        >
          {t('admin.delete')}
        </Button>
      </div>
      {open === 'archive' && (
        <ConfirmDialog
          title={t('admin.repos.archiveTitle', { repo: repo.name })}
          description={t('admin.repos.archiveText')}
          confirm={t('admin.repos.archive')}
          onConfirm={() => archive(true)}
          onClose={() => setOpen(undefined)}
        />
      )}
      {open === 'delete' && <DeleteRepo url={url} repo={repo} onClose={() => setOpen(undefined)} />}
    </Section>
  )
}

export function RepoCard({ url, repo, isAdmin }: { url: string; repo: Repo; isAdmin: boolean }) {
  return (
    <>
      <div className="px-4 pt-4">
        <h2 className="text-lg font-semibold">{repo.name}</h2>
        <p className="text-sm text-zinc-500">{repo.description}</p>
      </div>
      <Settings url={url} repo={repo} />
      <Members url={url} repo={repo} />
      <Branches url={url} repo={repo} />
      {isAdmin && <Danger url={url} repo={repo} />}
    </>
  )
}
