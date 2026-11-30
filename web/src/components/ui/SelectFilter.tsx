import { useId } from 'react'
import { cn } from '@/lib/cn'

interface SelectFilterProps {
  label: string
  /** '' selects "any". */
  value: string
  options: readonly { value: string; label: string }[]
  /** Text of the "no filter" choice. */
  anyLabel: string
  onChange: (value: string) => void
  className?: string
}

/** Single-choice filter (native select: keyboard and screen reader support for free). */
export function SelectFilter({ label, value, options, anyLabel, onChange, className }: SelectFilterProps) {
  const id = useId()
  return (
    <div className={cn('inline-flex max-w-full min-w-0 items-center gap-1.5', className)}>
      <label htmlFor={id} className="shrink-0 text-fg-2">
        {label}
      </label>
      <select
        id={id}
        value={value}
        title={options.find((o) => o.value === value)?.label ?? anyLabel}
        onChange={(e) => {
          onChange(e.target.value)
        }}
        className={cn(
          // A native select is as wide as its longest option: let a long device or channel name give way instead of widening the page.
          'min-w-0 max-w-[24rem] truncate rounded-chip border bg-surface px-2 py-0.5 text-fg hover:bg-raised',
          value === '' ? 'border-line' : 'border-accent',
        )}
      >
        <option value="">{anyLabel}</option>
        {options.map((o) => (
          <option key={o.value} value={o.value}>
            {o.label}
          </option>
        ))}
      </select>
    </div>
  )
}
