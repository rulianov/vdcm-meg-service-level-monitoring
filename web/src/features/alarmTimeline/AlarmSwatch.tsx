import { shapePath, type Shape } from './alarmColour'

/** The marker of an alarm type: its shape in its colour. Decorative; the name beside it carries the meaning. */
export function AlarmSwatch({ colour, shape, size = 12, className }: { colour: string; shape: Shape; size?: number; className?: string }) {
  return (
    <svg aria-hidden="true" width={size} height={size} viewBox="-6.5 -6.5 13 13" className={className ?? 'shrink-0'} data-swatch={shape}>
      <path d={shapePath(shape, 10)} style={{ fill: colour }} />
    </svg>
  )
}
