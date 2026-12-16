// The menu of a file of the list (05 §5).
import { ContextMenu } from 'radix-ui'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { SystemService } from '../../../bindings/avcs/desktop/services'
import type { FileStatus } from '../../api/types'
import { lock, reportError, setExcluded, unlock } from '../../changes/actions'
import { isOutdated } from '../../files/model'
import { useRouter } from '../../router'

function Item({
  disabled,
  onSelect,
  children,
}: {
  disabled?: boolean
  onSelect: () => void
  children: ReactNode
}) {
  return (
    <ContextMenu.Item
      disabled={disabled}
      onSelect={onSelect}
      className="cursor-default rounded px-3 py-1 outline-none data-[disabled]:opacity-40 data-[highlighted]:bg-sky-600 data-[highlighted]:text-white"
    >
      {children}
    </ContextMenu.Item>
  )
}

export function FileMenu({
  workspaceId,
  file,
  targets,
  onRevert,
  onUnlockModified,
  onReceive,
  children,
}: {
  workspaceId: string
  file: FileStatus
  /** The files the changing actions work on; asked when the menu is open. */
  targets: () => FileStatus[]
  onRevert: (files: FileStatus[]) => void
  onUnlockModified: (paths: string[]) => void
  /** «Получить» of an outdated file, on the tab «Файлы». */
  onReceive?: (paths: string[]) => void
  children: ReactNode
}) {
  return (
    <ContextMenu.Root>
      <ContextMenu.Trigger asChild>{children}</ContextMenu.Trigger>
      <ContextMenu.Portal>
        <ContextMenu.Content className="min-w-52 rounded-md border border-zinc-300 bg-white p-1 text-sm shadow-lg dark:border-zinc-700 dark:bg-zinc-900">
          <Items
            workspaceId={workspaceId}
            file={file}
            targets={targets}
            onRevert={onRevert}
            onUnlockModified={onUnlockModified}
            onReceive={onReceive}
          />
        </ContextMenu.Content>
      </ContextMenu.Portal>
    </ContextMenu.Root>
  )
}

// Drawn only while the menu is open.
function Items({
  workspaceId,
  file,
  targets,
  onRevert,
  onUnlockModified,
  onReceive,
}: Omit<Parameters<typeof FileMenu>[0], 'children'>) {
  const { t } = useTranslation()
  const go = useRouter((s) => s.go)
  const files = targets()
  const paths = (list: FileStatus[]) => list.map((f) => f.path)
  const count = (label: string, list: FileStatus[]) =>
    list.length > 1 ? `${label} (${list.length})` : label

  const excluded = files.filter((f) => f.local === 'excluded')
  const excludable = files.filter((f) => !f.tracked && f.local === 'added')
  const revertable = files.filter(
    (f) =>
      f.local === 'modified' ||
      f.local === 'added' ||
      f.local === 'deleted' ||
      f.local === 'conflicted',
  )
  const outdated = files.filter(isOutdated)
  const lockable = files.filter((f) => f.lockable && f.tracked && !f.lock)
  const mine = files.filter((f) => f.lock?.is_mine)
  const absent = file.local === 'deleted' || file.local === 'absent'

  const release = async () => {
    const list = paths(mine)
    if (!(await unlock(workspaceId, list, false))) onUnlockModified(list)
  }

  return (
    <>
      <Item
        disabled={absent}
        onSelect={() => void SystemService.OpenFile(file.abs_path).catch(reportError)}
      >
        {t('menu.open')}
      </Item>
      <Item
        disabled={absent}
        onSelect={() => void SystemService.OpenInExplorer(file.abs_path).catch(reportError)}
      >
        {t('menu.explorer')}
      </Item>
      <Item
        disabled={!file.tracked && file.head_commit === null}
        onSelect={() => go({ page: 'workspace', id: workspaceId, tab: 'history', path: file.path })}
      >
        {t('menu.history')}
      </Item>
      <Item disabled={revertable.length === 0} onSelect={() => onRevert(revertable)}>
        {count(t('menu.revert'), revertable)}
      </Item>
      {excluded.length > 0 && (
        <Item onSelect={() => void setExcluded(workspaceId, paths(excluded), false)}>
          {count(t('menu.include'), excluded)}
        </Item>
      )}
      {excludable.length > 0 && (
        <Item onSelect={() => void setExcluded(workspaceId, paths(excludable), true)}>
          {count(t('menu.exclude'), excludable)}
        </Item>
      )}
      {lockable.length > 0 && (
        <Item onSelect={() => void lock(workspaceId, paths(lockable))}>
          {count(t('menu.lock'), lockable)}
        </Item>
      )}
      {mine.length > 0 && (
        <Item onSelect={() => void release()}>{count(t('menu.unlock'), mine)}</Item>
      )}
      {onReceive && outdated.length > 0 && (
        <Item onSelect={() => onReceive(paths(outdated))}>{t('menu.receive')}</Item>
      )}
      <Item onSelect={() => void navigator.clipboard.writeText(file.abs_path)}>
        {t('menu.copy')}
      </Item>
    </>
  )
}
