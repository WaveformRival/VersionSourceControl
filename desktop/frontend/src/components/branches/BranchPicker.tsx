// The branch of the header: a list to switch and «+ Новая ветка» (05 §10).
import { useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { useBranches } from '../../api/hooks'
import type { WorkspaceInfo } from '../../api/types'
import { createBranch, switchBranch } from '../../branches/actions'
import { canCreate, parseCommit } from '../../branches/model'
import { cn } from '../../lib/utils'
import { Button } from '../ui/button'
import { Dialog } from '../ui/dialog'
import { Field, inputClass } from '../ui/field'

export function BranchPicker({ workspace: w, busy }: { workspace: WorkspaceInfo; busy: boolean }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const branches = useBranches(w.id)
  const [creating, setCreating] = useState(false)
  // Without the server only the current branch is known.
  const names = branches.data?.branches.map((b) => b.name) ?? []
  if (!names.includes(w.branch)) names.unshift(w.branch)
  return (
    <div className="flex items-center gap-1">
      <span className="text-zinc-500">{t('branches.label')}:</span>
      <select
        aria-label={t('branches.label')}
        className={cn(inputClass, 'h-8 w-auto max-w-48 font-semibold dark:bg-zinc-900')}
        value={w.branch}
        disabled={busy}
        // Branches made by others appear when the list is opened.
        onFocus={() => void branches.refetch()}
        onChange={(e) => void switchBranch(queryClient, w.id, e.target.value)}
      >
        {names.map((name) => (
          <option key={name} value={name}>
            {name}
          </option>
        ))}
      </select>
      <Button
        variant="ghost"
        size="icon"
        title={t('branches.new')}
        disabled={busy}
        onClick={() => setCreating(true)}
      >
        <Plus />
      </Button>
      {creating && <CreateBranchDialog workspaceId={w.id} onClose={() => setCreating(false)} />}
    </div>
  )
}

function CreateBranchDialog({
  workspaceId,
  onClose,
}: {
  workspaceId: string
  onClose: () => void
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [name, setName] = useState('')
  const [commit, setCommit] = useState('')
  const [andSwitch, setAndSwitch] = useState(true)
  const [sending, setSending] = useState(false)

  const submit = async () => {
    if (!canCreate(name, commit) || sending) return
    setSending(true)
    const from = parseCommit(commit) ?? undefined
    const done = await createBranch(queryClient, workspaceId, name.trim(), from, andSwitch)
    if (done) onClose()
    else setSending(false)
  }

  return (
    <Dialog title={t('branches.new')} onClose={onClose}>
      <form
        className="space-y-3"
        onSubmit={(e) => {
          e.preventDefault()
          void submit()
        }}
      >
        <Field label={t('branches.name')} value={name} onChange={(e) => setName(e.target.value)} />
        <Field
          label={t('branches.from')}
          value={commit}
          placeholder="#"
          onChange={(e) => setCommit(e.target.value)}
        />
        {parseCommit(commit) === null && (
          <p className="text-sm text-red-600">{t('branches.badCommit')}</p>
        )}
        <label className="flex items-center gap-2">
          <input
            type="checkbox"
            checked={andSwitch}
            onChange={(e) => setAndSwitch(e.target.checked)}
          />
          {t('branches.switch')}
        </label>
        <div className="flex justify-end gap-2">
          <Button type="button" variant="outline" onClick={onClose}>
            {t('common.cancel')}
          </Button>
          <Button type="submit" disabled={!canCreate(name, commit) || sending}>
            {t('branches.create')}
          </Button>
        </div>
      </form>
    </Dialog>
  )
}
