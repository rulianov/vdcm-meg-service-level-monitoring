import { useRouter } from '@tanstack/react-router'
import { useCallback, useMemo, useState } from 'react'
import type { MetricsRange } from '@/api/metrics'
import { formatRelative } from '@/lib/timeWindow/spec'
import { useTimeWindow } from './useTimeWindow'

/** What the Metrics tabs show without a window in the URL. Same id as metrics/range.ts DEFAULT_RANGE, so the query keys match. */
const PAGE_DEFAULT: MetricsRange = { kind: 'preset', id: '1h', seconds: 3600 }

export interface SharedMetricsRange {
  range: MetricsRange
  /**
   * A preset becomes a live window (`from=now-6h`); a custom range a frozen one, pushed to history so that Back undoes a
   * zoom. Without a router (a panel rendered on its own) it is plain local state.
   */
  setRange: (range: MetricsRange) => void
}

/**
 * The Metrics tabs' range, read from the shared window (docs/UI_DESIGN.md "Global time window"). `useState(DEFAULT_RANGE)`
 * in `useMetricsView` is replaced by this. A live window is a preset with an arbitrary number of seconds
 * (`{kind: 'preset', id: 'now-3h', seconds: 10800}`, which `rangeKey` and the polling already handle); a frozen one is a
 * custom range in unix seconds. The window is cut to the 31 days the metrics API accepts, from the start side.
 */
export function useSharedMetricsRange(): SharedMetricsRange {
  const router = useRouter({ warn: false }) as unknown
  const { spec, live, from, to, nowMs, limitSeconds, setPreset, setAbsolute } = useTimeWindow()
  const [local, setLocal] = useState<MetricsRange>(PAGE_DEFAULT)

  const range = useMemo<MetricsRange>(() => {
    if (!router) return local
    if (!spec || from === undefined || to === undefined) return PAGE_DEFAULT
    if (live && spec.from.kind === 'rel') {
      const seconds = limitSeconds === undefined ? spec.from.seconds : Math.min(spec.from.seconds, limitSeconds)
      return { kind: 'preset', id: formatRelative(seconds), seconds }
    }
    return { kind: 'custom', from: Math.floor(from / 1000), to: Math.ceil((live ? nowMs : to) / 1000) }
  }, [router, local, spec, live, from, to, nowMs, limitSeconds])

  const setRange = useCallback(
    (next: MetricsRange) => {
      if (!router) {
        setLocal(next)
        return
      }
      if (next.kind === 'preset') setPreset(next.seconds)
      else setAbsolute(next.from * 1000, next.to * 1000, { push: true })
    },
    [router, setPreset, setAbsolute],
  )

  return { range, setRange }
}
