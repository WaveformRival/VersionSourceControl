// workspace.remove: what is lost is listed before it is confirmed (05 §14).
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { call } from '../api/agent'
import { errorText, toAgentError } from '../api/errors'
import { keys } from '../api/keys'
import type { WorkspaceInfo } from '../api/types'
import { useRouter } from '../router'
import { Button } from './ui/button'
import { Dialog } from './ui/dialog'

export function RemoveWorkspaceDialog({
  workspace: w,
  onClose,
}: {
  workspace: WorkspaceInfo
  onClose: () => void
}) {
  const { t } = useTranslation()
  const go = useRouter((s) => s.go)
  const queryClient = useQueryClient()
  const [deleteFiles, setDeleteFiles] = useState(false)
  const remove = useMutation({
    mutationFn: () => call('workspace.remove', { workspace_id: w.id, delete_files: deleteFiles }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: keys.workspaces })
      go({ page: 'workspace', tab: 'changes' })
      onClose()
    },
  })
  const error = remove.error ? toAgentError(remove.error) : undefined
  const paths = Array.isArray(error?.details.paths) ? (error.details.paths as string[]) : []
  const changes = w.change_count + w.conflict_count

  return (
    <Dialog title={t('remove.title', { name: w.name })} description={w.root_path} onClose={onClose}>
      <ul className="list-disc space-y-1 pl-5 text-sm">
        <li>{t('remove.service')}</li>
        <li>{t(deleteFiles ? 'remove.deleted' : 'remove.filesStay')}</li>
        {changes > 0 && <li>{t('remove.changes', { count: changes })}</li>}
        {w.my_locks_count > 0 && <li>{t('remove.locks', { count: w.my_locks_count })}</li>}
      </ul>
      <label className="flex items-center gap-2">
        <input
          type="checkbox"
          checked={deleteFiles}
          onChange={(e) => setDeleteFiles(e.target.checked)}
        />
        {t('remove.deleteFiles')}
      </label>
      {error && (
        <div role="alert" className="text-red-600">
          <p>{errorText(t, error)}</p>
          <ul className="max-h-32 overflow-y-auto text-xs">
            {paths.slice(0, 100).map((p) => (
              <li key={p}>{p}</li>
            ))}
          </ul>
        </div>
      )}
      <div className="flex justify-end gap-2">
        <Button variant="outline" onClick={onClose}>
          {t('common.cancel')}
        </Button>
        <Button
          className="bg-red-600 hover:bg-red-500"
          disabled={remove.isPending}
          onClick={() => remove.mutate()}
        >
          {t('remove.confirm')}
        </Button>
      </div>
    </Dialog>
  )
}
