import type { MetricPoint } from '@/api/metrics'

/*
 * Pure parts of the state charts: the state timeline (Main/Backup, Up/Down over the range) and the state bar
 * (Up Time, Connection Up). Grafana draws these as a "state timeline" and a "bar chart" of the latest value.
 */

/** How a state is toned: always shown together with its word, and with a pattern for the bad ones (never colour alone). */
export type Tone = 'ok' | 'warning' | 'alarm' | 'info' | 'muted'

export interface StateDef {
  label: string
  tone: Tone
}

/** Value (as text, "0", "1") to state. */
export type StateMap = Readonly<Record<string, StateDef>>

export const UP_DOWN: StateMap = {
  '0': { label: 'Down', tone: 'alarm' },
  '1': { label: 'Up', tone: 'ok' },
}

/*
 * State cards whose 0 and 1 do not mean Down and Up. The words follow the vDCM Grafana dashboards (scramble: ECMg and
 * EMMg proxy status) and the exporters (node_timex_sync_status: 1 is synchronised; vdcm_heartbeat running: 1).
 */
export const PACKAGER_ALARM: StateMap = {
  '0': { label: 'Clear', tone: 'ok' },
  '1': { label: 'Alarmed', tone: 'alarm' },
}
export const TIME_SYNC: StateMap = {
  '0': { label: 'Not synchronised', tone: 'warning' },
  '1': { label: 'Synchronised', tone: 'ok' },
}
export const RUNNING: StateMap = {
  '0': { label: 'Not running', tone: 'alarm' },
  '1': { label: 'Running', tone: 'ok' },
}
export const EMMG_PROXY: StateMap = {
  '0': { label: 'Waiting for connect', tone: 'warning' },
  '1': { label: 'Waiting for channel', tone: 'warning' },
  '2': { label: 'Channel open', tone: 'ok' },
}
export const ECMG_PROXY: StateMap = {
  '0': { label: 'Closed', tone: 'alarm' },
  '1': { label: 'Trying to connect', tone: 'warning' },
  '2': { label: 'Establishing channel', tone: 'warning' },
  '3': { label: 'Channel open', tone: 'ok' },
}

/** Zixi receiver source selection (`vdcm_zixi_source_selection_gauge`): the Grafana "Main / BU" mapping is 1 Main, 2 BU. */
export const ZIXI_SOURCE: StateMap = {
  '1': { label: 'Main', tone: 'ok' },
  '2': { label: 'Backup', tone: 'warning' },
}

/** Main or backup as the status flags say it (0 Main, 1 Backup): which of the two inputs carries the stream. */
export const MAIN_BACKUP: StateMap = {
  '0': { label: 'Main', tone: 'ok' },
  '1': { label: 'Backup', tone: 'warning' },
}

/*
 * The status flags of the vDCM (`vdcm_ts_status_gauge`, `vdcm_service_status_gauge`). Every flag is a series of its own,
 * told apart by the `type` label, and each flag has its own meaning for 0 and 1: the loss flags are 0 when all is well,
 * "present" is 1 when all is well, so one Up/Down map for all of them reads half of them backwards. The words follow the
 * vDCM Grafana dashboard "Channel state summary" (reference/grafana-dashboards/vn-linear-channel-state-summary-consul.json).
 */
export interface FlagDef {
  /** What the row is called: the flag, with the side of the block it describes (input or output, TS or service). */
  name: string
  /** One line: what the flag says. */
  meaning: string
  states: StateMap
}

const ACTIVE: StateDef = { label: 'Active', tone: 'ok' }
const MAIN: StateDef = { label: 'Main', tone: 'ok' }

/** Flag (`type` label) to its name, meaning and states. The raised state is never "Down": it says what is wrong. */
export const STATUS_FLAGS: Readonly<Record<string, FlagDef>> = {
  // Stream (TS) flags, `vdcm_ts_status_gauge`
  Input_TSStatus: {
    name: 'Input TS status',
    meaning: 'The combined state of the input stream: OK, backup lost, running on the backup, stream lost, or lost and on the backup.',
    states: {
      '0': { label: 'OK', tone: 'ok' },
      '1': { label: 'Backup loss', tone: 'warning' },
      '2': { label: 'In backup', tone: 'warning' },
      '3': { label: 'TS loss', tone: 'alarm' },
      '4': { label: 'TS loss, in backup', tone: 'alarm' },
    },
  },
  Input_TSLoss: {
    name: 'Input TS loss',
    meaning: 'Raised while the input stream is lost.',
    states: { '0': ACTIVE, '1': { label: 'TS loss', tone: 'alarm' } },
  },
  Input_InBackup: {
    name: 'Input on backup',
    meaning: 'Raised while the backup input, not the main one, carries the stream.',
    states: { '0': MAIN, '1': { label: 'Backup', tone: 'warning' } },
  },
  Input_BULoss: {
    name: 'Backup input loss',
    meaning: 'Raised while the backup input of the stream is lost.',
    states: { '0': { label: 'No backup loss', tone: 'ok' }, '1': { label: 'Backup loss', tone: 'warning' } },
  },
  Output_TSLoss: {
    name: 'Output TS loss',
    meaning: 'Raised while the output stream is lost.',
    states: { '0': ACTIVE, '1': { label: 'TS loss', tone: 'alarm' } },
  },
  // Service flags, `vdcm_service_status_gauge`
  Input_Svc_Present: {
    name: 'Input service present',
    meaning: 'The service is seen in the input stream; it is 0 while the stream does not carry it (also on a standby input).',
    states: { '0': { label: 'Not present', tone: 'warning' }, '1': { label: 'Present', tone: 'ok' } },
  },
  Input_Svc_Loss: {
    name: 'Input service loss',
    meaning: 'Raised while the service has disappeared from the input stream.',
    states: { '0': ACTIVE, '1': { label: 'Service loss', tone: 'alarm' } },
  },
  Output_InBackup: {
    name: 'Output on backup',
    meaning: 'Raised while the output takes its service from the backup.',
    states: { '0': MAIN, '1': { label: 'Backup', tone: 'warning' } },
  },
  Output_Svc_Loss: {
    name: 'Output service loss',
    meaning: 'Raised while the output has lost the service.',
    states: { '0': ACTIVE, '1': { label: 'Service loss', tone: 'alarm' } },
  },
  Output_Svc_Scrambled: {
    name: 'Output service scrambled',
    meaning: 'Raised while the output service is scrambled.',
    states: { '0': { label: 'Clear', tone: 'ok' }, '1': { label: 'Scrambled', tone: 'info' } },
  },
}

/** A flag this version does not know (a newer vDCM): only the value, no claim about which value is good. */
const UNKNOWN_FLAG_STATES: StateMap = { '0': { label: 'Off', tone: 'info' }, '1': { label: 'On', tone: 'info' } }

/** The flag a series is, from its labels; undefined when it is not a status flag (no `type` label). */
export function flagOf(labels: Readonly<Record<string, string>> | undefined): FlagDef | undefined {
  const type = labels?.type
  if (!type) return undefined
  const known = STATUS_FLAGS[type]
  if (known) return known
  // Only the flag families have a `type` label of the shape Input_/Output_; anything else is not ours to name.
  if (!/^(Input|Output)_/.test(type)) return undefined
  return { name: type.replaceAll('_', ' '), meaning: 'A flag this version does not know: 0 is off, 1 is on.', states: UNKNOWN_FLAG_STATES }
}

/** `Input service loss (TS :25000, service 1)`: the row name of a flag, with the stream and service it describes. */
export function flagLabel(labels: Readonly<Record<string, string>>): string | undefined {
  const flag = flagOf(labels)
  if (!flag) return undefined
  const where = [labels.TS ? `TS ${labels.TS}` : '', labels.service_id ? `service ${labels.service_id}` : ''].filter(Boolean).join(', ')
  return where ? `${flag.name} (${where})` : flag.name
}

/*
 * `vdcm_output_service_scrambling_info_gauge` (panel "Output Service Algorithm mode"): the value is not a state, it is
 * 0 on every series; the information is in the labels. Grafana shows a table; the words are its value mappings
 * (vn-linear-scramble-consul.json): mode 0 Scrambling, 1 Descrambling; algorithm 0..9 as below.
 */
export const SCRAMBLING_ALGORITHMS: Readonly<Record<string, string>> = {
  '0': 'CSA',
  '1': 'Pylon DES',
  '2': 'PowerKey DES',
  '3': 'AES - ATIS',
  '4': 'AES - ECB With Clear Tail',
  '5': 'AES - ECB With Clear Head',
  '6': 'AES - CISSA',
  '7': 'AES - LSA',
  '8': 'CSAv3',
  '9': 'SPAR',
}
const SCRAMBLING_MODES: Readonly<Record<string, string>> = { '0': 'Scrambling', '1': 'Descrambling' }

/** The setting is shown as a bar, not as good or bad: every value reads "Set". */
export const SCRAMBLING_SETTING: StateMap = {
  '0': { label: 'Set', tone: 'info' },
  '1': { label: 'Set', tone: 'info' },
}

/** `CSA · Scrambling (TS :26000, service 1)`; undefined when the series is not a scrambling setting. */
export function scramblingLabel(labels: Readonly<Record<string, string>>): string | undefined {
  if (labels.scramblingAlgorithm === undefined) return undefined // `mode` alone is the CPU mode, the cipher mode needs the algorithm beside it
  const algorithm = SCRAMBLING_ALGORITHMS[labels.scramblingAlgorithm] ?? (labels.scramblingAlgorithm ? `Algorithm ${labels.scramblingAlgorithm}` : '')
  const mode = SCRAMBLING_MODES[labels.mode ?? ''] ?? (labels.mode ? `Mode ${labels.mode}` : '')
  const what = [algorithm, mode].filter(Boolean).join(' · ')
  if (!what) return undefined
  const where = [labels.TS ? `TS ${labels.TS}` : '', labels.service_id ? `service ${labels.service_id}` : ''].filter(Boolean).join(', ')
  return where ? `${what} (${where})` : what
}

const NO_DATA: StateDef = { label: 'No data', tone: 'muted' }

export interface Segment {
  /** Unix seconds. */
  from: number
  to: number
  /** The state's value as text, or null for a stretch without samples. */
  value: string | null
  def: StateDef
}

/** The state of a value: its entry in the map, else a neutral "State N". */
export function stateOf(map: StateMap, value: number): StateDef {
  const key = String(Math.round(value))
  return map[key] ?? { label: `State ${key}`, tone: 'info' }
}

/**
 * Consecutive steps with the same state become one segment; a hole of more than two steps is a "No data" segment,
 * never a guess. The newest seconds the store has not served yet (under two steps) do not count as a hole.
 */
export function buildSegments(points: readonly MetricPoint[], step: number, window: { from: number; to: number }, map: StateMap): Segment[] {
  const have = points
    .filter((p): p is readonly [number, number] => p[1] !== null && Number.isFinite(p[1]) && p[0] <= window.to)
    .sort((a, b) => a[0] - b[0])
  const out: Segment[] = []
  const push = (from: number, to: number, value: string | null, def: StateDef) => {
    if (to <= from) return
    const last = out[out.length - 1]
    if (last && last.value === value && last.to === from) last.to = to
    else out.push({ from, to, value, def })
  }
  let cursor = window.from
  for (const [t, v] of have) {
    const from = Math.max(t, window.from)
    const to = Math.min(t + step, window.to)
    if (to <= from) continue
    if (from - cursor > 2 * step) push(cursor, from, null, NO_DATA)
    else if (from > cursor) {
      // A hole of up to two steps belongs to the sample before it; before the first sample there is nothing to extend.
      const last = out[out.length - 1]
      if (last) last.to = from
    }
    push(from, to, String(Math.round(v)), stateOf(map, v))
    cursor = to
  }
  if (window.to - cursor > 2 * step) push(cursor, window.to, null, NO_DATA)
  return out
}

/** Share of the window each state holds, for the summary: `{ Up: 0.98, Down: 0.02 }` by label, no-data included. */
export function stateShares(segments: readonly Segment[], window: { from: number; to: number }): Map<string, number> {
  const span = Math.max(window.to - window.from, 1)
  const out = new Map<string, number>()
  for (const s of segments) out.set(s.def.label, (out.get(s.def.label) ?? 0) + (s.to - s.from) / span)
  return out
}

/** `6 d 3 h`, `3 h 5 min`, `45 s`: the two largest units of a duration; `–` for no number. */
export function formatDuration(seconds: number | null | undefined): string {
  if (seconds === null || seconds === undefined || !Number.isFinite(seconds) || seconds < 0) return '–'
  const total = Math.round(seconds)
  const d = Math.floor(total / 86400)
  const h = Math.floor((total % 86400) / 3600)
  const m = Math.floor((total % 3600) / 60)
  const s = total % 60
  if (d > 0) return h > 0 ? `${String(d)} d ${String(h)} h` : `${String(d)} d`
  if (h > 0) return m > 0 ? `${String(h)} h ${String(m)} min` : `${String(h)} h`
  if (m > 0) return s > 0 && m < 10 ? `${String(m)} min ${String(s)} s` : `${String(m)} min`
  return `${String(s)} s`
}

/** The unit of an uptime value to seconds (the lab's SRT `uptime` is most likely milliseconds, which the catalogue has not confirmed). */
export function toSeconds(value: number, unit: string): number {
  switch (unit) {
    case 'ms':
      return value / 1000
    case 'us':
      return value / 1e6
    case 'min':
      return value * 60
    case 'h':
      return value * 3600
    default:
      return value
  }
}
