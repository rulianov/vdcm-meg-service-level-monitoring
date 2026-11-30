import { Maximize2 } from 'lucide-react'
import { createContext, useContext, useEffect, useState, type Dispatch, type SetStateAction } from 'react'
import { cn } from '@/lib/cn'

/** The legend choices of a chart (series id -> shown), shared by the chart in the page and the same chart in the focus view. */
export type LegendState = [Record<string, boolean>, Dispatch<SetStateAction<Record<string, boolean>>>]

/**
 * What a chart is told by the `FocusableChart` around it. `focused`: it is drawn in the focus view (the overlay or the page of
 * its own), where it is large and has no Expand button. `onExpand` is there only on the copy in the page.
 */
export interface ChartFocusValue {
  focused: boolean
  /** Plot height in px for a chart in the focus view; follows the height of the window. */
  height: number
  title: string
  onExpand?: (() => void) | undefined
  /** The Expand button of the copy in the page registers itself here (a ref callback), so that focus can return to it when the overlay closes. */
  registerTrigger?: ((button: HTMLButtonElement | null) => void) | undefined
  legend?: LegendState | undefined
}

export const ChartFocusContext = createContext<ChartFocusValue | null>(null)

/** The focus wrapper around this chart, if any: charts drawn alone (a catalogue, a test) get null and look as before. */
export const useChartFocus = (): ChartFocusValue | null => useContext(ChartFocusContext)

/** Height of the plot in the focus view: the window less the room the dialog header, the chart header and its legend take. */
const CHROME_PX = 250
export const FOCUS_MIN_HEIGHT = 280

export function useFocusHeight(): number {
  const read = () => Math.max(FOCUS_MIN_HEIGHT, (typeof window === 'undefined' ? 800 : window.innerHeight) - CHROME_PX)
  const [height, setHeight] = useState(read)
  useEffect(() => {
    let frame = 0
    const onResize = () => {
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(() => {
        setHeight(read())
      })
    }
    window.addEventListener('resize', onResize)
    return () => {
      cancelAnimationFrame(frame)
      window.removeEventListener('resize', onResize)
    }
  }, [])
  return height
}

interface ExpandButtonProps {
  /** Push the button to the right end of a header that has no auto margin of its own. */
  push?: boolean
  className?: string
}

/**
 * The Expand button of a chart's header: an icon button with a tooltip and the name "Expand <title>". Nothing is drawn for a
 * chart that is not in a `FocusableChart`, or that is already in the focus view.
 */
export function ExpandButton({ push = false, className }: ExpandButtonProps) {
  const focus = useChartFocus()
  const { onExpand, registerTrigger: register, title } = focus ?? {}
  if (!onExpand) return null
  return (
    <button
      ref={register}
      type="button"
      aria-label={`Expand ${title ?? ''}`}
      aria-haspopup="dialog"
      title="Expand: show only this chart, large"
      onClick={onExpand}
      data-expand
      className={cn('inline-flex size-6 shrink-0 items-center justify-center rounded-chip text-fg-2 hover:bg-raised hover:text-fg focus-visible:outline-2', push && 'ml-auto', className)}
    >
      <Maximize2 aria-hidden="true" className="size-3.5" />
    </button>
  )
}
