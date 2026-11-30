import type { TimeZoneMode } from '@/lib/format'
import { formatLength } from './display'
import { clampWindow } from './ops'
import { isLive, liveSpec, resolveSpec, type TimeSpec } from './spec'
import { formatInstantShort, formatSpanText, zoneName } from './zone'

/*
 * The shared window as the query of one page: the `from` and `to` parameters its API takes, and a sentence that says what
 * the page shows. Pure; the hook `usePageRange` (features/timeWindow) feeds it the URL window, the clock and the zone.
 *
 * A live window sends `from` only (the server's "now" is the end). A frozen window sends both. The API treats the end of
 * the audit log and of the delivery log as exclusive and everywhere else as inclusive: pass `exclusiveTo` for those two and
 * the end is moved by one millisecond, so that an entry at the very end of a window shown as inclusive is still in it.
 */

/** Added to the end of an inclusive window to give the exclusive end the audit log and the delivery log expect. */
export const EXCLUSIVE_END_SHIFT_MS = 1

/**
 * A live window that is longer than the page maximum is cut at the maximum minus this much, because the server's clock
 * runs a little after ours and it rejects a range of more than the maximum (400 days for reports and history).
 */
export const SERVER_SKEW_MS = 60_000

export type RangeSource =
  /** The window of the URL (or a legacy parameter of the page). */
  | 'window'
  /** No window: the page's own default length. */
  | 'default'
  /** No window and the page has no default: every entry. */
  | 'none'

export interface ApiRange {
  source: RangeSource
  live: boolean
  /** The window was longer than the page can show; the start was moved up and the end kept. */
  clipped: boolean
  /** Start and end shown, in ms, after the page maximum and the stable start (see `liveFromStep`). Undefined for `none`. */
  fromMs?: number
  toMs?: number
  /** The start before the page maximum and the rounding, for the sentence. */
  requestedFromMs?: number
  /** The start was rounded down to this step (ms) and the step is large enough to be worth saying so. */
  roundedStepMs?: number
  /** Query parameters, RFC 3339. `to` is absent while the window is live. */
  from?: string
  to?: string
}

/**
 * How far the start of a live relative window is rounded down. A start that moves every second would be a new query every
 * second, and a list that was paged ("Load more") would start again; a start that moves by a twentieth of the window at most
 * keeps the list steady and the window honest. Windows of a day or more keep the old hour rounding of History and Reports.
 */
export function liveFromStep(lengthMs: number): number {
  const HOUR = 3_600_000
  if (lengthMs >= 24 * HOUR) return HOUR
  if (lengthMs >= 6 * HOUR) return 15 * 60_000
  if (lengthMs >= HOUR) return 5 * 60_000
  return 60_000
}

export interface RangeInput {
  /** The window to use (the URL's, or one read from a legacy parameter). */
  spec?: TimeSpec
  nowMs: number
  /** Longest range the page can ask for. */
  maxSeconds?: number
  /** Length of the live window shown when `spec` is undefined. Absent: the page shows every entry. */
  defaultSeconds?: number
  /** The API's `to` is exclusive (audit log, delivery log). */
  exclusiveTo?: boolean
}

export function rangeForApi(input: RangeInput): ApiRange {
  const spec = input.spec ?? (input.defaultSeconds !== undefined ? liveSpec(input.defaultSeconds) : undefined)
  if (spec === undefined) return { source: 'none', live: true, clipped: false }
  const source: RangeSource = input.spec !== undefined ? 'window' : 'default'
  const live = isLive(spec)
  const requested = resolveSpec(spec, input.nowMs)
  const cut = clampWindow(requested, input.maxSeconds)
  const toMs = cut.toMs
  let fromMs = cut.fromMs
  let step = 1
  if (live) {
    if (spec.from.kind === 'rel') {
      step = liveFromStep(toMs - fromMs)
      fromMs = Math.floor(fromMs / step) * step
    }
    if (input.maxSeconds !== undefined) {
      const earliest = toMs - input.maxSeconds * 1000 + SERVER_SKEW_MS
      if (fromMs < earliest) fromMs = Math.ceil(earliest / step) * step
    }
  }
  return {
    source,
    live,
    clipped: cut.clipped,
    fromMs,
    toMs,
    requestedFromMs: requested.fromMs,
    ...(step >= 300_000 && fromMs !== cut.fromMs && { roundedStepMs: step }),
    from: new Date(fromMs).toISOString(),
    ...(!live && { to: new Date(toMs + (input.exclusiveTo === true ? EXCLUSIVE_END_SHIFT_MS : 0)).toISOString() }),
  }
}

const STEP_WORDS: Record<number, string> = { 300_000: '5 min', 900_000: '15 min', 3_600_000: 'hour' }

export interface RangeTextOptions {
  /** What the page says when it shows every entry. */
  noneText?: string
  /** The default length of the page, for the words "this page's default". */
  defaultSeconds?: number
}

/**
 * One sentence for the line under the page title: the window in words, with the zone. A page without a window says that
 * it uses its own default, so nobody takes it for a chosen window.
 */
export function describeRange(range: ApiRange, zone: TimeZoneMode, nowMs: number, spec: TimeSpec | undefined, opts: RangeTextOptions = {}): string {
  const z = zoneName(zone)
  if (range.source === 'none' || range.fromMs === undefined || range.toMs === undefined) {
    return opts.noneText ?? 'No time window is set: entries from any time are shown.'
  }
  const start = formatInstantShort(range.fromMs, zone, nowMs)
  const rounded = range.roundedStepMs === undefined ? '' : ` (start rounded down to the ${STEP_WORDS[range.roundedStepMs] ?? 'step'})`
  if (!range.live) {
    return `Frozen window: ${formatSpanText(range.fromMs, range.toMs, zone, nowMs)} ${z}.`
  }
  if (range.source === 'default') {
    const length = opts.defaultSeconds === undefined ? '' : `the last ${formatLength(opts.defaultSeconds)}, `
    return `No time window is set, so this page shows ${length}${start} to now ${z}${rounded}. Choose a window in the top bar to change it.`
  }
  const lead = range.clipped
    ? 'Window cut to the longest range this page shows'
    : spec?.from.kind === 'rel'
      ? `Last ${formatLength(spec.from.seconds)}`
      : 'Since the chosen start'
  return `${lead}: ${start} to now ${z}${rounded}.`
}
