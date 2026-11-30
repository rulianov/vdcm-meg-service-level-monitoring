import { Loader2 } from 'lucide-react'
import { RelativeTime } from '@/components/ui/RelativeTime'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import type { ActionsView } from './useActionsView'

/**
 * The neutral note that stands where a clickable button would be wrong: the list of actions and the live path disagree about which leg
 * carries (a switch has just happened and the inventory has not followed). Quiet once the window of reads is over; never an alarm.
 */
export function SyncNote({ view, className }: { view: Pick<ActionsView, 'pending' | 'overdue' | 'computedAt'>; className?: string }) {
  const { preferences } = usePreferences()
  const now = useNow()
  if (!view.pending) return null
  return (
    <p data-sync-note={view.overdue ? 'overdue' : 'updating'} className={`flex items-center gap-1.5 text-fg-2 ${className ?? ''}`.trim()}>
      {!view.overdue && <Loader2 className="size-3.5 shrink-0 animate-spin motion-reduce:animate-none" aria-hidden="true" />}
      {view.overdue ? (
        <span>
          State is still updating, last inventory{' '}
          {view.computedAt !== undefined ? <RelativeTime iso={view.computedAt} now={now} zone={preferences.timeZone} /> : 'not known'}.
        </span>
      ) : (
        <span>Updating after the switch…</span>
      )}
    </p>
  )
}
