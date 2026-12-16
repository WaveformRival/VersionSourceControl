import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import type { FileStatus } from '../../api/types'
import { revert } from '../../changes/actions'
import { ConfirmDialog, PathList } from '../ConfirmDialog'

/** «Отменить изменения…»: a new file is deleted or kept out of commits (05 §5). */
export function RevertDialog({
  workspaceId,
  files,
  onClose,
}: {
  workspaceId: string
  files: FileStatus[]
  onClose: () => void
}) {
  const { t } = useTranslation()
  const [deleteAdded, setDeleteAdded] = useState(false)
  const added = files.filter((f) => !f.tracked)
  const tracked = files.filter((f) => f.tracked)
  return (
    <ConfirmDialog
      title={t('revert.title', { count: files.length })}
      description={tracked.length > 0 ? t('revert.lost') : t('revert.newOnly')}
      confirm={t('revert.confirm')}
      onClose={onClose}
      onConfirm={() =>
        void revert(
          workspaceId,
          files.map((f) => f.path),
          deleteAdded,
        )
      }
    >
      {tracked.length > 0 && <PathList lines={tracked.map((f) => f.path)} />}
      {added.length > 0 && (
        <fieldset className="space-y-1">
          <legend className="font-medium">{t('revert.added', { count: added.length })}</legend>
          <PathList lines={added.map((f) => f.path)} />
          {[false, true].map((remove) => (
            <label key={String(remove)} className="flex items-center gap-2">
              <input
                type="radio"
                name="added"
                checked={deleteAdded === remove}
                onChange={() => setDeleteAdded(remove)}
              />
              {t(remove ? 'revert.delete' : 'revert.exclude')}
            </label>
          ))}
        </fieldset>
      )}
    </ConfirmDialog>
  )
}
