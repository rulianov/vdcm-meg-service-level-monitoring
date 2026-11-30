import { useQuery } from '@tanstack/react-query'
import { Clock, Radio, Snowflake } from 'lucide-react'
import { useCallback, useRef, useState } from 'react'
import { sessionQuery } from '@/api/session'
import { cn } from '@/lib/cn'
import { describeWindow } from '@/lib/timeWindow/display'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { WindowPopover } from './WindowPopover'
import { dimmedReason, pageTime } from './timeSupport'
import { useTimeWindow } from './useTimeWindow'

/** Id of the pill's button: the `t t` shortcut clicks it. */
export const TIME_WINDOW_BUTTON_ID = 'time-window-button'

/**
 * The one control of the shared time window, in the top bar. It says what is applied (`Live · Last 1 h`, `Frozen · 07 Nov
 * 09:00–10:00 Local`), is dimmed on pages that do not filter by time, and opens the picker.
 */
export function TimeWindowPill() {
  const tw = useTimeWindow()
  const { preferences } = usePreferences()
  const user = useQuery({ ...sessionQuery, enabled: false }).data?.user.username ?? 'anonymous'
  const zone = preferences.timeZone
  const [open, setOpen] = useState(false)
  const buttonRef = useRef<HTMLButtonElement>(null)

  const close = useCallback((refocus: boolean) => {
    setOpen(false)
    if (refocus) buttonRef.current?.focus()
  }, [])

  const page = pageTime(tw.pathname, tw.tab)
  const support = page?.support ?? 'none'
  const dimmed = support !== 'window'
  const described = tw.spec ? describeWindow(tw.spec, zone, tw.nowMs) : undefined

  let label: string
  let title: string
  if (described) {
    label = described.state === 'live' ? `Live · ${described.text}` : `Frozen · ${described.text}`
    title = dimmed ? dimmedReason(support) : `${described.long}. Click to change.`
  } else if (support === 'window') {
    label = page?.defaultLabel ?? 'Time window'
    title = `No window set: this page uses its own default (${label}). Click to set one for every page.`
  } else {
    label = 'Time window'
    title = dimmedReason(support)
  }

  const Icon = described ? (described.state === 'live' ? Radio : Snowflake) : Clock

  return (
    <div className="relative">
      <button
        ref={buttonRef}
        id={TIME_WINDOW_BUTTON_ID}
        type="button"
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-label={`Time window: ${label}${dimmed ? ' (not used on this page)' : ''}`}
        title={title}
        onClick={() => {
          setOpen((o) => !o)
        }}
        className={cn(
          'inline-flex max-w-full items-center gap-1.5 rounded-chip border bg-surface px-2 py-1 hover:bg-raised',
          described ? 'border-accent' : 'border-line',
          (dimmed || !described) && 'text-fg-2',
          dimmed && 'opacity-60',
        )}
      >
        <Icon className={cn('size-3.5 shrink-0', described?.state === 'live' && !dimmed && 'text-state-ok')} aria-hidden="true" />
        <span className="num truncate max-sm:max-w-40 sm:max-w-72">{label}</span>
      </button>
      {open && <WindowPopover tw={tw} zone={zone} user={user} onClose={close} />}
    </div>
  )
}
