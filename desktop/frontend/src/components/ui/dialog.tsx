// The dialog of shadcn/ui, copied into the project (01 §4.3) and reduced to what is used.
import { Dialog as Primitive } from 'radix-ui'
import type { ReactNode } from 'react'

import { cn } from '../../lib/utils'

export function Dialog({
  title,
  description,
  danger = false,
  onClose,
  children,
}: {
  title: string
  description?: string
  danger?: boolean
  onClose: () => void
  children: ReactNode
}) {
  return (
    <Primitive.Root open onOpenChange={(open) => !open && onClose()}>
      <Primitive.Portal>
        <Primitive.Overlay className="fixed inset-0 bg-black/50" />
        <Primitive.Content
          // A question about trust is answered with a button, not by a click past it.
          onInteractOutside={(e) => e.preventDefault()}
          {...(description ? {} : { 'aria-describedby': undefined })}
          className={cn(
            'fixed top-1/2 left-1/2 w-[34rem] max-w-[calc(100vw-2rem)] -translate-x-1/2 -translate-y-1/2 space-y-4 rounded-lg border bg-white p-5 shadow-xl dark:bg-zinc-900',
            danger ? 'border-2 border-red-600' : 'border-zinc-300 dark:border-zinc-700',
          )}
        >
          <Primitive.Title className={cn('text-lg font-semibold', danger && 'text-red-600')}>
            {title}
          </Primitive.Title>
          {description && <Primitive.Description>{description}</Primitive.Description>}
          {children}
        </Primitive.Content>
      </Primitive.Portal>
    </Primitive.Root>
  )
}
