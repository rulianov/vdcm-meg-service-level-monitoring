import { useInfiniteQuery } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { servicesQuery } from '@/api/services'
import { flatten } from '@/api/readApi'
import { functionShort } from '@/features/services/parts'
import { mergedLabel } from '@/features/services/mergedLabel'

interface ServicePickerProps {
  selected: readonly string[]
  /** Names known for IDs, including those of services chosen earlier. */
  names: Readonly<Record<string, string>>
  onChange: (ids: string[], names: Record<string, string>) => void
  error?: string
}

/**
 * Services are too many for a list: search by name, add from the result. The list is the normal service list, so a
 * merged service (services that read the same input service) is one entry, "Halcyon Channel · 2 services". What is
 * attached to it applies to every service in it: the server expands the id picked, when it evaluates what was saved.
 */
export function ServicePicker({ selected, names, onChange, error }: ServicePickerProps) {
  const id = useId()
  const [q, setQ] = useState('')
  const term = q.trim()
  const { data, isFetching, isError } = useInfiniteQuery({ ...servicesQuery({ q: term }), enabled: term.length >= 2 })
  // A merged service is already chosen when any of its services is (an older entry may hold a member id, not the canonical one).
  const chosen = (s: { id: string; members: readonly { id: string }[] }) => selected.includes(s.id) || s.members.some((m) => selected.includes(m.id))
  const hits = term.length >= 2 ? flatten(data).filter((s) => !chosen(s)).slice(0, 8) : []
  // Two entries can carry one name (different channels with the same title): the functions tell them apart.
  const label = (s: (typeof hits)[number]) => {
    const text = mergedLabel(s.name, s.memberCount)
    return hits.filter((h) => h.name === s.name).length > 1 ? `${text} (${s.functions.map(functionShort).join(' ')})` : text
  }
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <label htmlFor={id} className="font-medium">
        Services
      </label>
      {selected.length > 0 && (
        <ul aria-label="Selected services" className="flex flex-wrap gap-1">
          {selected.map((sid) => (
            <li key={sid} className="inline-flex items-center gap-1 rounded-chip border border-line bg-surface px-1.5 py-0.5 text-data">
              {names[sid] ?? sid.slice(0, 8)}
              <button
                type="button"
                aria-label={`Remove ${names[sid] ?? sid}`}
                onClick={() => {
                  onChange(selected.filter((x) => x !== sid), { ...names })
                }}
                className="rounded-chip px-0.5 text-fg-2 hover:text-fg"
              >
                ×
              </button>
            </li>
          ))}
        </ul>
      )}
      <input
        id={id}
        type="search"
        value={q}
        placeholder="Search services by name…"
        autoComplete="off"
        onChange={(e) => {
          setQ(e.target.value)
        }}
        onKeyDown={(e) => {
          if (e.key === 'Enter') e.preventDefault()
        }}
        className="w-full rounded-chip border border-line bg-canvas px-2 py-1.5 text-fg placeholder:text-fg-muted"
      />
      {term.length >= 2 && (
        <ul aria-label="Matching services" className="flex flex-col rounded-chip border border-line">
          {hits.map((s) => (
            <li key={s.id}>
              <button
                type="button"
                onClick={() => {
                  onChange([...selected, s.id], { ...names, [s.id]: label(s) })
                  setQ('')
                }}
                className="w-full px-2 py-1 text-left hover:bg-surface"
              >
                Add {label(s)}
              </button>
            </li>
          ))}
          {hits.length === 0 && (
            <li className="px-2 py-1 text-fg-2" role="status">
              {isFetching ? 'Searching…' : isError ? 'The search failed' : 'No other service matches'}
            </li>
          )}
        </ul>
      )}
      <p className="text-data text-fg-2">A service that is shown with a number stands for all of those services: it covers each of them.</p>
      {error !== undefined && <p className="text-data text-state-alarm">{error}</p>}
    </div>
  )
}
