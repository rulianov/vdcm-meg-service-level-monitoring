import { useId, useState, type ReactNode } from 'react'
import { ApiError } from '@/api/client'
import type { Labels, Scope } from '@/api/notifications'
import { Button } from '@/components/ui/Button'
import { mergedLabel } from '@/features/services/mergedLabel'
import { useTagSuggest } from '@/features/services/tagSuggest'
import { TextField } from '@/features/vdcms/fields'
import { cn } from '@/lib/cn'
import { cleanTag, sameServiceTag } from '@/lib/serviceTags'

/** Field errors the server reported (422 with `errors[]`), by field name. */
export function serverFieldErrors(error: unknown): Record<string, string> {
  const out: Record<string, string> = {}
  if (error instanceof ApiError) for (const e of error.problem?.errors ?? []) out[e.field] = e.message
  return out
}

/** One line for a failed write: the server's reason, or a plain fallback. */
export function writeError(error: unknown, what: string): string {
  if (error instanceof ApiError) {
    if (error.status === 403) return `Your role does not allow you to ${what}.`
    if (error.status === 409) return error.message
    if (error.status === 422 && Object.keys(serverFieldErrors(error)).length > 0) return 'Some fields are not valid. Check the messages below.'
    return `Could not ${what}: ${error.message}`
  }
  return `Could not ${what}.`
}

export const DAYS = [
  { n: 1, label: 'Mon' },
  { n: 2, label: 'Tue' },
  { n: 3, label: 'Wed' },
  { n: 4, label: 'Thu' },
  { n: 5, label: 'Fri' },
  { n: 6, label: 'Sat' },
  { n: 7, label: 'Sun' },
] as const

export function daysText(days: readonly number[]): string {
  if (days.length === 0 || days.length === 7) return 'every day'
  const names = DAYS.filter((d) => days.includes(d.n)).map((d) => d.label)
  if (days.length === 5 && !days.includes(6) && !days.includes(7)) return 'Mon–Fri'
  return names.join(', ')
}

/** Names for the IDs of a scope, falling back to a short ID. */
export function scopeText(scope: Scope, labels: Labels): string {
  const name = (id: string) => (labels[id] ? mergedLabel(labels[id].name, labels[id].memberCount) : id.slice(0, 8))
  const parts: string[] = []
  if (scope.serviceIds.length > 0) parts.push(`${scope.serviceIds.length === 1 ? 'Service' : 'Services'}: ${scope.serviceIds.map(name).join(', ')}`)
  if (scope.vdcmIds.length > 0) parts.push(`Devices: ${scope.vdcmIds.map(name).join(', ')}`)
  if (scope.haGroupIds.length > 0) parts.push(`HA groups: ${scope.haGroupIds.map(name).join(', ')}`)
  if (scope.tags.length > 0) parts.push(`Tags: ${scope.tags.join(', ')}`)
  return parts.join(' · ')
}

interface ChipListProps {
  label: string
  items: readonly { value: string; label: string }[]
  onRemove: (value: string) => void
  disabled?: boolean
}

function ChipList({ label, items, onRemove, disabled }: ChipListProps) {
  if (items.length === 0) return null
  return (
    <ul aria-label={label} className="flex flex-wrap gap-1">
      {items.map((item) => (
        <li key={item.value} className="inline-flex items-center gap-1 rounded-chip border border-line bg-surface px-1.5 py-0.5 text-data">
          {item.label}
          <button
            type="button"
            disabled={disabled}
            aria-label={`Remove ${item.label}`}
            onClick={() => {
              onRemove(item.value)
            }}
            className="rounded-chip px-0.5 text-fg-2 hover:text-fg"
          >
            ×
          </button>
        </li>
      ))}
    </ul>
  )
}

interface PickerProps {
  label: string
  /** Everything that can be picked. */
  options: readonly { value: string; label: string }[]
  selected: readonly string[]
  onChange: (next: string[]) => void
  hint?: ReactNode
  error?: string
  emptyText?: string
  /** Show the picker as unavailable while its options load. */
  loading?: boolean
}

/** Several choices from a list: a select to add one, chips to take one away. */
export function ChipPicker({ label, options, selected, onChange, hint, error, emptyText, loading }: PickerProps) {
  const id = useId()
  const chosen = selected.map((value) => ({ value, label: options.find((o) => o.value === value)?.label ?? value.slice(0, 8) }))
  const free = options.filter((o) => !selected.includes(o.value))
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <label htmlFor={id} className="font-medium">
        {label}
      </label>
      <ChipList
        label={`Selected: ${label}`}
        items={chosen}
        onRemove={(value) => {
          onChange(selected.filter((s) => s !== value))
        }}
      />
      <select
        id={id}
        value=""
        disabled={loading === true || free.length === 0}
        aria-invalid={error !== undefined}
        onChange={(e) => {
          if (e.target.value !== '') onChange([...selected, e.target.value])
        }}
        className="w-full rounded-chip border border-line bg-canvas px-2 py-1.5 text-fg disabled:opacity-60 aria-[invalid=true]:border-state-alarm"
      >
        <option value="">{loading === true ? 'Loading…' : free.length === 0 ? (emptyText ?? 'Nothing more to add') : 'Add…'}</option>
        {free.map((o) => (
          <option key={o.value} value={o.value}>
            {o.label}
          </option>
        ))}
      </select>
      {hint !== undefined && <p className="text-data text-fg-2">{hint}</p>}
      {error !== undefined && <p className="text-data text-state-alarm">{error}</p>}
    </div>
  )
}

interface TagInputProps {
  label: string
  tags: readonly string[]
  onChange: (next: string[]) => void
  hint?: ReactNode
  error?: string
  placeholder?: string
  /** Offer the tags the services carry (`GET /service-tags`) as the user types. Free text stays possible. */
  suggestServiceTags?: boolean
}

/** Free-text tags: type one and press Enter or Add. With `suggestServiceTags`, the tags services carry are offered while typing. */
export function TagInput({ label, tags, onChange, hint, error, placeholder, suggestServiceTags = false }: TagInputProps) {
  const id = useId()
  const [draft, setDraft] = useState('')
  function add(raw = draft) {
    const value = cleanTag(raw)
    if (value !== '' && !tags.some((t) => sameServiceTag(t, value))) onChange([...tags, value])
    setDraft('')
  }
  const suggest = useTagSuggest({ draft, taken: tags, onPick: add, enabled: suggestServiceTags })
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <label htmlFor={id} className="font-medium">
        {label}
      </label>
      <ChipList
        label={`Selected: ${label}`}
        items={tags.map((t) => ({ value: t, label: t }))}
        onRemove={(value) => {
          onChange(tags.filter((t) => t !== value))
        }}
      />
      <div className="flex gap-2">
        <div className="relative min-w-0 flex-1">
          <input
            id={id}
            value={draft}
            placeholder={placeholder}
            autoComplete="off"
            aria-invalid={error !== undefined}
            {...(suggestServiceTags && suggest.inputProps)}
            onChange={(e) => {
              suggest.typed()
              setDraft(e.target.value)
            }}
            onKeyDown={(e) => {
              if (suggest.onKeyDown(e)) return
              if (e.key === 'Enter') {
                e.preventDefault() // Enter adds the tag; it does not submit the dialog
                add()
              }
            }}
            onBlur={() => {
              add()
            }}
            className="w-full min-w-0 rounded-chip border border-line bg-canvas px-2 py-1.5 text-fg placeholder:text-fg-muted aria-[invalid=true]:border-state-alarm"
          />
          {suggest.listbox}
        </div>
        <Button
          onClick={() => {
            add()
          }}
          disabled={draft.trim() === ''}
        >
          Add
        </Button>
      </div>
      {hint !== undefined && <p className="text-data text-fg-2">{hint}</p>}
      {error !== undefined && <p className="text-data text-state-alarm">{error}</p>}
    </div>
  )
}

/** A small titled group of related fields. */
export function FieldGroup({ title, children, className }: { title: string; children: ReactNode; className?: string }) {
  const id = useId()
  return (
    <fieldset aria-labelledby={id} className={cn('flex min-w-0 flex-col gap-3 rounded-card border border-line p-3', className)}>
      <legend id={id} className="px-1 font-semibold">
        {title}
      </legend>
      {children}
    </fieldset>
  )
}

/** Secrets are write-only: a stored one is never shown, leaving the field empty keeps it. */
export function SecretField(props: { label: string; value: string; onChange: (v: string) => void; isSet: boolean; error?: string; placeholder?: string; hint?: ReactNode }) {
  return (
    <TextField
      label={props.label}
      type="password"
      value={props.value}
      onChange={props.onChange}
      mono
      autoComplete="new-password"
      placeholder={props.isSet ? 'Set. Leave empty to keep it' : props.placeholder}
      hint={props.hint ?? 'Write-only: stored encrypted and never shown again.'}
      error={props.error}
    />
  )
}
