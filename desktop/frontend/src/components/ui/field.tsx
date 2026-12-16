// A labelled input, after the input and label of shadcn/ui (01 §4.3).
import { type ComponentProps, useId } from 'react'

export const inputClass =
  'h-9 w-full rounded-md border border-zinc-300 bg-transparent px-3 text-sm outline-none focus-visible:ring-2 focus-visible:ring-sky-500 dark:border-zinc-700'

export function Field({ label, ...props }: ComponentProps<'input'> & { label: string }) {
  const id = useId()
  return (
    <div className="space-y-1">
      <label htmlFor={id} className="block text-sm font-medium">
        {label}
      </label>
      <input id={id} className={inputClass} spellCheck={false} {...props} />
    </div>
  )
}
