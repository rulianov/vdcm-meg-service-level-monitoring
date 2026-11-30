import { useCallback, useMemo, useRef, useState, type ReactNode } from 'react'
import type { MetricsRange } from '@/api/metrics'
import { ChartFocusDialog } from './ChartFocusDialog'
import { ChartFocusContext, useChartFocus, useFocusHeight, type ChartFocusValue, type LegendState } from './context'
import type { FocusSubject } from './ids'
import { useFocusParam } from './useFocusParam'

interface FocusableChartProps {
  /** Names the chart in `?focus=` and in the path of its page (see ids.ts). Unique on the page. */
  id: string
  /** The chart's name: the dialog's, and "Expand <title>" on the button. */
  title: string
  /** Whose chart it is, for the "Open in new tab" link; without it the overlay has no such link. */
  subject?: FocusSubject | undefined
  /** The window of the chart when its page keeps it out of the address (the Health tab's own range): "Open in new tab" carries it. */
  range?: MetricsRange | undefined
  /**
   * The chart. It is drawn where it is, and once more in the overlay while that is open: the same element, so the same data, time
   * window and state held above it, and no second request. A chart header shows the Expand button by rendering `ExpandButton`.
   */
  children: ReactNode
}

/**
 * The one wrapper that gives a chart the focus view: an Expand button in its header, an overlay with only that chart, large,
 * and the address (`?focus=<id>`) that says which chart is open, so that Back closes it and a reload brings it back.
 * A chart that is already in the focus view (the page of its own) passes through unchanged.
 */
export function FocusableChart({ id, title, subject, range, children }: FocusableChartProps) {
  const outer = useChartFocus()
  const focus = useFocusParam()
  const triggerRef = useRef<HTMLButtonElement | null>(null)
  const registerTrigger = useCallback((button: HTMLButtonElement | null) => {
    triggerRef.current = button
  }, [])
  // Which lines of the chart are hidden: held here, so that the chart in the page and the one in the overlay show the same.
  const [hidden, setHidden] = useState<Record<string, boolean>>({})
  const legend = useMemo<LegendState>(() => [hidden, setHidden], [hidden])
  const height = useFocusHeight()
  const open = focus.id === id && !outer?.focused
  const openFocus = focus.open

  const inPage = useMemo<ChartFocusValue>(
    () => ({ focused: false, height, title, onExpand: () => { openFocus(id) }, registerTrigger, legend }),
    [height, title, id, openFocus, registerTrigger, legend],
  )
  const inFocus = useMemo<ChartFocusValue>(() => ({ focused: true, height, title, legend }), [height, title, legend])

  if (outer?.focused) return <>{children}</>
  return (
    <>
      <ChartFocusContext.Provider value={inPage}>{children}</ChartFocusContext.Provider>
      {open && (
        <ChartFocusDialog title={title} chartId={id} subject={subject} range={range} onClose={focus.close} returnTo={triggerRef}>
          <ChartFocusContext.Provider value={inFocus}>{children}</ChartFocusContext.Provider>
        </ChartFocusDialog>
      )}
    </>
  )
}
