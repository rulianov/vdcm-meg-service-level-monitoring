/*
 * One colour per alarm type on the P1/P2/P3 graphs, the same in the chips, the chart, the lanes and the
 * tooltip. The colours are the `--alarm-N` tokens (styles/tokens.css); this file decides which alarm gets which
 * slot and which marker shape goes with it, so that colour is never the only cue.
 */

export const ALARM_SLOTS = 12

/** Slots of the alarms the monitor knows from the vDCM catalogue (internal/alarm/policy.go). Slots 1-6 are P1, 7-11 P2, 12 P3. */
const SLOT_OF_TYPE: Record<number, number> = {
  3: 1, // CC Error
  2: 2, // Sync Byte Error
  34: 3, // PAT Error
  9: 4, // PID Error
  55: 5, // TS Loss
  35: 6, // PMT Error
  929: 7, // Transport Error
  933: 8, // PTS Error
  934: 9, // CAT Error
  800: 10, // PTS Discontinuity
  75: 11, // User Selected PCR PID Error
  32: 12, // Unreferenced PID Error
}

/** A small stable hash, so that an alarm the table does not know keeps its colour from load to load. */
function hash(text: string): number {
  let h = 5381
  for (let i = 0; i < text.length; i++) h = ((h << 5) + h + text.charCodeAt(i)) >>> 0
  return h
}

/** Slot 1..ALARM_SLOTS of an alarm type. Unknown alarms get a slot from their name; two of them may share one. */
export function alarmSlot(typeId: number | undefined, name: string): number {
  if (typeId !== undefined) {
    const known = SLOT_OF_TYPE[typeId]
    if (known !== undefined) return known
  }
  return (hash(typeId !== undefined ? `t${String(typeId)}` : `n${name}`) % ALARM_SLOTS) + 1
}

/** `var(--alarm-N)` for an alarm type. */
export const alarmColour = (typeId: number | undefined, name: string): string => `var(--alarm-${String(alarmSlot(typeId, name))})`

export const SHAPES = ['circle', 'square', 'diamond', 'triangle', 'triangle-down', 'plus'] as const
export type Shape = (typeof SHAPES)[number]

/** The marker shape of a slot; the six alarms of P1 and the five of P2 all have different ones. */
export const shapeOfSlot = (slot: number): Shape => SHAPES[slot % SHAPES.length] ?? 'circle'

export const alarmShape = (typeId: number | undefined, name: string): Shape => shapeOfSlot(alarmSlot(typeId, name))

/** SVG path of a marker centred on 0,0 within a box of side `size`. */
export function shapePath(shape: Shape, size: number): string {
  const r = size / 2
  const f = (n: number) => n.toFixed(2)
  switch (shape) {
    case 'circle':
      return `M${f(-r)} 0a${f(r)} ${f(r)} 0 1 0 ${f(size)} 0a${f(r)} ${f(r)} 0 1 0 ${f(-size)} 0Z`
    case 'square':
      return `M${f(-r * 0.85)} ${f(-r * 0.85)}h${f(r * 1.7)}v${f(r * 1.7)}h${f(-r * 1.7)}Z`
    case 'diamond':
      return `M0 ${f(-r * 1.1)}L${f(r * 1.1)} 0L0 ${f(r * 1.1)}L${f(-r * 1.1)} 0Z`
    case 'triangle':
      return `M0 ${f(-r)}L${f(r)} ${f(r * 0.85)}L${f(-r)} ${f(r * 0.85)}Z`
    case 'triangle-down':
      return `M0 ${f(r)}L${f(r)} ${f(-r * 0.85)}L${f(-r)} ${f(-r * 0.85)}Z`
    case 'plus': {
      const t = r * 0.38
      return `M${f(-t)} ${f(-r)}h${f(2 * t)}v${f(r - t)}h${f(r - t)}v${f(2 * t)}h${f(-(r - t))}v${f(r - t)}h${f(-2 * t)}v${f(-(r - t))}h${f(-(r - t))}v${f(-2 * t)}h${f(r - t)}Z`
    }
  }
}
