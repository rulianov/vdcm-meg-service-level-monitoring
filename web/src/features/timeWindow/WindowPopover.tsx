import { ArrowLeft, ArrowRight, ClipboardPaste, Copy, Link2, Radio, Snowflake, X, ZoomOut } from 'lucide-react'
import { useEffect, useId, useMemo, useRef, useState, type SyntheticEvent } from 'react'
import { cn } from '@/lib/cn'
import type { TimeZoneMode } from '@/lib/format'
import { describeWindow } from '@/lib/timeWindow/display'
import { CALENDAR_PRESETS, RELATIVE_PRESETS } from '@/lib/timeWindow/presets'
import {
  checkAbsolute,
  formatRangeText,
  isLive,
  parseRangeText,
  resolveSpec,
  specKey,
  type TimeSpec,
} from '@/lib/timeWindow/spec'
import { loadRecentWindows } from '@/lib/timeWindow/storage'
import { fromInputValue, inputNote, toInputValue, utcEcho, zoneName } from '@/lib/timeWindow/zone'
import type { TimeWindowActions, TimeWindowState } from './useTimeWindow'

const SECTION = 'flex flex-col gap-1.5 border-b border-line px-3 py-2.5 last:border-b-0'
const HEADING = 'text-label font-semibold tracking-wide text-fg-2 uppercase'
const CHIP = 'inline-flex h-7 items-center justify-center gap-1 rounded-chip border px-2 font-medium whitespace-nowrap disabled:opacity-50'
const CHIP_IDLE = 'border-line text-fg-2 hover:bg-raised hover:text-fg'
const CHIP_ON = 'border-accent bg-raised text-fg'
const INPUT = 'num h-7 w-full min-w-0 rounded-chip border border-line bg-surface px-1.5 text-fg'

interface PopoverProps {
  tw: TimeWindowState & TimeWindowActions
  zone: TimeZoneMode
  user: string
  /** Close the popover; `refocus` returns focus to the pill. */
  onClose: (refocus: boolean) => void
}

type Feedback = { kind: 'ok' | 'error'; text: string } | null

/** The picker behind the header pill: presets, a custom range in the app zone, movement, previous windows, sharing. */
export function WindowPopover({ tw, zone, user, onClose }: PopoverProps) {
  const rootRef = useRef<HTMLDivElement>(null)
  const titleId = useId()
  const [feedback, setFeedback] = useState<Feedback>(null)
  const [manualCopy, setManualCopy] = useState<string | null>(null)
  const { spec, nowMs } = tw
  const recent = useMemo(
    () => loadRecentWindows(user).filter((s) => spec === undefined || specKey(s) !== specKey(spec)),
    [user, spec],
  )

  // Focus: into the dialog on open; Escape closes; a pointer or focus outside closes without stealing focus back.
  useEffect(() => {
    const root = rootRef.current
    const first = root?.querySelector<HTMLElement>('[aria-pressed="true"]') ?? root?.querySelector<HTMLElement>('section button')
    first?.focus()
    const outside = (event: Event) => {
      const target = event.target
      if (!(target instanceof Node) || root?.parentElement?.contains(target)) return
      onClose(false)
    }
    const escape = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      event.stopPropagation()
      onClose(true)
    }
    root?.addEventListener('keydown', escape)
    document.addEventListener('pointerdown', outside)
    document.addEventListener('focusin', outside)
    return () => {
      root?.removeEventListener('keydown', escape)
      document.removeEventListener('pointerdown', outside)
      document.removeEventListener('focusin', outside)
    }
  }, [onClose])

  const say = (kind: 'ok' | 'error', text: string) => {
    setFeedback({ kind, text })
  }

  const selectedPreset = spec && isLive(spec) && spec.from.kind === 'rel' ? spec.from.seconds : undefined

  async function copy(text: string, what: string) {
    try {
      await navigator.clipboard.writeText(text)
      setManualCopy(null)
      say('ok', `${what} copied.`)
    } catch {
      // No clipboard permission, or an insecure page: show the text so it can be copied by hand.
      setManualCopy(text)
      say('ok', `Select the text below and copy it (${what.toLowerCase()}).`)
    }
  }

  return (
    <div
      ref={rootRef}
      role="dialog"
      aria-labelledby={titleId}
      className="z-40 max-h-[80dvh] overflow-y-auto rounded-card border border-line bg-surface text-body shadow-raised max-sm:fixed max-sm:inset-x-2 max-sm:mt-1 sm:absolute sm:top-full sm:right-0 sm:mt-1 sm:w-88"
    >
      <div className="flex items-center justify-between border-b border-line px-3 py-2">
        <h2 id={titleId} className="font-semibold">
          Time window
        </h2>
        <button
          type="button"
          aria-label="Close"
          onClick={() => {
            onClose(true)
          }}
          className="inline-flex size-6 items-center justify-center rounded-chip text-fg-2 hover:bg-raised hover:text-fg"
        >
          <X className="size-4" aria-hidden="true" />
        </button>
      </div>

      <section className={SECTION} aria-label="Presets">
        <h3 className={HEADING}>Last</h3>
        <div className="flex flex-wrap gap-1">
          {RELATIVE_PRESETS.map((p) => (
            <button
              key={p.id}
              type="button"
              title={p.long}
              aria-pressed={selectedPreset === p.seconds}
              onClick={() => {
                tw.setPreset(p.id)
              }}
              className={cn(CHIP, 'min-w-10', selectedPreset === p.seconds ? CHIP_ON : CHIP_IDLE)}
            >
              {p.label}
            </button>
          ))}
        </div>
        <h3 className={cn(HEADING, 'mt-1')}>Calendar ({zoneName(zone)})</h3>
        <div className="flex flex-wrap gap-1">
          {CALENDAR_PRESETS.map((p) => (
            <button
              key={p.id}
              type="button"
              onClick={() => {
                if (!tw.setCalendar(p.id, zone)) say('error', `${p.label} has no data to show yet.`)
              }}
              className={cn(CHIP, CHIP_IDLE)}
            >
              {p.label}
            </button>
          ))}
        </div>
      </section>

      <CustomRange
        key={`${spec ? specKey(spec) : ''}|${zone}`}
        tw={tw}
        zone={zone}
        nowMs={nowMs}
        onApplied={() => {
          setFeedback(null)
        }}
      />

      <section className={SECTION} aria-label="Move">
        <h3 className={HEADING}>Move</h3>
        <div className="flex flex-wrap gap-1">
          <button
            type="button"
            disabled={!spec}
            onClick={() => {
              tw.shift(-1)
            }}
            aria-label="Shift back by half the window"
            title="Shift back by half the window (t ←)"
            className={cn(CHIP, CHIP_IDLE)}
          >
            <ArrowLeft className="size-3.5" aria-hidden="true" /> Shift
          </button>
          <button
            type="button"
            disabled={!spec || tw.live}
            onClick={() => {
              tw.shift(1)
            }}
            aria-label="Shift forward by half the window"
            title={tw.live ? 'A live window already ends now' : 'Shift forward by half the window (t →)'}
            className={cn(CHIP, CHIP_IDLE)}
          >
            Shift <ArrowRight className="size-3.5" aria-hidden="true" />
          </button>
          <button
            type="button"
            disabled={!spec}
            onClick={tw.zoomOut}
            title="Twice as long around the same middle (t z)"
            className={cn(CHIP, CHIP_IDLE)}
          >
            <ZoomOut className="size-3.5" aria-hidden="true" /> Zoom out ×2
          </button>
          {tw.live ? (
            <button type="button" onClick={tw.makeAbsolute} title="Fix the window at the times it shows now (t a)" className={cn(CHIP, CHIP_IDLE)}>
              <Snowflake className="size-3.5" aria-hidden="true" /> Make absolute
            </button>
          ) : (
            <button type="button" disabled={!spec} onClick={tw.backToLive} title="Same length, ending now (t a)" className={cn(CHIP, CHIP_IDLE)}>
              <Radio className="size-3.5" aria-hidden="true" /> Back to live
            </button>
          )}
          <button type="button" disabled={!spec} onClick={tw.clear} title="Pages use their own default again" className={cn(CHIP, CHIP_IDLE)}>
            Clear window
          </button>
        </div>
      </section>

      {recent.length > 0 && (
        <section className={SECTION} aria-label="Previous windows">
          <h3 className={HEADING}>Previous windows</h3>
          <ul className="flex flex-col gap-0.5">
            {recent.map((s) => {
              const text = describeWindow(s, zone, nowMs)
              return (
                <li key={specKey(s)}>
                  <button
                    type="button"
                    onClick={() => {
                      tw.setWindow(s)
                    }}
                    className="flex w-full items-center gap-2 rounded-chip px-1.5 py-1 text-left hover:bg-raised"
                  >
                    {text.state === 'live' ? <Radio className="size-3.5 shrink-0 text-state-ok" aria-hidden="true" /> : <Snowflake className="size-3.5 shrink-0 text-fg-2" aria-hidden="true" />}
                    <span className="num truncate">{text.text}</span>
                    <span className="sr-only">{text.state === 'live' ? ' (live)' : ' (frozen)'}</span>
                  </button>
                </li>
              )
            })}
          </ul>
        </section>
      )}

      <section className={SECTION} aria-label="Share">
        <h3 className={HEADING}>Share</h3>
        <div className="flex flex-wrap gap-1">
          <button
            type="button"
            onClick={() => {
              void copy(window.location.href, 'Link')
            }}
            className={cn(CHIP, CHIP_IDLE)}
          >
            <Link2 className="size-3.5" aria-hidden="true" /> Copy link
          </button>
          <button
            type="button"
            disabled={!spec}
            onClick={() => {
              if (spec) void copy(formatRangeText(spec), 'Range')
            }}
            className={cn(CHIP, CHIP_IDLE)}
          >
            <Copy className="size-3.5" aria-hidden="true" /> Copy range
          </button>
        </div>
        {manualCopy !== null && (
          <input
            readOnly
            aria-label="Text to copy"
            value={manualCopy}
            onFocus={(e) => {
              e.currentTarget.select()
            }}
            className={INPUT}
          />
        )}
        <PasteRange
          nowMs={nowMs}
          onApply={(next) => {
            tw.setWindow(next)
            say('ok', 'Range applied.')
          }}
          onError={(text) => {
            say('error', text)
          }}
        />
        <p role="status" className={cn('min-h-4 text-data', feedback?.kind === 'error' ? 'text-state-alarm' : 'text-fg-2')}>
          {feedback?.text ?? ''}
        </p>
      </section>
    </div>
  )
}

interface CustomRangeProps {
  tw: TimeWindowState & TimeWindowActions
  zone: TimeZoneMode
  nowMs: number
  onApplied: () => void
}

/** From / To in the zone of the top bar, with the UTC time they mean. Starts from the applied window, or the last hour. */
function CustomRange({ tw, zone, nowMs, onApplied }: CustomRangeProps) {
  const shown = tw.spec ? resolveSpec(tw.spec, nowMs) : { fromMs: nowMs - 3_600_000, toMs: nowMs }
  const [from, setFrom] = useState(() => toInputValue(shown.fromMs, zone))
  const [to, setTo] = useState(() => toInputValue(shown.toMs, zone))
  const [endsNow, setEndsNow] = useState(() => tw.spec === undefined || isLive(tw.spec))
  const [error, setError] = useState<string | null>(null)
  const ids = { from: useId(), to: useId() }

  const fromMs = fromInputValue(from, zone)
  const toMs = fromInputValue(to, zone)

  function apply(event: SyntheticEvent) {
    event.preventDefault()
    const check = checkAbsolute(fromMs, endsNow ? 'now' : toMs, nowMs)
    if (!check.ok) {
      setError(check.message)
      return
    }
    setError(null)
    tw.setWindow(check.spec)
    onApplied()
  }

  const note = (value: string, ms: number) => {
    const n = inputNote(value, zone)
    if (n === 'ambiguous') return `This hour happens twice; using the first (${utcEcho(ms).slice(2)}).`
    if (n === 'skipped') return 'This time does not exist (clocks move forward); using the next valid minute.'
    return null
  }

  const field = (id: string, label: string, value: string, setValue: (v: string) => void, ms: number, disabled = false) => (
    <div className="flex min-w-0 flex-1 flex-col gap-0.5">
      <label htmlFor={id} className="text-fg-2">
        {label}
      </label>
      <input
        id={id}
        type="datetime-local"
        required
        disabled={disabled}
        value={value}
        onChange={(e) => {
          setValue(e.target.value)
        }}
        className={cn(INPUT, disabled && 'opacity-50')}
      />
      <span className="num text-data text-fg-2" data-testid={`${id}-echo`}>
        {disabled ? 'now' : zone === 'local' ? utcEcho(ms) || ' ' : zoneName(zone)}
      </span>
      {!disabled && note(value, ms) !== null && <span className="text-data text-state-warning">{note(value, ms)}</span>}
    </div>
  )

  return (
    <form onSubmit={apply} aria-label="Custom range" className={SECTION}>
      <h3 className={HEADING}>Custom range ({zoneName(zone)})</h3>
      <div className="flex flex-col gap-2">
        {field(ids.from, 'From', from, setFrom, fromMs)}
        {field(ids.to, 'To', to, setTo, toMs, endsNow)}
      </div>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <label className="flex items-center gap-1.5 text-fg-2">
          <input
            type="checkbox"
            checked={endsNow}
            onChange={(e) => {
              setEndsNow(e.target.checked)
            }}
          />
          Ends now (live)
        </label>
        <button type="submit" className={cn(CHIP, 'border-transparent bg-accent text-on-state hover:brightness-110')}>
          Apply
        </button>
      </div>
      {error !== null && (
        <p role="alert" className="text-state-alarm">
          {error}
        </p>
      )}
    </form>
  )
}

interface PasteRangeProps {
  nowMs: number
  onApply: (spec: TimeSpec) => void
  onError: (message: string) => void
}

/** A range copied from a chat or a ticket: `2026-11-07T08:00:00Z/2026-11-07T09:00:00Z` or `now-6h`. */
function PasteRange({ nowMs, onApply, onError }: PasteRangeProps) {
  const [text, setText] = useState('')
  const id = useId()

  function submit(value: string) {
    const spec = parseRangeText(value)
    if (spec === undefined) {
      onError('That is not a range. Use two times separated by a slash, or something like now-6h.')
      return
    }
    // The same limits as a typed range.
    const { fromMs, toMs } = resolveSpec(spec, nowMs)
    const check = checkAbsolute(fromMs, isLive(spec) ? 'now' : toMs, nowMs)
    if (!check.ok) {
      onError(check.message)
      return
    }
    setText('')
    onApply(spec)
  }

  return (
    <div className="flex flex-col gap-0.5">
      <label htmlFor={id} className="text-fg-2">
        Paste range
      </label>
      <div className="flex gap-1">
        <input
          id={id}
          value={text}
          placeholder="2026-11-07T08:00:00Z/2026-11-07T09:00:00Z"
          onChange={(e) => {
            setText(e.target.value)
          }}
          onPaste={(e) => {
            const pasted = e.clipboardData.getData('text')
            if (parseRangeText(pasted) !== undefined) {
              e.preventDefault()
              submit(pasted)
            }
          }}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault()
              submit(text)
            }
          }}
          className={INPUT}
        />
        <button
          type="button"
          aria-label="Paste from clipboard"
          title="Paste from clipboard"
          onClick={() => {
            void navigator.clipboard.readText().then(submit, () => {
              onError('The browser did not allow reading the clipboard. Paste into the box instead.')
            })
          }}
          className={cn(CHIP, CHIP_IDLE, 'px-1.5')}
        >
          <ClipboardPaste className="size-3.5" aria-hidden="true" />
        </button>
      </div>
    </div>
  )
}
