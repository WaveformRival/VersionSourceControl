// The lower part of the tab «Изменения»: the message and the button (05 §5).
import { useEffect } from 'react'
import { useTranslation } from 'react-i18next'

import type { FileStatus } from '../../api/types'
import { receiveFiles, send } from '../../changes/actions'
import { canSend, messageLimit, outdatedOf } from '../../changes/model'
import { emptyDraft, useChangesStore } from '../../store/changes'
import { Button } from '../ui/button'
import { inputClass } from '../ui/field'
import { cn } from '../../lib/utils'

export function CommitPanel({
  workspaceId,
  files,
  selected,
  busy,
}: {
  workspaceId: string
  /** All changes of the working copy. */
  files: FileStatus[]
  selected: FileStatus[]
  busy: boolean
}) {
  const { t } = useTranslation()
  const update = useChangesStore((s) => s.update)
  const { message, keepLocks, sending } = useChangesStore(
    (s) => s.drafts[workspaceId] ?? emptyDraft,
  )
  const enabled = canSend({ selected, message, busy: busy || sending })
  const outdated = outdatedOf(selected)
  const submit = () => {
    if (enabled)
      void send(
        workspaceId,
        selected.map((f) => f.path),
        files,
      )
  }

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Enter' || !e.ctrlKey) return
      e.preventDefault()
      submit()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  })

  return (
    <div className="space-y-2 border-t border-zinc-200 p-3 dark:border-zinc-800">
      {outdated.length > 0 && (
        <div className="flex items-center gap-3 rounded-md bg-amber-100 px-3 py-2 text-amber-900 dark:bg-amber-950 dark:text-amber-200">
          <span className="flex-1">{t('changes.outdated', { count: outdated.length })}</span>
          <Button
            variant="outline"
            size="sm"
            disabled={busy || sending}
            onClick={() =>
              void receiveFiles(
                workspaceId,
                outdated.map((f) => f.path),
              )
            }
          >
            {t('changes.receive')}
          </Button>
        </div>
      )}
      <textarea
        className={cn(inputClass, 'h-20 resize-none py-2')}
        aria-label={t('changes.message')}
        placeholder={t('changes.message')}
        maxLength={messageLimit}
        value={message}
        onChange={(e) => update(workspaceId, () => ({ message: e.target.value }))}
      />
      <div className="flex items-center gap-3">
        <label className="flex items-center gap-2">
          <input
            type="checkbox"
            checked={keepLocks}
            onChange={(e) => update(workspaceId, () => ({ keepLocks: e.target.checked }))}
          />
          {t('changes.keepLocks')}
        </label>
        <span className="flex-1 text-right text-xs text-zinc-500">
          {message.length} / {messageLimit}
        </span>
        <Button disabled={!enabled} onClick={submit} title="Ctrl+Enter">
          {t('changes.send', { n: selected.length })}
        </Button>
      </div>
    </div>
  )
}
