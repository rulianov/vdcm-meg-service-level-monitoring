import { useEffect, useRef, useState, type RefObject } from 'react'
import { cn } from '@/lib/cn'
import { contextText, DIRECTION_TEXT, fitContext, isEmptyContext, protocolCode, protocolName, type ChartContextInfo } from './context'

/** Average width of a character of the 12 px UI text, in px: how many characters a header of a given width holds. */
const CHAR_PX = 6.4
/** Room the chips and gaps take that the character count does not include, in px. */
const CHROME_PX = 8

/** Characters that fit in the element, or Infinity while its width is unknown (first paint, tests). */
function useFitChars(ref: RefObject<HTMLElement | null>, fixed: number | undefined): number {
  const [chars, setChars] = useState(Number.POSITIVE_INFINITY)
  useEffect(() => {
    const el = ref.current
    if (!el || fixed !== undefined || typeof ResizeObserver === 'undefined') return
    const measure = () => {
      const width = el.clientWidth
      setChars(width > 0 ? Math.max(Math.floor((width - CHROME_PX) / CHAR_PX), 12) : Number.POSITIVE_INFINITY)
    }
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    return () => {
      observer.disconnect()
    }
  }, [ref, fixed])
  return fixed ?? chars
}

interface ChartContextProps {
  info: ChartContextInfo
  /** Fit the line to this many characters instead of measuring the element (tests, fixed layouts). */
  maxChars?: number
  className?: string
}

/**
 * The line that says what a chart is: `[SRT] [IN] ● xCoder-03 › Input :25005 · caller 192.0.2.16:34001`, or
 * `[SRT] [IN] · 5 connections · 3 devices`. The protocol is a letter-coded pill, the direction an arrow with its word,
 * the device a dot and a name: none of it is colour alone. On a narrow header the far end is cut in the middle (the port
 * stays), then the block; the device name is kept. The whole text is always there for screen readers and in the title.
 */
export function ChartContext({ info, maxChars, className }: ChartContextProps) {
  const ref = useRef<HTMLDivElement>(null)
  const fits = useFitChars(ref, maxChars)
  if (isEmptyContext(info)) return null
  const full = contextText(info)
  const f = fitContext(info, fits)
  const dir = info.direction ? DIRECTION_TEXT[info.direction] : undefined
  const where = f.block !== '' ? (f.device !== undefined ? ` › ${f.block}` : f.block) : ''
  return (
    <div ref={ref} role="group" aria-label="Chart context" title={full} data-chart-context={f.truncated ? 'truncated' : 'full'} className={cn('flex min-w-0 items-center gap-1.5 whitespace-nowrap text-data text-fg-2', className)}>
      <span className="sr-only">{full}</span>
      {info.protocol && (
        <span aria-hidden="true" title={protocolName(info.protocol)} data-context-protocol className="shrink-0 rounded-chip border border-line bg-raised px-1 font-semibold tracking-wide text-fg">
          {protocolCode(info.protocol)}
        </span>
      )}
      {dir && (
        <span aria-hidden="true" title={dir.word} data-context-direction className="shrink-0 rounded-chip border border-line px-1 font-semibold text-fg">
          {dir.glyph} {dir.code}
        </span>
      )}
      <span aria-hidden="true" className="flex min-w-0 items-center gap-1.5">
        {f.device !== undefined && (
          <>
            {info.deviceColour && <span className="inline-block size-2 shrink-0 rounded-full" style={{ background: info.deviceColour }} />}
            <span data-context-device className="shrink-0 font-medium text-fg">
              {f.device}
            </span>
          </>
        )}
        {where !== '' && <span data-context-block className="shrink-0">{where}</span>}
        {f.peer !== '' && (
          <span data-context-peer className="min-w-0 truncate">
            · {f.peer}
          </span>
        )}
        {f.counts !== '' && <span className="shrink-0">· {f.counts}</span>}
      </span>
    </div>
  )
}
