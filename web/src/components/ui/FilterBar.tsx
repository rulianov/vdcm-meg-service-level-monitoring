import * as DropdownMenu from '@radix-ui/react-dropdown-menu'
import { Check, ChevronDown, X } from 'lucide-react'
import { cn } from '@/lib/cn'

export interface FilterOption {
  value: string
  label: string
}

export type FilterDef =
  | { kind: 'select'; id: string; label: string; options: readonly FilterOption[] }
  /** A single on/off chip such as "Unacked". Stored as ['on'] when active. */
  | { kind: 'toggle'; id: string; label: string }

/** Selected values per filter id. Repeated values are OR within a filter (API_SPEC §1). */
export type FilterValue = Readonly<Record<string, readonly string[]>>

interface FilterBarProps {
  filters: readonly FilterDef[]
  value: FilterValue
  onChange: (next: FilterValue) => void
  className?: string
}

const chip =
  'inline-flex items-center gap-1 rounded-chip border border-line bg-surface px-2 py-0.5 text-body whitespace-nowrap hover:bg-raised'

function without(value: FilterValue, id: string): FilterValue {
  return Object.fromEntries(Object.entries(value).filter(([key]) => key !== id))
}

/** Chips for state, severity, vDCM, HA group, tag. Filter state is owned by the caller (URL search params). */
export function FilterBar({ filters, value, onChange, className }: FilterBarProps) {
  const active = filters.filter((f) => (value[f.id]?.length ?? 0) > 0)

  return (
    <div role="group" aria-label="Filters" className={cn('flex flex-wrap items-center gap-2', className)}>
      {filters.map((filter) => {
        const selected = value[filter.id] ?? []
        if (filter.kind === 'toggle') {
          const on = selected.length > 0
          return (
            <button
              key={filter.id}
              type="button"
              aria-pressed={on}
              onClick={() => {
                onChange(on ? without(value, filter.id) : { ...value, [filter.id]: ['on'] })
              }}
              className={cn(chip, on && 'border-accent bg-raised')}
            >
              {on && <Check className="size-3.5" aria-hidden="true" data-icon="check" strokeWidth={3} />}
              {filter.label}
            </button>
          )
        }
        return (
          <DropdownMenu.Root key={filter.id}>
            <DropdownMenu.Trigger className={cn(chip, selected.length > 0 && 'border-accent')}>
              {filter.label}
              {selected.length > 0 && <span className="num text-fg-2">({selected.length})</span>}
              <ChevronDown className="size-3.5" aria-hidden="true" />
            </DropdownMenu.Trigger>
            <DropdownMenu.Portal>
              <DropdownMenu.Content
                align="start"
                sideOffset={4}
                className="z-50 min-w-40 rounded-card border border-line bg-raised p-1 text-fg shadow-raised"
              >
                {filter.options.map((option) => (
                  <DropdownMenu.CheckboxItem
                    key={option.value}
                    checked={selected.includes(option.value)}
                    onSelect={(event) => {
                      event.preventDefault() // keep the menu open for multi-select
                    }}
                    onCheckedChange={(checked) => {
                      const next = checked
                        ? [...selected, option.value]
                        : selected.filter((v) => v !== option.value)
                      onChange(next.length > 0 ? { ...value, [filter.id]: next } : without(value, filter.id))
                    }}
                    className="flex cursor-pointer items-center gap-2 rounded-chip px-2 py-1 outline-none data-[highlighted]:bg-surface"
                  >
                    <span className="inline-flex size-4 items-center justify-center">
                      <DropdownMenu.ItemIndicator>
                        <Check className="size-3.5" aria-hidden="true" strokeWidth={3} />
                      </DropdownMenu.ItemIndicator>
                    </span>
                    {option.label}
                  </DropdownMenu.CheckboxItem>
                ))}
              </DropdownMenu.Content>
            </DropdownMenu.Portal>
          </DropdownMenu.Root>
        )
      })}

      {active.length > 0 && (
        <ul className="flex flex-wrap items-center gap-2" aria-label="Active filters">
          {active.flatMap((filter) =>
            filter.kind === 'toggle'
              ? []
              : (value[filter.id] ?? []).map((v) => {
                  const text = `${filter.label}: ${filter.options.find((o) => o.value === v)?.label ?? v}`
                  return (
                    <li key={`${filter.id}:${v}`}>
                      <span className={cn(chip, 'border-accent')}>
                        {text}
                        <button
                          type="button"
                          aria-label={`Remove filter ${text}`}
                          className="rounded-chip text-fg-2 hover:text-fg"
                          onClick={() => {
                            const rest = (value[filter.id] ?? []).filter((x) => x !== v)
                            onChange(rest.length > 0 ? { ...value, [filter.id]: rest } : without(value, filter.id))
                          }}
                        >
                          <X className="size-3.5" aria-hidden="true" />
                        </button>
                      </span>
                    </li>
                  )
                }),
          )}
        </ul>
      )}

      {active.length > 0 && (
        <button type="button" className="text-body text-accent underline-offset-2 hover:underline" onClick={() => { onChange({}) }}>
          Clear all
        </button>
      )}
    </div>
  )
}
