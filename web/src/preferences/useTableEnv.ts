import { useNow } from '@/lib/useNow'
import { ROW_HEIGHT_PX } from './preferences'
import { usePreferences } from './PreferencesProvider'

/** What the table components need from the user's preferences and the clock. */
export function useTableEnv() {
  const { preferences } = usePreferences()
  const now = useNow()
  return { now, zone: preferences.timeZone, rowHeight: ROW_HEIGHT_PX[preferences.density] }
}
