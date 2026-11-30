import { shapePath, type Shape } from '@/features/alarmTimeline/alarmColour'
import { mixCss } from './chartTheme'
import type { LineStyle } from './series'

interface SwatchProps {
  colour: string
  style?: LineStyle | undefined
  shape?: Shape | undefined
  /** Events are dots, not lines: the swatch is the marker alone, a little larger. */
  dots?: boolean
}

/**
 * The key of a legend entry on a chart whose lines are styled by the caller: the line with its own dash and
 * width and a marker in its shape, so that the entry is identified by pattern and shape and not by colour alone.
 */
export function LegendSwatch({ colour, style, shape = 'circle', dots = false }: SwatchProps) {
  const stroke = mixCss(colour, style?.mix ?? 0)
  if (dots) {
    return (
      <svg aria-hidden="true" width={14} height={14} viewBox="-7 -7 14 14" className="shrink-0" data-swatch={shape} data-colour={colour}>
        <path d={shapePath(shape, 11)} style={{ fill: stroke, stroke: 'var(--bg-surface)', strokeWidth: 1 }} />
      </svg>
    )
  }
  const dash = style?.dash && style.dash.length > 0 ? style.dash.join(' ') : undefined
  return (
    <svg aria-hidden="true" width={26} height={12} viewBox="0 -6 26 12" className="shrink-0" data-swatch={shape} data-dash={dash ?? 'solid'} data-colour={colour} data-width={style?.width ?? 2}>
      <path
        d="M0 0H26"
        style={{ stroke, strokeWidth: style?.width ?? 2, opacity: style?.opacity ?? 1 }}
        {...(dash !== undefined && { strokeDasharray: dash })}
        fill="none"
      />
      <g transform="translate(13 0)">
        <path d={shapePath(shape, 8)} style={{ fill: stroke, stroke: 'var(--bg-surface)', strokeWidth: 1 }} />
      </g>
    </svg>
  )
}
