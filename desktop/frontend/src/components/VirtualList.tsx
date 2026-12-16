import { useVirtualizer } from '@tanstack/react-virtual'
import { type ReactNode, useEffect, useRef } from 'react'

import { cn } from '../lib/utils'

/** A list of rows of one height, of which only the visible ones are drawn (05 §14). */
export function VirtualList({
  count,
  rowHeight,
  keyOf,
  onEnd,
  className,
  children,
}: {
  count: number
  rowHeight: number
  keyOf: (index: number) => string | number
  /** The last row is drawn: more may be loaded. */
  onEnd?: () => void
  className?: string
  children: (index: number) => ReactNode
}) {
  const scroll = useRef<HTMLDivElement>(null)
  // The virtualizer returns functions that a compiler must not memoize.
  // eslint-disable-next-line react-hooks/incompatible-library
  const virtual = useVirtualizer({
    count,
    getScrollElement: () => scroll.current,
    estimateSize: () => rowHeight,
    getItemKey: keyOf,
    overscan: 15,
  })
  const items = virtual.getVirtualItems()
  const atEnd = count > 0 && items.at(-1)?.index === count - 1
  useEffect(() => {
    if (atEnd) onEnd?.()
  }, [atEnd, count, onEnd])
  return (
    <div ref={scroll} className={cn('min-h-0 flex-1 overflow-auto', className)}>
      <div className="relative w-full" style={{ height: virtual.getTotalSize() }}>
        {items.map((item) => (
          <div
            key={item.key}
            className="absolute top-0 left-0 w-full"
            style={{ height: rowHeight, transform: `translateY(${item.start}px)` }}
          >
            {children(item.index)}
          </div>
        ))}
      </div>
    </div>
  )
}
