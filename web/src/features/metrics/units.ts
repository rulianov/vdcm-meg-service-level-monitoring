/*
 * Unit-aware number formatting for charts (UI_DESIGN §3.5). The catalogue names the unit of each metric
 * (internal/metrics/metrics.yaml): bit/s, bytes, bytes/s, %, ratio, s, ms, us, C, and counts or rates such
 * as errors/s, packets/s, clients, processes. A unit becomes a ladder of steps; an axis picks one step from
 * the largest value on it, so ticks read `4.8`, `5.0` under the unit label `Mb/s`.
 */

export interface UnitStep {
  /** Divide the value by this to get the number shown. */
  factor: number
  /** Unit text for numbers at this step. */
  label: string
}

const SI = (unit: string): UnitStep[] => [
  { factor: 1, label: unit },
  { factor: 1e3, label: `k${unit}` },
  { factor: 1e6, label: `M${unit}` },
  { factor: 1e9, label: `G${unit}` },
  { factor: 1e12, label: `T${unit}` },
]

/** Counts and rates (`errors/s`, `clients`, ``): "k" and "M" go in front of the noun. */
const COUNT = (unit: string): UnitStep[] => [
  { factor: 1, label: unit },
  { factor: 1e3, label: unit === '' ? 'k' : `k ${unit}` },
  { factor: 1e6, label: unit === '' ? 'M' : `M ${unit}` },
]

const LADDERS: Record<string, UnitStep[]> = {
  'bit/s': SI('b/s'),
  // The UI shows bit rates as b/s, kb/s, Mb/s (§3.5).
  bytes: SI('B'),
  'bytes/s': SI('B/s'),
  '%': [{ factor: 1, label: '%' }],
  // A ratio of 0..1 is shown as a percentage.
  ratio: [{ factor: 0.01, label: '%' }],
  s: [
    { factor: 1e-6, label: 'µs' },
    { factor: 1e-3, label: 'ms' },
    { factor: 1, label: 's' },
    { factor: 60, label: 'min' },
    { factor: 3600, label: 'h' },
  ],
  ms: [
    { factor: 1, label: 'ms' },
    { factor: 1000, label: 's' },
  ],
  us: [
    { factor: 1, label: 'µs' },
    { factor: 1e3, label: 'ms' },
    { factor: 1e6, label: 's' },
  ],
  C: [{ factor: 1, label: '°C' }],
}

export function ladderOf(unit: string): UnitStep[] {
  return LADDERS[unit] ?? COUNT(unit)
}

/** The step whose numbers stay readable for values up to `maxAbs`: the largest factor that does not shrink it below 1. */
export function pickStep(unit: string, maxAbs: number): UnitStep {
  const ladder = ladderOf(unit)
  let chosen = ladder[0] ?? { factor: 1, label: unit }
  if (!Number.isFinite(maxAbs) || maxAbs <= 0) return unit === 's' ? (ladder[2] ?? chosen) : chosen
  for (const step of ladder) if (maxAbs / step.factor >= 1) chosen = step
  return chosen
}

/** A number with a precision that suits its size: 123, 12.3, 1.23, 0.123 (no trailing zeros). */
export function formatNumber(value: number): string {
  if (value === 0) return '0'
  const abs = Math.abs(value)
  const text = value.toFixed(abs >= 100 ? 0 : abs >= 10 ? 1 : abs >= 1 ? 2 : 3)
  return text.includes('.') ? text.replace(/0+$/, '').replace(/\.$/, '') : text
}

/** Axis tick: the value on a given step, without the unit (the unit is in the chart header). */
export function formatTick(value: number, step: UnitStep): string {
  return formatNumber(value / step.factor)
}

/** A value with its unit at its own best step: `4.78 Mb/s`, `192 kb/s`, `12.5 %`, `3 errors/s`. */
export function formatValue(unit: string, value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value)) return '–'
  const step = pickStep(unit, Math.abs(value))
  const text = formatNumber(value / step.factor)
  return step.label === '' ? text : `${text} ${step.label}`
}

/** The length of a step as text for a chart subtitle: `15 s`, `5 min`, `2 h`, `1 day`. */
export function formatStepLength(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return ''
  const unit = (size: number, name: string) => {
    const n = seconds / size
    return Number.isInteger(n) ? `${String(n)} ${name}` : null
  }
  if (seconds >= 86400) return unit(86400, seconds === 86400 ? 'day' : 'days') ?? unit(3600, 'h') ?? `${String(seconds)} s`
  if (seconds >= 3600) return unit(3600, 'h') ?? unit(60, 'min') ?? `${String(seconds)} s`
  if (seconds >= 60) return unit(60, 'min') ?? `${String(seconds)} s`
  return `${String(seconds)} s`
}

/** A number of events as whole digits, grouped by thousands: `3`, `1 204`. */
export function formatCount(value: number): string {
  return Math.round(value).toLocaleString('en-US').replace(/,/g, ' ')
}

/**
 * Events with the noun the catalogue names: `1 CC error`, `3 CC errors`. The catalogue unit is the plural
 * (`CC errors`); a count of one drops a trailing `s`, which is right for every unit in metrics.yaml.
 */
export function formatEvents(unit: string, value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value)) return '–'
  const n = Math.round(value)
  const noun = n === 1 && unit.endsWith('s') ? unit.slice(0, -1) : unit
  return noun === '' ? formatCount(n) : `${formatCount(n)} ${noun}`
}

/**
 * What an events chart counts: the catalogue still names a counter's rate unit (`packets/s`) until the metric is flipped to
 * `events`; the dots count packets in a step, not packets per second, so the per-second tail goes.
 */
export function eventsUnit(unit: string): string {
  return unit.replace(/\s*\/\s*(s|sec|second)$/i, '')
}
