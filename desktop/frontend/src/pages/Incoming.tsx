// The tab «Входящие» (05 §6).
import { useVirtualizer } from '@tanstack/react-virtual'
import { memo, useMemo, useRef } from 'react'
import { useTranslation } from 'react-i18next'

import { errorText, toAgentError } from '../api/errors'
import { useIncoming } from '../api/hooks'
import type { ChangeAction, IncomingItem, LocalState, WorkspaceInfo } from '../api/types'
import { receiveFiles } from '../changes/actions'
import { splitPath } from '../changes/model'
import { FileStatusIcon } from '../components/FileStatusIcon'
import { Button } from '../components/ui/button'
import { formatBytes } from '../lib/format'
import { emptyDraft, useChangesStore } from '../store/changes'

const rowHeight = 30
const none: IncomingItem[] = []
const marks: Record<ChangeAction, LocalState> = {
  add: 'added',
  modify: 'modified',
  delete: 'deleted',
}

const Row = memo(function Row({
  item,
  checked,
  onToggle,
}: {
  item: IncomingItem
  checked: boolean
  onToggle: (path: string, on: boolean) => void
}) {
  const { t } = useTranslation()
  const { folder, name } = splitPath(item.path)
  return (
    <label className="flex h-full items-center gap-2 px-3 hover:bg-zinc-100 dark:hover:bg-zinc-900">
      <input
        type="checkbox"
        aria-label={item.path}
        checked={checked}
        onChange={(e) => onToggle(item.path, e.target.checked)}
      />
      <FileStatusIcon local={marks[item.action]} />
      <span className="min-w-0 flex-1 truncate" title={item.path}>
        <b className="font-medium">{name}</b>
        <span className="ml-2 text-xs text-zinc-500">{folder}</span>
      </span>
      {item.conflict && (
        <span className="shrink-0 text-xs text-red-600">{t('incoming.conflict')}</span>
      )}
      <span className="w-20 shrink-0 text-right text-xs text-zinc-500">
        {item.action !== 'delete' && formatBytes(item.size)}
      </span>
      <span className="w-14 shrink-0 text-right text-xs text-zinc-500">
        {t('incoming.commit', { id: item.commit_id })}
      </span>
    </label>
  )
})

export function Incoming({ workspace }: { workspace: WorkspaceInfo }) {
  const { t } = useTranslation()
  const id = workspace.id
  const query = useIncoming(id)
  const update = useChangesStore((s) => s.update)
  const { incoming: marked, running } = useChangesStore((s) => s.drafts[id] ?? emptyDraft)
  const items = query.data?.items ?? none
  const selected = useMemo(() => items.filter((i) => marked.has(i.path)), [items, marked])
  const busy = running || workspace.busy_op !== null

  // The same function for the life of the tab, so that the rows stay memoized.
  const toggle = useMemo(
    () => (path: string, on: boolean) =>
      update(id, ({ incoming }) => {
        const next = new Set(incoming)
        if (on) next.add(path)
        else next.delete(path)
        return { incoming: next }
      }),
    [id, update],
  )

  const scroll = useRef<HTMLDivElement>(null)
  // The virtualizer returns functions that a compiler must not memoize.
  // eslint-disable-next-line react-hooks/incompatible-library
  const virtual = useVirtualizer({
    count: items.length,
    getScrollElement: () => scroll.current,
    estimateSize: () => rowHeight,
    getItemKey: (index) => items[index].path,
    overscan: 15,
  })

  if (query.isPending) return <p className="p-6 text-zinc-500">{t('common.loading')}</p>
  if (query.error) {
    return <p className="p-6 text-red-600">{errorText(t, toAgentError(query.error))}</p>
  }
  if (items.length === 0) return <p className="p-6 text-zinc-500">{t('incoming.empty')}</p>

  return (
    <div className="flex h-full flex-col">
      <div className="flex items-center gap-2 px-3 py-2">
        <label className="flex flex-1 items-center gap-2">
          <input
            type="checkbox"
            checked={selected.length === items.length}
            ref={(input) => {
              if (input) input.indeterminate = selected.length > 0 && selected.length < items.length
            }}
            onChange={(e) => {
              const all = e.target.checked ? items.map((i) => i.path) : []
              update(id, () => ({ incoming: new Set(all) }))
            }}
          />
          {t('incoming.selectAll')}
        </label>
        <Button
          variant="outline"
          size="sm"
          disabled={busy || selected.length === 0}
          onClick={() =>
            void receiveFiles(
              id,
              selected.map((i) => i.path),
            )
          }
        >
          {t('incoming.selected', { n: selected.length })}
        </Button>
        <Button size="sm" disabled={busy} onClick={() => void receiveFiles(id)}>
          {t('incoming.all')}
        </Button>
      </div>
      <div ref={scroll} className="min-h-0 flex-1 overflow-auto">
        <div className="relative w-full" style={{ height: virtual.getTotalSize() }}>
          {virtual.getVirtualItems().map((row) => (
            <div
              key={row.key}
              className="absolute top-0 left-0 w-full"
              style={{ height: rowHeight, transform: `translateY(${row.start}px)` }}
            >
              <Row
                item={items[row.index]}
                checked={marked.has(items[row.index].path)}
                onToggle={toggle}
              />
            </div>
          ))}
        </div>
      </div>
    </div>
  )
}
