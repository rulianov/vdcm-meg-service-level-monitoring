import { useState, type SyntheticEvent } from 'react'
import { rangeKey, type MetricsRange } from '@/api/metrics'
import { Button } from '@/components/ui/Button'
import { cn } from '@/lib/cn'
import type { TimeZoneMode } from '@/lib/format'
import { useNow } from '@/lib/useNow'
import { RANGE_PRESETS, checkCustomRange, fromInputValue, presetRange, toInputValue } from './range'

interface RangeSelectorProps {
  range: MetricsRange
  onChange: (range: MetricsRange) => void
  zone: TimeZoneMode
}

const INPUT_CLASS = 'num h-7 rounded-chip border border-line bg-surface px-1.5 text-fg'

/** Presets that end now, plus a custom window (at most 31 days). A drag-zoom on any chart also lands here. */
export function RangeSelector({ range, onChange, zone }: RangeSelectorProps) {
  const now = useNow(30_000)
  const [customOpen, setCustomOpen] = useState(false)
  const [draftState, setDraftState] = useState<{ for: string; from: string; to: string } | null>(null)
  const [error, setError] = useState<string | null>(null)

  const key = rangeKey(range)
  // An edit belongs to the range it started from: a zoom or a preset discards it.
  const draft = draftState?.for === key ? draftState : null
  const setDraft = (value: { from: string; to: string } | null) => {
    setDraftState(value && { ...value, for: key })
  }
  const isCustom = range.kind === 'custom'
  const showCustom = customOpen || isCustom
  // The fields show the active custom window until the user edits them.
  const fields =
    draft ??
    (range.kind === 'custom'
      ? { from: toInputValue(range.from, zone), to: toInputValue(range.to, zone) }
      : { from: '', to: '' })

  function openCustom() {
    let start: number
    let end: number
    if (range.kind === 'custom') {
      start = range.from
      end = range.to
    } else {
      end = Math.floor(now.getTime() / 1000)
      start = end - range.seconds
    }
    setDraft({ from: toInputValue(start, zone), to: toInputValue(end, zone) })
    setCustomOpen(true)
    setError(null)
  }

  function apply(event: SyntheticEvent) {
    event.preventDefault()
    const check = checkCustomRange(fromInputValue(fields.from, zone), fromInputValue(fields.to, zone))
    if (!check.ok) {
      setError(check.message)
      return
    }
    setError(null)
    setDraft(null)
    onChange(check.range)
  }

  return (
    <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
      <div role="group" aria-label="Time range" className="flex flex-wrap gap-1">
        {RANGE_PRESETS.map((p) => {
          const selected = range.kind === 'preset' && range.id === p.id
          return (
            <button
              key={p.id}
              type="button"
              aria-pressed={selected}
              onClick={() => {
                setCustomOpen(false)
                setDraft(null)
                setError(null)
                onChange(presetRange(p.id))
              }}
              className={cn(
                'h-7 min-w-10 rounded-chip border px-2 font-medium',
                selected ? 'border-accent bg-raised text-fg' : 'border-line text-fg-2 hover:text-fg',
              )}
            >
              {p.label}
            </button>
          )
        })}
        <button
          type="button"
          aria-pressed={isCustom}
          aria-expanded={showCustom}
          onClick={() => {
            if (showCustom && !isCustom) setCustomOpen(false)
            else openCustom()
          }}
          className={cn(
            'h-7 rounded-chip border px-2 font-medium',
            isCustom ? 'border-accent bg-raised text-fg' : 'border-line text-fg-2 hover:text-fg',
          )}
        >
          Custom
        </button>
      </div>

      {showCustom && (
        <form onSubmit={apply} className="flex flex-wrap items-center gap-2" aria-label="Custom time range">
          <label className="flex items-center gap-1.5 text-fg-2">
            From
            <input
              type="datetime-local"
              required
              value={fields.from}
              onChange={(e) => {
                setDraft({ ...fields, from: e.target.value })
              }}
              className={INPUT_CLASS}
            />
          </label>
          <label className="flex items-center gap-1.5 text-fg-2">
            To
            <input
              type="datetime-local"
              required
              value={fields.to}
              onChange={(e) => {
                setDraft({ ...fields, to: e.target.value })
              }}
              className={INPUT_CLASS}
            />
          </label>
          <span className="text-data text-fg-2">{zone === 'utc' ? 'UTC' : 'local time'}</span>
          <Button type="submit">Apply</Button>
          {error !== null && (
            <p role="alert" className="text-state-alarm">
              {error}
            </p>
          )}
        </form>
      )}
      {range.kind === 'preset' && (
        <span className="text-data text-fg-2">Refreshes every 30 s</span>
      )}
    </div>
  )
}
