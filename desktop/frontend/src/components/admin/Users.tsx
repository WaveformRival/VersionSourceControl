// «Пользователи» of the administration (05 §12).
import { type FormEvent, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { useAdminAction, useAdminData } from '../../admin/hooks'
import { generatePassword, loginPattern, minPasswordLength } from '../../admin/model'
import type { User } from '../../api/types'
import { ConfirmDialog } from '../ConfirmDialog'
import { Button } from '../ui/button'
import { Dialog } from '../ui/dialog'
import { Field } from '../ui/field'
import { VirtualList } from '../VirtualList'
import { Check, Loading } from './common'
import { useDate } from './date'

const columns = 'grid grid-cols-[1fr_1fr_1fr_3rem_4rem_9rem_18rem] items-center gap-2 px-4'

/** The temporary password with its button, and «change at the next sign in». */
function PasswordFields({
  password,
  setPassword,
  mustChange,
  setMustChange,
}: {
  password: string
  setPassword: (v: string) => void
  mustChange: boolean
  setMustChange: (v: boolean) => void
}) {
  const { t } = useTranslation()
  return (
    <>
      <div className="flex items-end gap-2">
        <div className="flex-1">
          <Field
            label={t('admin.users.password')}
            value={password}
            minLength={minPasswordLength}
            required
            autoComplete="off"
            onChange={(e) => setPassword(e.target.value)}
          />
        </div>
        <Button type="button" variant="outline" onClick={() => setPassword(generatePassword())}>
          {t('admin.users.generate')}
        </Button>
      </div>
      <Check
        label={t('admin.users.mustChange')}
        checked={mustChange}
        onChange={(e) => setMustChange(e.target.checked)}
      />
    </>
  )
}

function Buttons({
  submit,
  pending,
  onClose,
}: {
  submit: string
  pending: boolean
  onClose: () => void
}) {
  const { t } = useTranslation()
  return (
    <div className="flex justify-end gap-2">
      <Button type="button" variant="outline" onClick={onClose}>
        {t('common.cancel')}
      </Button>
      <Button type="submit" disabled={pending}>
        {submit}
      </Button>
    </div>
  )
}

function CreateUser({ url, onClose }: { url: string; onClose: () => void }) {
  const { t } = useTranslation()
  const action = useAdminAction(url)
  const [form, setForm] = useState({ login: '', display_name: '', email: '', password: '' })
  const [isAdmin, setIsAdmin] = useState(false)
  const [mustChange, setMustChange] = useState(true)
  const set = (patch: Partial<typeof form>) => setForm((f) => ({ ...f, ...patch }))
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const body = { ...form, is_admin: isAdmin, must_change_password: mustChange }
    action.mutate({ method: 'POST', path: '/api/v1/admin/users', body }, { onSuccess: onClose })
  }
  return (
    <Dialog title={t('admin.users.newTitle')} onClose={onClose}>
      <form className="space-y-3" onSubmit={submit}>
        <Field
          label={t('admin.users.login')}
          value={form.login}
          required
          pattern={loginPattern.source}
          title={t('admin.users.loginRule')}
          onChange={(e) => set({ login: e.target.value })}
        />
        <Field
          label={t('admin.users.name')}
          value={form.display_name}
          required
          onChange={(e) => set({ display_name: e.target.value })}
        />
        <Field
          label={t('admin.users.email')}
          value={form.email}
          type="email"
          onChange={(e) => set({ email: e.target.value })}
        />
        <PasswordFields
          password={form.password}
          setPassword={(password) => set({ password })}
          mustChange={mustChange}
          setMustChange={setMustChange}
        />
        <Check
          label={t('admin.users.isAdmin')}
          checked={isAdmin}
          onChange={(e) => setIsAdmin(e.target.checked)}
        />
        <Buttons submit={t('admin.create')} pending={action.isPending} onClose={onClose} />
      </form>
    </Dialog>
  )
}

function EditUser({
  url,
  user,
  self,
  onClose,
}: {
  url: string
  user: User
  self: boolean
  onClose: () => void
}) {
  const { t } = useTranslation()
  const action = useAdminAction(url)
  const [name, setName] = useState(user.display_name)
  const [email, setEmail] = useState(user.email)
  const [isAdmin, setIsAdmin] = useState(user.is_admin)
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const body = { display_name: name, email, is_admin: isAdmin }
    action.mutate(
      { method: 'PATCH', path: `/api/v1/admin/users/${user.id}`, body },
      { onSuccess: onClose },
    )
  }
  return (
    <Dialog title={t('admin.users.editTitle', { login: user.login })} onClose={onClose}>
      <form className="space-y-3" onSubmit={submit}>
        <Field
          label={t('admin.users.name')}
          value={name}
          required
          onChange={(e) => setName(e.target.value)}
        />
        <Field
          label={t('admin.users.email')}
          value={email}
          type="email"
          onChange={(e) => setEmail(e.target.value)}
        />
        <Check
          label={t('admin.users.isAdmin')}
          checked={isAdmin}
          // An administrator cannot take this right from himself (03 §5).
          disabled={self}
          onChange={(e) => setIsAdmin(e.target.checked)}
        />
        <Buttons submit={t('admin.save')} pending={action.isPending} onClose={onClose} />
      </form>
    </Dialog>
  )
}

function ResetPassword({ url, user, onClose }: { url: string; user: User; onClose: () => void }) {
  const { t } = useTranslation()
  const action = useAdminAction(url)
  const [password, setPassword] = useState('')
  const [mustChange, setMustChange] = useState(true)
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const body = { new_password: password, must_change_password: mustChange }
    action.mutate(
      { method: 'POST', path: `/api/v1/admin/users/${user.id}/password`, body },
      { onSuccess: onClose },
    )
  }
  return (
    <Dialog
      title={t('admin.users.resetTitle', { login: user.login })}
      description={t('admin.users.resetText')}
      onClose={onClose}
    >
      <form className="space-y-3" onSubmit={submit}>
        <PasswordFields
          password={password}
          setPassword={setPassword}
          mustChange={mustChange}
          setMustChange={setMustChange}
        />
        <Buttons submit={t('admin.users.reset')} pending={action.isPending} onClose={onClose} />
      </form>
    </Dialog>
  )
}

type Open = { kind: 'create' } | { kind: 'edit' | 'reset' | 'disable'; user: User } | null

export function Users({ url, selfId }: { url: string; selfId: number }) {
  const { t } = useTranslation()
  const date = useDate()
  const users = useAdminData<{ users: User[] }>(url, ['users'], '/api/v1/admin/users')
  const action = useAdminAction(url)
  const [open, setOpen] = useState<Open>(null)
  if (!users.data) return <Loading error={users.error} />
  const list = users.data.users
  const close = () => setOpen(null)
  const setDisabled = (user: User, disabled: boolean) =>
    action.mutate({ method: 'PATCH', path: `/api/v1/admin/users/${user.id}`, body: { disabled } })
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="p-2">
        <Button size="sm" onClick={() => setOpen({ kind: 'create' })}>
          {t('admin.create')}
        </Button>
      </div>
      <div className={`${columns} py-1 text-xs font-semibold text-zinc-500`}>
        <span>{t('admin.users.login')}</span>
        <span>{t('admin.users.name')}</span>
        <span>{t('admin.users.email')}</span>
        <span>{t('admin.users.admin')}</span>
        <span>{t('admin.users.disabled')}</span>
        <span>{t('admin.users.created')}</span>
      </div>
      <VirtualList count={list.length} rowHeight={40} keyOf={(i) => list[i]!.id}>
        {(i) => {
          const u = list[i]!
          return (
            <div className={`${columns} h-full text-sm ${u.disabled ? 'text-zinc-500' : ''}`}>
              <span className="truncate font-medium">{u.login}</span>
              <span className="truncate">{u.display_name}</span>
              <span className="truncate">{u.email}</span>
              <span>{u.is_admin ? t('admin.yes') : ''}</span>
              <span>{u.disabled ? t('admin.yes') : ''}</span>
              <span className="truncate text-xs">{date(u.created_at)}</span>
              <span className="flex justify-end gap-1">
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => setOpen({ kind: 'edit', user: u })}
                >
                  {t('admin.users.edit')}
                </Button>
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => setOpen({ kind: 'reset', user: u })}
                >
                  {t('admin.users.reset')}
                </Button>
                {u.id !== selfId && (
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={() =>
                      u.disabled ? setDisabled(u, false) : setOpen({ kind: 'disable', user: u })
                    }
                  >
                    {t(u.disabled ? 'admin.users.enable' : 'admin.users.disable')}
                  </Button>
                )}
              </span>
            </div>
          )
        }}
      </VirtualList>
      {open?.kind === 'create' && <CreateUser url={url} onClose={close} />}
      {open?.kind === 'edit' && (
        <EditUser url={url} user={open.user} self={open.user.id === selfId} onClose={close} />
      )}
      {open?.kind === 'reset' && <ResetPassword url={url} user={open.user} onClose={close} />}
      {open?.kind === 'disable' && (
        <ConfirmDialog
          title={t('admin.users.disableTitle', { login: open.user.login })}
          description={t('admin.users.disableText')}
          confirm={t('admin.users.disable')}
          onConfirm={() => setDisabled(open.user, true)}
          onClose={close}
        />
      )}
    </div>
  )
}
