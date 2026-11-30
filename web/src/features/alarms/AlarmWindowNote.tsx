import { Info, Radio, Scissors, Snowflake } from 'lucide-react'
import { Button } from '@/components/ui/Button'
import { cn } from '@/lib/cn'
import { formatLength } from '@/lib/timeWindow/display'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { WINDOW_HELP, describeAlarmWindow, type AlarmWindow } from './windowFilter'

interface AlarmWindowNoteProps {
  /** "Alarms" or "Incidents": the first word of the sentence. */
  what: string
  window: AlarmWindow
  /** Release the window and show what is open now. */
  onShowOpenNow: () => void
  /** Say what the list shows when there is no window (the Alarms page does; the tabs of a service or vDCM stay silent). */
  explainDefault?: boolean
  className?: string
}

/**
 * One line under the filter bar: which window the list is filtered by, in words and in the zone of the top bar, with the
 * one-click way back to "open now". The window itself is changed in the header pill.
 */
export function AlarmWindowNote({ what, window: w, onShowOpenNow, explainDefault = false, className }: AlarmWindowNoteProps) {
  const { preferences } = usePreferences()
  const { tw } = w
  const text = w.active ? describeAlarmWindow(tw, preferences.timeZone, what) : undefined

  if (text === undefined) {
    if (!explainDefault) return null
    return (
      <p data-testid="time-window-note" className={cn('flex items-center gap-1.5 text-data text-fg-2', className)}>
        <Info className="size-3.5 shrink-0" aria-hidden="true" />
        No time window: showing what is open now. A window chosen in the header looks back in time.
      </p>
    )
  }

  const Icon = tw.frozen ? Snowflake : Radio
  return (
    <div data-testid="time-window-note" className={cn('flex flex-wrap items-center gap-x-3 gap-y-1 text-data', className)}>
      <p className="flex min-w-0 items-center gap-1.5" title={WINDOW_HELP}>
        <Icon className="size-3.5 shrink-0 text-fg-2" aria-hidden="true" />
        <span className="num">{text}</span>
      </p>
      {tw.clipped && tw.limitSeconds !== undefined && (
        <p className="flex items-center gap-1.5 text-fg-2">
          <Scissors className="size-3.5 shrink-0" aria-hidden="true" />
          Cut to the longest range this list can show ({formatLength(tw.limitSeconds)}).
        </p>
      )}
      <Button onClick={onShowOpenNow} className="px-2">
        Show open now
      </Button>
    </div>
  )
}
