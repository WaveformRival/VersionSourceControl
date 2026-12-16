// The virtualized list of the tab «Изменения» (05 §5, §14).
import { useVirtualizer } from '@tanstack/react-virtual'
import { ChevronDown, ChevronRight, TriangleAlert } from 'lucide-react'
import { type ComponentProps, memo, useRef } from 'react'
import { useTranslation } from 'react-i18next'

import type { FileStatus } from '../../api/types'
import { type Row, splitPath } from '../../changes/model'
import { formatBytes } from '../../lib/format'
import { cn } from '../../lib/utils'
import { useChangesStore } from '../../store/changes'
import { FileStatusIcon } from '../FileStatusIcon'
import { LockBadge } from '../LockBadge'
import { Button } from '../ui/button'
import { FileMenu } from './FileMenu'

const rowHeight = 30
const indent = (depth: number) => ({ paddingLeft: `${0.75 + depth * 1.25}rem` })

interface Handlers {
  workspaceId: string
  targets: (file: FileStatus) => FileStatus[]
  onRevert: (files: FileStatus[]) => void
  onUnlockModified: (paths: string[]) => void
  onResolve: (path: string) => void
}

// forwardRef is not needed: a ref is a prop of a component since React 19, and
// the trigger of the context menu passes its handlers through the rest.
function FileRow({
  row,
  checked,
  workspaceId,
  onResolve,
  ...props
}: ComponentProps<'div'> & {
  row: Extract<Row, { kind: 'file' }>
  checked: boolean
  workspaceId: string
  onResolve: (path: string) => void
}) {
  const { t } = useTranslation()
  const select = useChangesStore((s) => s.select)
  const { file } = row
  const { folder, name } = splitPath(file.path)
  return (
    <div
      {...props}
      className="flex h-full items-center gap-2 pr-3 hover:bg-zinc-100 dark:hover:bg-zinc-900"
      style={indent(row.depth)}
    >
      {row.section === 'changes' ? (
        <input
          type="checkbox"
          aria-label={file.path}
          checked={checked}
          onChange={(e) => select(workspaceId, [file.path], e.target.checked)}
        />
      ) : (
        <span className="w-[13px]" />
      )}
      <FileStatusIcon local={file.local} />
      <span className="min-w-0 flex-1 truncate" title={file.path}>
        <b className="font-medium">{name}</b>
        {!row.short && <span className="ml-2 text-xs text-zinc-500">{folder}</span>}
      </span>
      {row.section === 'conflicts' && file.conflict && (
        <span className="truncate text-xs text-red-600">{t(`conflict.${file.conflict.kind}`)}</span>
      )}
      {file.remote === 'outdated' && (
        <span title={t('changes.outdatedMark')} className="shrink-0 text-amber-600">
          <TriangleAlert className="size-4" />
        </span>
      )}
      {file.lock && <LockBadge lock={file.lock} workspaceId={workspaceId} />}
      <span className="w-20 shrink-0 text-right text-xs text-zinc-500">
        {formatBytes(file.size)}
      </span>
      {row.section === 'conflicts' && (
        <Button variant="outline" size="sm" onClick={() => onResolve(file.path)}>
          {t('changes.resolve')}
        </Button>
      )}
    </div>
  )
}

const FileItem = memo(function FileItem({
  row,
  checked,
  workspaceId,
  targets,
  onRevert,
  onUnlockModified,
  onResolve,
}: Handlers & { row: Extract<Row, { kind: 'file' }>; checked: boolean }) {
  return (
    <FileMenu
      workspaceId={workspaceId}
      file={row.file}
      targets={() => targets(row.file)}
      onRevert={onRevert}
      onUnlockModified={onUnlockModified}
    >
      <FileRow row={row} checked={checked} workspaceId={workspaceId} onResolve={onResolve} />
    </FileMenu>
  )
})

function GroupRow({
  row,
  selected,
  workspaceId,
}: {
  row: Extract<Row, { kind: 'group' }>
  selected: ReadonlySet<string>
  workspaceId: string
}) {
  const { t } = useTranslation()
  const { select, toggle } = useChangesStore.getState()
  const count = row.paths.reduce((n, path) => n + (selected.has(path) ? 1 : 0), 0)
  const label = row.level ? t('changes.actors', { level: row.label }) : row.label
  return (
    <div className="flex h-full items-center gap-2 pr-3" style={indent(row.depth)}>
      <input
        type="checkbox"
        aria-label={label}
        checked={count === row.paths.length}
        ref={(input) => {
          if (input) input.indeterminate = count > 0 && count < row.paths.length
        }}
        onChange={(e) => select(workspaceId, row.paths, e.target.checked)}
      />
      <button
        className="flex min-w-0 flex-1 items-center gap-1 text-left"
        aria-expanded={row.open}
        onClick={() => toggle(workspaceId, row.id)}
      >
        {row.open ? <ChevronDown className="size-4" /> : <ChevronRight className="size-4" />}
        <span className="truncate font-medium">{label}</span>
        <span className="text-zinc-500">({row.paths.length})</span>
      </button>
    </div>
  )
}

function SectionRow({
  row,
  workspaceId,
}: {
  row: Extract<Row, { kind: 'section' }>
  workspaceId: string
}) {
  const { t } = useTranslation()
  const toggle = useChangesStore((s) => s.toggle)
  return (
    <button
      className={cn(
        'flex h-full w-full items-center gap-1 px-3 text-left font-semibold',
        row.id === 'conflicts'
          ? 'bg-red-100 text-red-800 dark:bg-red-950 dark:text-red-200'
          : 'text-zinc-500',
      )}
      aria-expanded={row.open}
      onClick={() => toggle(workspaceId, row.id)}
    >
      {row.open ? <ChevronDown className="size-4" /> : <ChevronRight className="size-4" />}
      {t(`changes.${row.id}`)} ({row.count})
    </button>
  )
}

const keyOf = (row: Row) => (row.kind === 'file' ? `file:${row.file.path}` : row.id)

export function ChangesList({
  rows,
  selected,
  ...handlers
}: Handlers & { rows: Row[]; selected: ReadonlySet<string> }) {
  const scroll = useRef<HTMLDivElement>(null)
  // The virtualizer returns functions that a compiler must not memoize.
  // eslint-disable-next-line react-hooks/incompatible-library
  const virtual = useVirtualizer({
    count: rows.length,
    getScrollElement: () => scroll.current,
    estimateSize: () => rowHeight,
    getItemKey: (index) => keyOf(rows[index]),
    overscan: 15,
  })
  return (
    <div ref={scroll} className="min-h-0 flex-1 overflow-auto">
      <div className="relative w-full" style={{ height: virtual.getTotalSize() }}>
        {virtual.getVirtualItems().map((item) => {
          const row = rows[item.index]
          return (
            <div
              key={item.key}
              className="absolute top-0 left-0 w-full"
              style={{ height: rowHeight, transform: `translateY(${item.start}px)` }}
            >
              {row.kind === 'file' && (
                <FileItem row={row} checked={selected.has(row.file.path)} {...handlers} />
              )}
              {row.kind === 'group' && (
                <GroupRow row={row} selected={selected} workspaceId={handlers.workspaceId} />
              )}
              {row.kind === 'section' && (
                <SectionRow row={row} workspaceId={handlers.workspaceId} />
              )}
            </div>
          )
        })}
      </div>
    </div>
  )
}
