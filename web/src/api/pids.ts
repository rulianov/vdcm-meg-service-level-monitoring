import { queryOptions, skipToken } from '@tanstack/react-query'
import { normaliseNetEndpoint, type NetEndpoint } from '@/domain/netEndpoint'
import { ApiError, apiFetch } from './client'

/*
 * The PID list of an input or an output (docs/DESIGN_PID_LIST.md). Two reads, both on demand and never stored by the
 * monitor, so the window can show the programmes as soon as the structure is in and the bit rates when they arrive:
 *
 *   GET /entities/{entityId}/pids[?serviceId=][&fresh=1]   the structure: `programs` (PMT row first, streams, a PCR-only row), `unreferenced`,
 *                                                          `emm`, `custom`, `alarms`, `readAt`, `stale`; `serviceId` marks `ofThisService`
 *   GET /entities/{entityId}/pids/bitrates[?fresh=1]       {observedAt, unit: "Mbit/s", since: "device reset", pids: [{pid, name?, esType?,
 *                                                          current?, avg?, min?, max?}], total?, payload?, stuffing?, warnings}; a figure not sent is
 *                                                          absent; warning `no_pid_rates`: 200 but not one per-PID row
 *   GET /settings/pids                                     {enabled, ...}: the kill switch (off: both routes answer 404 `disabled`)
 *
 * Errors are problem documents, the code at `errors[0].code` (`error.code` is read too). This file is the one place that knows the wire
 * shapes (docs/DESIGN_PID_LIST.md section 4.3; internal/pids): `normalizePids` and `normalizeBitrates` also accept a few other spellings
 * (`programmes`, `observedAt`, `inputSID`, ...), so an adjustment of the backend lands here and nowhere else. The rest of the web only
 * sees `PidStructure` and `PidBitrates`.
 */

export type PidSide = 'input' | 'output'

/** The entity kinds that have a PID list; every other kind gets no icon and is never asked. */
const SIDE_OF_KIND: Record<string, PidSide> = {
  source: 'input',
  input_service: 'input',
  output_ts: 'output',
  output_service: 'output',
}

/** `input` or `output` for an entity kind that has a PID list, else undefined (processing, profile, packager, loop-through, decode). */
export const pidSide = (kind: string | undefined): PidSide | undefined => (kind === undefined ? undefined : SIDE_OF_KIND[kind])

export type Scrambling = 'clear' | 'scrambled' | 'descrambled' | 'descramble_failed' | 'unknown'

export interface PidAlarm {
  id: string
  name: string
  severity: string
  since?: string
  /** The PIDs the alarm names; empty for an alarm of the input as a whole (PMT Error, UDP Stream Loss). */
  pids: number[]
}

export interface PidLanguage {
  code: string
  audioType?: number
}

export interface PidEcm {
  pid: number
  caSystem?: number
}

export interface PidStream {
  pid: number
  /** Lower case: `pmt`, `pcr`, `video`, `audio`, `data`, ... */
  roles: string[]
  streamType?: number
  /** `0x81`, as the device GUI writes it. */
  streamTypeHex?: string
  /** `DolbyDigital audio`; empty for a PMT. */
  typeText: string
  /** The device's own enum text, kept so a wrong table entry is visible. */
  deviceType?: string
  languages: PidLanguage[]
  scrambling: Scrambling
  ecm: PidEcm[]
  /** Output side: the input PID this stream came from. */
  sourcePid?: number
  /** Output side: the stream is on the output but its PID is missing at the input. */
  missingAtInput: boolean
  /** Open alarms that name this PID. */
  alarms: PidAlarm[]
}

export interface PidProgramme {
  key: string
  sid?: number
  name: string
  pmt?: number
  pcr?: number
  /** The programme of the service the window was opened from. */
  ofThisService: boolean
  streams: PidStream[]
  ecm: PidEcm[]
}

/** An unreferenced, EMM or custom PID. */
export interface PidExtra {
  pid: number
  caSystem?: number
  /** Output side: where it comes from, as text. */
  source?: string
  /** A custom PID: `SID 3, 0x06 private PES`. */
  note?: string
}

export interface PidStructure {
  entityId: string
  side?: PidSide
  label?: string
  protocol?: string
  vdcmId?: string
  vdcmName?: string
  /** When the monitor read the device (ISO). */
  observedAt?: string
  cached: boolean
  /** The last read failed and this is the previous good one. */
  stale: boolean
  ts?: { onId?: number; tsId?: number; address?: string }
  /** Network port or destination of an SRT, RIST or Zixi stream (domain/netEndpoint). */
  endpoint?: NetEndpoint
  programmes: PidProgramme[]
  unreferenced: PidExtra[]
  emm: PidExtra[]
  custom: PidExtra[]
  /** Every open alarm the server joined to the entity, with the PIDs it names. */
  alarms: PidAlarm[]
  warnings: string[]
}

export interface PidBitrate {
  pid: number
  /** `ES`, `PCR`, ... as the device names the component. */
  name?: string
  /** GUI-style text, a different vocabulary from the stream type of the structure (`H264 video`, `--`). */
  esType?: string
  /** A figure the device did not send is absent, not zero. */
  current?: number
  avg?: number
  min?: number
  max?: number
}

export interface BitrateFigures {
  current?: number
  avg?: number
  min?: number
  max?: number
}

export interface PidBitrates {
  entityId: string
  observedAt?: string
  unit: string
  /** `device reset`: the statistics run since the device's last reset, whose time is not exposed. */
  since: string
  pids: PidBitrate[]
  /** The whole TS and its stuffing, when the device gives them. */
  total?: BitrateFigures
  /** An output TS has a payload figure (without the null packets) where an input TS has a total. */
  payload?: BitrateFigures
  stuffing?: BitrateFigures
  stale: boolean
  /** `no_pid_rates`: the device answered but sent no per-PID rows (only the TS total, if that); `ignored_entries`. */
  warnings: string[]
}

// ---- reading what the server sent -----------------------------------------------------------------------------------

type Rec = Record<string, unknown>
const isRec = (v: unknown): v is Rec => typeof v === 'object' && v !== null && !Array.isArray(v)
const list = (v: unknown): unknown[] => (Array.isArray(v) ? v : [])
const text = (v: unknown): string | undefined => (typeof v === 'string' && v !== '' ? v : undefined)
const first = (r: Rec, ...keys: string[]): unknown => {
  for (const k of keys) if (r[k] !== undefined && r[k] !== null) return r[k]
  return undefined
}

/** A number, or a numeric string (the device's own examples show strings in places). */
function num(v: unknown): number | undefined {
  if (typeof v === 'number') return Number.isFinite(v) ? v : undefined
  if (typeof v === 'string' && v.trim() !== '') {
    const n = Number(v)
    return Number.isFinite(n) ? n : undefined
  }
  return undefined
}

/** A PID as a number: `481`, `"481"`, `"0x01E1"` or `{pid: 481}`. */
export function parsePid(v: unknown): number | undefined {
  if (isRec(v)) return parsePid(v.pid)
  if (typeof v === 'string' && /^0x[0-9a-f]+$/i.test(v.trim())) return parseInt(v.trim(), 16)
  return num(v)
}

const SCRAMBLING: readonly string[] = ['clear', 'scrambled', 'descrambled', 'descramble_failed', 'unknown']

function scramblingOf(v: unknown): Scrambling {
  if (v === true) return 'scrambled'
  if (v === false) return 'clear'
  if (typeof v === 'string') {
    const s = v.toLowerCase().replaceAll(/[\s-]/g, '_')
    if (SCRAMBLING.includes(s)) return s as Scrambling
    if (s === 'descrambling_failed' || s === 'not_descrambled') return 'descramble_failed'
  }
  return 'unknown'
}

function ecmOf(v: unknown): PidEcm[] {
  return list(v).flatMap((e) => {
    const pid = parsePid(e)
    if (pid === undefined) return []
    const ca = isRec(e) ? num(first(e, 'caSystem', 'caSystemId', 'caSystem_id', 'ca')) : undefined
    return [{ pid, ...(ca !== undefined && { caSystem: ca }) }]
  })
}

function extrasOf(v: unknown): PidExtra[] {
  return list(v).flatMap((e) => {
    const pid = parsePid(e)
    if (pid === undefined) return []
    const r = isRec(e) ? e : {}
    const ca = num(first(r, 'caSystem', 'caSystemId', 'caSystem_id', 'ca'))
    const src = isRec(r.source) ? text(first(r.source, 'url', 'sourceUrl', 'sourceId')) : text(r.source)
    // A custom PID has an output SID and a stream type where the others have a CA system.
    const sid = num(first(r, 'outputSid', 'outputSID'))
    const type = [text(r.streamTypeHex), text(r.typeText)].filter((x) => x !== undefined).join(' ')
    const note = [sid !== undefined ? `SID ${String(sid)}` : undefined, type !== '' ? type : undefined].filter((x) => x !== undefined).join(', ')
    return [{ pid, ...(ca !== undefined && { caSystem: ca }), ...(src !== undefined && { source: src }), ...(note !== '' && { note }) }]
  })
}

function languagesOf(v: unknown): PidLanguage[] {
  return list(v).flatMap((l) => {
    const code = typeof l === 'string' ? l : isRec(l) ? text(first(l, 'code', 'langCode', 'language')) : undefined
    if (code === undefined || code === '') return []
    const audioType = isRec(l) ? num(l.audioType) : undefined
    return [{ code: code.toLowerCase(), ...(audioType !== undefined && { audioType }) }]
  })
}

function alarmOf(v: unknown): PidAlarm | undefined {
  if (!isRec(v)) return undefined
  const id = text(v.id) ?? ''
  const pids = list(v.pids).flatMap((p) => parsePid(p) ?? [])
  const single = parsePid(v.pid)
  const since = text(first(v, 'since', 'raisedAt', 'startedAt'))
  return {
    id,
    name: text(first(v, 'name', 'alarmName', 'title')) ?? 'Open alarm',
    severity: text(v.severity) ?? 'info',
    ...(since !== undefined && { since }),
    pids: pids.length === 0 && single !== undefined ? [single] : pids,
  }
}

/** Stream type numbers the device sometimes sends with no description; the device's own text wins when it is there. */
const TYPE_TEXT: Record<number, string> = {
  0x01: 'MPEG-1 video', 0x02: 'MPEG-2 video', 0x03: 'MPEG-1 audio', 0x04: 'MPEG-2 Layer 2 audio', 0x05: 'private sections',
  0x06: 'private PES', 0x0f: 'AAC audio (ADTS)', 0x11: 'AAC audio (LATM)', 0x10: 'MPEG-4 video', 0x1b: 'H.264 video',
  0x24: 'H.265 video', 0x33: 'H.266 video', 0x15: 'metadata in PES', 0x81: 'DolbyDigital audio', 0x87: 'DolbyDigital Plus audio', 0x86: 'SCTE-35',
}

/** `DVB_DolbyDigitalAudio` to `DolbyDigital audio`, `MPEG2_Video` to `MPEG2 video`: the device's enum as the GUI would say it. */
export function humanType(descr: string): string {
  const base = descr.replace(/^(DVB|ATSC)_/, '').replaceAll('_', ' ')
  return base.replace(/\s*(Audio|Video|Data)$/, (_, w: string) => ` ${w.toLowerCase()}`).trim()
}

const hex2 = (n: number) => `0x${n.toString(16).toUpperCase().padStart(2, '0')}`

function rolesOf(v: unknown): string[] {
  const items = Array.isArray(v) ? v : typeof v === 'string' ? v.split(/[\s,/+]+/) : []
  return [...new Set(items.flatMap((r) => (typeof r === 'string' && r !== '' ? r.toLowerCase() : [])))]
}

function streamOf(raw: unknown, pidOverride?: number): PidStream | undefined {
  if (!isRec(raw)) return undefined
  const pid = pidOverride ?? parsePid(raw.pid)
  if (pid === undefined) return undefined
  const type = num(raw.streamType)
  const descr = text(first(raw, 'deviceType', 'streamTypeDescr'))
  const typeText = text(raw.typeText) ?? (descr !== undefined && descr !== 'InvalidEsType' ? humanType(descr) : type !== undefined ? (TYPE_TEXT[type] ?? '') : '')
  const hex = text(raw.streamTypeHex) ?? (type !== undefined ? hex2(type) : undefined)
  const sourcePid = parsePid(raw.sourcePid)
  const own: PidAlarm[] = list(raw.alarms).flatMap((a) => alarmOf(a) ?? [])
  const flag = isRec(raw.alarm) ? alarmOf(raw.alarm) : raw.alarm === true ? { id: '', name: 'Open alarm', severity: 'info', pids: [pid] } : undefined
  const alarms = flag ? [...own, flag] : own
  return {
    pid,
    roles: rolesOf(first(raw, 'role', 'roles')),
    ...(type !== undefined && { streamType: type }),
    ...(hex !== undefined && { streamTypeHex: hex }),
    typeText,
    ...(descr !== undefined && { deviceType: descr }),
    languages: languagesOf(first(raw, 'languages', 'language')),
    scrambling: scramblingOf(first(raw, 'scrambled', 'scrambling')),
    ecm: ecmOf(raw.ecm),
    ...(sourcePid !== undefined && { sourcePid }),
    missingAtInput: raw.missingAtInput === true,
    alarms: alarms.map((a) => ({ ...a, pids: a.pids.length === 0 ? [pid] : a.pids })),
  }
}

/** The ids an alarm reference may be: `"a-77"`, `{id}`, or the alarm itself. */
const alarmRefs = (v: unknown): string[] => list(v).flatMap((a) => (typeof a === 'string' ? a : isRec(a) ? (text(a.id) ?? []) : []))

function programmeOf(raw: unknown, index: number, byId: Map<string, PidAlarm>, all: PidAlarm[]): PidProgramme | undefined {
  if (!isRec(raw)) return undefined
  const sid = num(first(raw, 'sid', 'inputSID', 'serviceId', 'programNumber'))
  const pmt = parsePid(first(raw, 'pmt', 'pmtPid'))
  const pcr = parsePid(first(raw, 'pcr', 'pcrPid'))
  const streams = list(raw.streams ?? raw.es).flatMap((s) => {
    const st = streamOf(s)
    if (!st) return []
    // Alarms the server named by id, and any alarm of the list that names this PID, are the same fact from two ends.
    const named = alarmRefs(isRec(s) ? first(s, 'alarmIds', 'alarmRefs') : undefined).flatMap((id) => byId.get(id) ?? [])
    const byPid = all.filter((a) => a.pids.includes(st.pid))
    const seen = new Set<string>()
    const alarms = [...st.alarms, ...named, ...byPid].filter((a) => {
      const k = a.id !== '' ? a.id : `${a.name}:${a.severity}`
      if (seen.has(k)) return false
      seen.add(k)
      return true
    })
    return [{ ...st, alarms }]
  })
  return {
    key: `${String(sid ?? 'x')}:${String(pmt ?? index)}:${String(index)}`,
    ...(sid !== undefined && { sid }),
    name: text(first(raw, 'name', 'serviceName')) ?? (sid !== undefined ? `Programme ${String(sid)}` : `Programme ${String(index + 1)}`),
    ...(pmt !== undefined && { pmt }),
    ...(pcr !== undefined && { pcr }),
    ofThisService: raw.ofThisService === true,
    streams,
    ecm: ecmOf(raw.ecm),
  }
}

/** The wire body of the structure read as the one shape the window draws. Unknown fields are ignored, missing ones are not invented. */
export function normalizePids(raw: unknown, entityId = ''): PidStructure {
  const r = isRec(raw) ? raw : {}
  const alarms = list(r.alarms).flatMap((a) => alarmOf(a) ?? [])
  const byId = new Map(alarms.filter((a) => a.id !== '').map((a) => [a.id, a]))
  const programmes = list(first(r, 'programmes', 'programs', 'services')).flatMap((p, i) => programmeOf(p, i, byId, alarms) ?? [])
  const side = text(r.side) as PidSide | undefined
  const ts = isRec(r.ts) ? r.ts : undefined
  const observedAt = text(first(r, 'observedAt', 'readAt'))
  const vdcmId = text(r.vdcmId)
  const vdcmName = text(r.vdcmName)
  const label = text(r.label)
  const protocol = text(r.protocol)
  const onId = ts ? num(first(ts, 'onId', 'onid', 'ONID')) : undefined
  const tsId = ts ? num(first(ts, 'tsId', 'tsid', 'TSID')) : undefined
  const address = ts ? text(ts.address) : undefined
  const endpoint = normaliseNetEndpoint(r.endpoint)
  return {
    entityId: text(r.entityId) ?? entityId,
    ...((side === 'input' || side === 'output') && { side }),
    ...(label !== undefined && { label }),
    ...(protocol !== undefined && { protocol }),
    ...(vdcmId !== undefined && { vdcmId }),
    ...(vdcmName !== undefined && { vdcmName }),
    ...(observedAt !== undefined && { observedAt }),
    cached: r.cached === true,
    stale: r.stale === true,
    ...(ts && (onId !== undefined || tsId !== undefined || address !== undefined) && { ts: { ...(onId !== undefined && { onId }), ...(tsId !== undefined && { tsId }), ...(address !== undefined && { address }) } }),
    ...(endpoint !== undefined && { endpoint }),
    programmes,
    unreferenced: extrasOf(first(r, 'unreferenced', 'unrefPids', 'unref_pids')),
    emm: extrasOf(first(r, 'emm', 'emmPids', 'emm_pids')),
    custom: extrasOf(first(r, 'custom', 'customPids', 'custom_service_pids')),
    alarms,
    warnings: list(r.warnings).flatMap((w) => text(w) ?? []),
  }
}

function figuresOf(raw: Rec): BitrateFigures {
  // Four numbers as named fields, or the device's own array: current, average, minimum, maximum. A figure not sent stays absent.
  const arr = list(raw.bitrates).map(num)
  const out: BitrateFigures = {}
  for (const [name, i] of [['current', 0], ['avg', 1], ['min', 2], ['max', 3]] as const) {
    const v = num(raw[name]) ?? arr[i]
    if (v !== undefined) out[name] = v
  }
  return out
}

function bitrateOf(raw: unknown): PidBitrate | undefined {
  if (!isRec(raw)) return undefined
  const pid = parsePid(raw.pid)
  if (pid === undefined) return undefined
  const name = text(raw.name)
  const esType = text(raw.esType)
  return { pid, ...(name !== undefined && { name }), ...(esType !== undefined && { esType }), ...figuresOf(raw) }
}

export function normalizeBitrates(raw: unknown, entityId = ''): PidBitrates {
  const r = isRec(raw) ? raw : {}
  const observedAt = text(first(r, 'observedAt', 'readAt'))
  const quad = (v: unknown): BitrateFigures | undefined => {
    if (!isRec(v)) return undefined
    const f = figuresOf(v)
    return Object.keys(f).length > 0 ? f : undefined
  }
  const total = quad(r.total)
  const stuffing = quad(r.stuffing)
  const payload = quad(r.payload)
  return {
    entityId: text(r.entityId) ?? entityId,
    ...(observedAt !== undefined && { observedAt }),
    unit: text(r.unit) ?? 'Mbit/s',
    since: text(r.since) ?? 'device reset',
    pids: list(first(r, 'pids', 'pidBitrates')).flatMap((p) => bitrateOf(p) ?? []),
    ...(total && { total }),
    ...(payload && { payload }),
    ...(stuffing && { stuffing }),
    stale: r.stale === true,
    warnings: list(r.warnings).flatMap((w) => text(w) ?? []),
  }
}

// ---- errors ---------------------------------------------------------------------------------------------------------

export type PidErrorCode =
  | 'not_supported'
  | 'not_permitted'
  | 'device_conflict'
  | 'device_unreachable'
  | 'timeout'
  | 'busy'
  | 'disabled'
  | 'other'

export interface PidFailure {
  code: PidErrorCode
  /** The server's sentence, or ours when it sent none. */
  message: string
  status: number | undefined
}

const KNOWN: readonly string[] = ['not_supported', 'not_permitted', 'device_conflict', 'device_unreachable', 'timeout', 'busy', 'disabled']

/** The code and sentence of a failed read: `error.code`, the problem form `errors[0].code`, else the HTTP status. */
export function pidFailure(error: unknown): PidFailure {
  if (!(error instanceof ApiError)) return { code: 'other', message: error instanceof Error ? error.message : 'The read failed.', status: undefined }
  const body = (error.problem ?? {}) as { error?: { code?: string; message?: string }; errors?: { code?: string; message?: string }[] }
  const code = body.error?.code ?? body.errors?.[0]?.code
  const message = body.error?.message ?? body.errors?.[0]?.message ?? error.problem?.detail
  const byStatus: PidErrorCode = error.status === 504 ? 'timeout' : error.status === 429 ? 'busy' : error.status === 502 ? 'device_unreachable' : 'other'
  return {
    code: code !== undefined && KNOWN.includes(code) ? (code as PidErrorCode) : byStatus,
    message: message ?? error.message,
    status: error.status,
  }
}

// ---- queries --------------------------------------------------------------------------------------------------------

export const pidKeys = {
  structure: (entityId: string, serviceId = '') => ['pids', entityId, 'structure', serviceId] as const,
  bitrates: (entityId: string) => ['pids', entityId, 'bitrates'] as const,
  /** What a failed read taught the page about an entity (no list, not permitted, switched off); see `PidSupport`. */
  support: (entityId: string) => ['pids', entityId, 'support'] as const,
  settings: ['settings', 'pids'] as const,
}

const base = (entityId: string) => `/entities/${encodeURIComponent(entityId)}/pids`

export async function fetchPids(entityId: string, opts: { serviceId?: string; fresh?: boolean; signal?: AbortSignal } = {}): Promise<PidStructure> {
  const params = new URLSearchParams()
  if (opts.serviceId !== undefined && opts.serviceId !== '') params.set('serviceId', opts.serviceId)
  if (opts.fresh === true) params.set('fresh', '1')
  const q = params.toString()
  const raw = await apiFetch<unknown>(`${base(entityId)}${q === '' ? '' : `?${q}`}`, { signal: opts.signal })
  return normalizePids(raw, entityId)
}

export async function fetchPidBitrates(entityId: string, opts: { fresh?: boolean; signal?: AbortSignal } = {}): Promise<PidBitrates> {
  const raw = await apiFetch<unknown>(`${base(entityId)}/bitrates${opts.fresh === true ? '?fresh=1' : ''}`, { signal: opts.signal })
  return normalizeBitrates(raw, entityId)
}

/** The structure changes on the order of minutes; the server caches it for 30 s as well. */
export const PIDS_STALE_MS = 30_000
/** The bit rates move; the server caches them for 5 s. */
export const BITRATES_STALE_MS = 5_000
/** How long a "no list for this one" answer is believed before the icon asks again. */
export const SUPPORT_MEMORY_MS = 10 * 60_000

// A failed read is shown with its own Retry button: no automatic retries against a device the monitor is told to leave alone.
export const pidsQuery = (entityId: string, serviceId?: string) =>
  queryOptions({
    queryKey: pidKeys.structure(entityId, serviceId),
    queryFn: ({ signal }) => fetchPids(entityId, { ...(serviceId !== undefined && { serviceId }), signal }),
    staleTime: PIDS_STALE_MS,
    retry: false,
    refetchOnWindowFocus: false,
  })

export const pidBitratesQuery = (entityId: string) =>
  queryOptions({
    queryKey: pidKeys.bitrates(entityId),
    queryFn: ({ signal }) => fetchPidBitrates(entityId, { signal }),
    staleTime: BITRATES_STALE_MS,
    retry: false,
    refetchOnWindowFocus: false,
  })

/** What the page remembers of an entity that cannot give a list: the reason code and the sentence. It is believed for 10 minutes (its `staleTime`). */
export interface PidSupport {
  code: 'not_supported' | 'not_permitted' | 'disabled'
  message: string
}

/** Reads the memory without ever fetching (`skipToken`): the cache entry is written by the structure read when it fails. */
export const pidSupportQuery = (entityId: string) =>
  queryOptions<PidSupport | null>({
    queryKey: pidKeys.support(entityId),
    queryFn: skipToken,
    staleTime: SUPPORT_MEMORY_MS,
    gcTime: SUPPORT_MEMORY_MS,
  })

/** The kill switch (`GET /settings/pids`, like `/settings/thumbnails`): `{enabled}`. A missing flag or a failed read means on. */
export interface PidSettings {
  enabled?: boolean
}

export const pidSettingsQuery = () =>
  queryOptions({
    queryKey: pidKeys.settings,
    queryFn: ({ signal }) => apiFetch<PidSettings>('/settings/pids', { signal }),
    staleTime: 5 * 60_000,
    retry: false,
    refetchOnWindowFocus: false,
  })
