import { Menu, Moon, Sun } from 'lucide-react'
import { useEffect, useState } from 'react'
import type { Session } from '@/api/session'
import { TagSwitcher } from '@/features/deviceTags'
import { GlobalSearch } from '@/features/search/GlobalSearch'
import { TimeWindowPill } from '@/features/timeWindow'
import { LiveIndicator } from '@/components/ui/LiveIndicator'
import { useLiveStatus } from '@/live/liveStatus'
import { formatClock } from '@/lib/format'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { UserMenu } from './UserMenu'
import { PRODUCT_NAME, PRODUCT_SHORT } from '@/domain/brand'

const iconButton =
  'inline-flex items-center gap-1.5 rounded-chip border border-line bg-surface px-2 py-1 hover:bg-raised'

function Clock() {
  const { preferences } = usePreferences()
  const [now, setNow] = useState(() => new Date())
  useEffect(() => {
    const id = window.setInterval(() => {
      setNow(new Date())
    }, 1000)
    return () => {
      window.clearInterval(id)
    }
  }, [])
  return (
    <time dateTime={now.toISOString()} className="num text-fg-2" title="Current time in the selected time zone">
      {formatClock(now, preferences.timeZone)}
    </time>
  )
}

interface TopBarProps {
  session: Session
  onSignOut: () => void
}

export function TopBar({ session, onSignOut }: TopBarProps) {
  const { preferences, update } = usePreferences()
  const live = useLiveStatus()
  const utc = preferences.timeZone === 'utc'
  const nextTheme = preferences.theme === 'dark' ? 'light' : 'dark'

  return (
    <header className="relative flex flex-wrap items-center gap-x-3 gap-y-2 border-b border-line bg-surface px-3 py-2">
      <button
        type="button"
        // Below the lg breakpoint the rail is narrow whatever the preference says (Rail.tsx), so there is nothing to toggle.
        className={`${iconButton} max-lg:hidden`}
        aria-label={preferences.railCollapsed ? 'Expand navigation' : 'Collapse navigation'}
        aria-expanded={!preferences.railCollapsed}
        aria-controls="primary-nav"
        onClick={() => {
          update({ railCollapsed: !preferences.railCollapsed })
        }}
      >
        <Menu className="size-4" aria-hidden="true" />
      </button>
      <span className="hidden text-title font-semibold whitespace-nowrap 2xl:inline">{PRODUCT_NAME}</span>
      <span className="hidden text-title font-semibold whitespace-nowrap lg:inline 2xl:hidden" aria-hidden="true">{PRODUCT_SHORT}</span>

      <GlobalSearch />

      {/* On a phone the search takes a row of its own and these two make room. */}
      <span className="hidden sm:contents">
        <LiveIndicator status={live} />
        <Clock />
      </span>
      {/* The tag filter sits immediately before the time window: both narrow what the pages show. */}
      <div className="flex min-w-0 items-center gap-x-3 max-md:ml-auto max-md:flex-wrap max-md:gap-y-2">
        <TagSwitcher />
        <TimeWindowPill />
      </div>
      <button
        type="button"
        className={iconButton}
        aria-pressed={utc}
        aria-label={utc ? 'Time zone: UTC. Switch to local time' : 'Time zone: local. Switch to UTC'}
        onClick={() => {
          update({ timeZone: utc ? 'local' : 'utc' })
        }}
      >
        {utc ? 'UTC' : 'Local'}
      </button>
      <button
        type="button"
        className={iconButton}
        aria-label={`Switch to ${nextTheme} theme`}
        onClick={() => {
          update({ theme: nextTheme })
        }}
      >
        {preferences.theme === 'dark' ? (
          <Moon className="size-4" aria-hidden="true" />
        ) : (
          <Sun className="size-4" aria-hidden="true" />
        )}
      </button>
      <UserMenu session={session} onSignOut={onSignOut} />
    </header>
  )
}
