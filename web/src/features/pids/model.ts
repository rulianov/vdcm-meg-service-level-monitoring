import type { PidAlarm, PidBitrate, PidBitrates, PidProgramme, PidStream, PidStructure } from '@/api/pids'

/*
 * What the PID window draws, worked out from the two reads and nothing else (no state, no React): the rows of a programme with
 * its PMT and PCR in place, the match of the bit rates to the rows by PID, the bar scale, the filters, and the one-line summary.
 */

export const hexPid = (pid: number): string => `0x${pid.toString(16).toUpperCase().padStart(4, '0')}`

export interface PidRow {
  /** Unique in the table. */
  key: string
  programmeKey: string
  stream: PidStream
  bitrate: PidBitrate | undefined
}

export interface ProgrammeView {
  programme: PidProgramme
  rows: PidRow[]
  alarms: PidAlarm[]
}

const same = (a: string | undefined, b: string | undefined) => a !== undefined && b !== undefined && a.toLowerCase().replaceAll(/[^a-z0-9]/g, '') === b.toLowerCase().replaceAll(/[^a-z0-9]/g, '')

/**
 * The device answered the bit rate read but sent no per-PID row at all (the server's `no_pid_rates` warning; an empty list with a TS total
 * says the same to an older server). The cells keep their dashes and the window says why.
 */
export function noPerPidRates(b: PidBitrates | undefined): boolean {
  if (!b) return false
  return b.warnings.includes('no_pid_rates') || (b.pids.length === 0 && (b.total !== undefined || b.payload !== undefined))
}

/** The key of the group of rates the structure has no row for, in the folds of the window. */
export const OTHER_KEY = '__other'
/** The group is folded when the window opens only when it has more rows than this. */
export const OTHER_OPEN_MAX = 8

/** A stand-in programme for the rows of the group, so the programme filter can be applied to them (its name matches nothing). */
const OTHER_PROGRAMME: PidProgramme = { key: OTHER_KEY, name: '', ofThisService: false, streams: [], ecm: [] }
export const otherProgramme = (): PidProgramme => OTHER_PROGRAMME

/**
 * The per-PID rates of PIDs no programme row has (the system PIDs: 0 PAT, 1 CAT, 17 SDT, EIT, TDT, NIT, ...), as rows of their own, sorted by
 * PID. The device's name is the type text; the role is `system`. A PID that has a programme row never lands here, whatever entries the
 * device sent for it.
 */
export function otherRows(views: readonly ProgrammeView[], bitrates: PidBitrates | undefined): PidRow[] {
  if (!bitrates) return []
  const known = new Set(views.flatMap((v) => v.rows.map((r) => r.stream.pid)))
  return bitrates.pids
    .map((b, i) => ({ b, i }))
    .filter(({ b }) => !known.has(b.pid))
    .sort((x, y) => x.b.pid - y.b.pid || x.i - y.i)
    .map(({ b, i }) => {
      const type = [b.name, b.esType !== undefined && b.esType !== '--' ? b.esType : undefined].filter((x) => x !== undefined && x !== '').join(' · ')
      const stream: PidStream = { pid: b.pid, roles: ['system'], typeText: type, languages: [], scrambling: 'unknown', ecm: [], missingAtInput: false, alarms: [] }
      return { key: `${OTHER_KEY}/${String(b.pid)}/${String(i)}`, programmeKey: OTHER_KEY, stream, bitrate: b }
    })
}

/** No programme PID has a bit rate although the device did send rows (so they are for other PIDs only). */
export const onlyOtherRates = (views: readonly ProgrammeView[], others: readonly PidRow[]): boolean =>
  others.length > 0 && views.length > 0 && views.every((v) => v.rows.every((r) => r.bitrate === undefined))

/**
 * The bit rate of a row. A PID can come twice (the PCR and the video ES on one PID): take the entry whose name or ES type says what
 * the row is, else the larger current. A row with no entry has none, and a PID with no row is not drawn.
 */
export function bitrateFor(stream: PidStream, entries: readonly PidBitrate[] | undefined): PidBitrate | undefined {
  if (!entries || entries.length === 0) return undefined
  if (entries.length === 1) return entries[0]
  const isEs = stream.roles.some((r) => r !== 'pmt' && r !== 'pcr')
  const score = (e: PidBitrate): number => {
    let s = 0
    if (isEs ? same(e.name, 'ES') : same(e.name, stream.roles.includes('pcr') ? 'PCR' : 'PMT')) s += 2
    if (same(e.esType, stream.typeText) || (stream.deviceType !== undefined && same(e.esType, stream.deviceType))) s += 1
    return s
  }
  return [...entries].sort((a, b) => score(b) - score(a) || (b.current ?? 0) - (a.current ?? 0))[0]
}

/** The stream of a PMT or a PCR PID that is not in the stream list, so that the programme's own PIDs are rows like the rest. */
function syntheticStream(pid: number, role: 'pmt' | 'pcr'): PidStream {
  return { pid, roles: [role], typeText: '', languages: [], scrambling: 'clear', ecm: [], missingAtInput: false, alarms: [] }
}

/** The streams of a programme with its PMT first and its PCR PID present (as its own row when no stream carries it). */
export function programmeStreams(p: PidProgramme): PidStream[] {
  const streams = p.streams.map((s) => ({ ...s, roles: [...s.roles] }))
  if (p.pmt !== undefined) {
    const own = streams.find((s) => s.pid === p.pmt)
    if (own) {
      if (!own.roles.includes('pmt')) own.roles.unshift('pmt')
    } else streams.unshift(syntheticStream(p.pmt, 'pmt'))
  }
  if (p.pcr !== undefined) {
    const own = streams.find((s) => s.pid === p.pcr)
    if (own) {
      if (!own.roles.includes('pcr')) own.roles.unshift('pcr')
    } else streams.push(syntheticStream(p.pcr, 'pcr'))
  }
  // The PMT row leads, whatever order the server used.
  const pmt = streams.findIndex((s) => s.roles.includes('pmt') && s.pid === p.pmt)
  if (pmt > 0) streams.unshift(...streams.splice(pmt, 1))
  return streams
}

export function buildProgrammes(structure: PidStructure, bitrates: PidBitrates | undefined): ProgrammeView[] {
  const byPid = new Map<number, PidBitrate[]>()
  for (const b of bitrates?.pids ?? []) byPid.set(b.pid, [...(byPid.get(b.pid) ?? []), b])
  return structure.programmes.map((programme) => {
    const rows = programmeStreams(programme).map((stream, i) => ({
      key: `${programme.key}/${String(stream.pid)}/${String(i)}`,
      programmeKey: programme.key,
      stream,
      bitrate: bitrateFor(stream, byPid.get(stream.pid)),
    }))
    const seen = new Set<string>()
    const alarms = rows.flatMap((r) => r.stream.alarms).filter((a) => {
      const k = a.id !== '' ? a.id : `${a.name}:${a.severity}`
      if (seen.has(k)) return false
      seen.add(k)
      return true
    })
    return { programme, rows, alarms }
  })
}

/**
 * A row with something to look at: an open alarm on its PID or a failed descrambling. `missingAtInput` is not one: the device's bit that
 * says it has an unverified polarity (docs/DESIGN_PID_LIST.md section 9), so it is never shown as a warning.
 */
export const isProblem = (r: PidRow): boolean => r.stream.alarms.length > 0 || r.stream.scrambling === 'descramble_failed'

export interface RowFilter {
  query: string
  problemsOnly: boolean
  scrambledOnly: boolean
}

export const NO_FILTER: RowFilter = { query: '', problemsOnly: false, scrambledOnly: false }
export const filterActive = (f: RowFilter): boolean => f.query.trim() !== '' || f.problemsOnly || f.scrambledOnly

/** The words a row is searched by: PID in decimal and hex, roles, type, languages, programme name. */
function haystack(r: PidRow, p: PidProgramme): string {
  const s = r.stream
  return [String(s.pid), hexPid(s.pid), s.pid.toString(16), ...s.roles, s.streamTypeHex ?? '', s.typeText, s.deviceType ?? '', ...s.languages.map((l) => l.code), p.name].join(' ').toLowerCase()
}

export function rowMatches(r: PidRow, p: PidProgramme, f: RowFilter): boolean {
  if (f.problemsOnly && !isProblem(r)) return false
  if (f.scrambledOnly && r.stream.scrambling !== 'scrambled') return false
  const q = f.query.trim().toLowerCase()
  return q === '' || q.split(/\s+/).every((word) => haystack(r, p).includes(word))
}

/** Programmes open when the window opens: all of one; of several, the one of the service and any with a problem, else the first. */
export function defaultOpen(views: readonly ProgrammeView[]): Set<string> {
  if (views.length <= 1) return new Set(views.map((v) => v.programme.key))
  const open = views.filter((v) => v.programme.ofThisService || v.rows.some(isProblem)).map((v) => v.programme.key)
  const first = views[0]
  return new Set(open.length > 0 ? open : first ? [first.programme.key] : [])
}

/** The scale of the bars: the largest peak among the rows that pass the filter. */
export function barScale(rows: readonly PidRow[]): number {
  return rows.reduce((m, r) => Math.max(m, r.bitrate?.max ?? 0, r.bitrate?.current ?? 0), 0)
}

export const mbit = (v: number | undefined): string => (v === undefined ? '–' : v.toFixed(3))

/** `1 programme (SID 1), 4 PIDs, none scrambled`. */
export function summaryText(structure: PidStructure): string {
  const views = buildProgrammes(structure, undefined)
  const rows = views.flatMap((v) => v.rows)
  const n = views.length
  const first = views[0]?.programme
  const prog = n === 1 && first?.sid !== undefined ? `1 programme (SID ${String(first.sid)})` : `${String(n)} programme${n === 1 ? '' : 's'}`
  const scrambled = rows.filter((r) => r.stream.scrambling === 'scrambled').length
  return `${prog}, ${String(rows.length)} PID${rows.length === 1 ? '' : 's'}, ${scrambled === 0 ? 'none scrambled' : `${String(scrambled)} scrambled`}`
}
