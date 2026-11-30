import type { ChartSeries } from './series'

/*
 * "What am I looking at": the context line every chart carries (docs/UI_DESIGN.md §4.3). One connection reads
 * `[SRT] [IN] xCoder-03 › Input :25005 · caller 192.0.2.16:34001`; many read `[SRT] [IN] · 5 connections · 3 devices`.
 * The same text heads the chart, the tooltip and the CSV export. Everything here is text: the protocol is a letter
 * code, the direction an arrow glyph with a word, the device a name; the dot beside the name is decoration.
 */

export type Direction = 'in' | 'out'

export interface ChartContextInfo {
  /** Protocol or family name ("SRT", "rist", "TS"); shown as its short letter code. */
  protocol?: string
  direction?: Direction
  /** Device (vDCM) name. */
  device?: string
  /** CSS colour of the device dot (`var(--series-1)`); decoration only, the name is always written. */
  deviceColour?: string
  /** The block on that device: "Input", "Output A". */
  block?: string
  /** Port or address of the block: ":25005". */
  port?: string
  /** The far end of a single connection: "caller 192.0.2.16:34001". */
  peer?: string
  /** More than one connection on the chart: how many. A single connection leaves this out (or 1). */
  connections?: number
  /** Devices behind those connections. */
  devices?: number
}

/** Letter codes of the protocol pill, and the words they stand for (the pill's tooltip and spoken name). */
const PROTOCOLS: Record<string, { code: string; name: string }> = {
  srt: { code: 'SRT', name: 'SRT' },
  rist: { code: 'RIST', name: 'RIST' },
  zixi: { code: 'ZIXI', name: 'Zixi' },
  rtp: { code: 'RTP', name: 'RTP' },
  udp: { code: 'UDP', name: 'UDP' },
  rtmp: { code: 'RTMP', name: 'RTMP' },
  hls: { code: 'HLS', name: 'HLS' },
  ts: { code: 'TS', name: 'Transport stream' },
  fec: { code: 'FEC', name: 'FEC' },
  packager: { code: 'PKG', name: 'Packager' },
  host: { code: 'HOST', name: 'Host' },
  app: { code: 'APP', name: 'Application' },
  process: { code: 'PROC', name: 'Processes' },
  processing: { code: 'PROC', name: 'Processing' },
  abr2ts: { code: 'ABR', name: 'ABR to TS' },
  status: { code: 'STATUS', name: 'Status flags' },
  scrambling: { code: 'SCR', name: 'Scrambling' },
}

/** Short letter code of a protocol: known ones by table, any other upper-cased and cut to 5 characters. */
export function protocolCode(protocol: string): string {
  const known = PROTOCOLS[protocol.trim().toLowerCase()]
  if (known) return known.code
  return protocol.trim().slice(0, 5).toUpperCase()
}

/** The protocol in words, for the pill's tooltip and its spoken name. */
export function protocolName(protocol: string): string {
  return PROTOCOLS[protocol.trim().toLowerCase()]?.name ?? protocol.trim()
}

/** Protocol of a metric from its key (`srt.rtt` is SRT); transport-stream metrics (`input.*`, `output.*`) are TS. */
export function protocolFromMetric(metric: string): string | undefined {
  const group = metric.split('.')[0] ?? ''
  if (group === 'input' || group === 'output') return 'ts'
  return PROTOCOLS[group] ? group : undefined
}

export const DIRECTION_TEXT: Record<Direction, { word: string; code: string; glyph: string }> = {
  in: { word: 'Input', code: 'IN', glyph: '↓' },
  out: { word: 'Output', code: 'OUT', glyph: '↑' },
}

/** Reads the `direction` label of the vDCM (`input`, `output`, `in`, `out`). */
export function readDirection(value: string | undefined): Direction | undefined {
  const v = (value ?? '').trim().toLowerCase()
  if (v === 'in' || v === 'input' || v === 'rx') return 'in'
  if (v === 'out' || v === 'output' || v === 'tx') return 'out'
  return undefined
}

/** Keeps the start and the end of `text` and puts an ellipsis in the middle: the end of an address (the port) is the part that tells. */
export function middleTruncate(text: string, max: number): string {
  if (text.length <= max) return text
  if (max <= 1) return '…'
  const keep = max - 1
  const head = Math.ceil(keep / 2)
  const tail = Math.floor(keep / 2)
  return `${text.slice(0, head)}…${tail > 0 ? text.slice(text.length - tail) : ''}`
}

const connectionsText = (n: number) => `${String(n)} ${n === 1 ? 'connection' : 'connections'}`
const devicesText = (n: number) => `${String(n)} ${n === 1 ? 'device' : 'devices'}`

/** True when the chart stands for several connections (the line names a count instead of one far end). */
export function isMany(info: ChartContextInfo): boolean {
  return (info.connections ?? 1) > 1
}

/** The text after the device name: `Input :25005 · caller 192.0.2.16:34001`, or the counts of a chart with many connections. */
function tailParts(info: ChartContextInfo): { block: string; peer: string; counts: string } {
  const many = isMany(info)
  // Several connections share no single block, so a chart of many without a device names the counts alone.
  const block = many && !info.device ? '' : [info.block, info.port].filter((p): p is string => !!p).join(' ')
  const peer = many ? '' : (info.peer ?? '')
  const counts: string[] = []
  if (many && info.connections !== undefined) counts.push(connectionsText(info.connections))
  if (many && info.devices !== undefined && (info.devices > 1 || !info.device)) counts.push(devicesText(info.devices))
  return { block, peer, counts: counts.join(' · ') }
}

/** The context as one line of text, with brackets: `[SRT] [IN] xCoder-03 › Input :25005 · caller 192.0.2.16:34001`. */
export function contextText(info: ChartContextInfo): string {
  const head: string[] = []
  if (info.protocol) head.push(`[${protocolCode(info.protocol)}]`)
  if (info.direction) head.push(`[${DIRECTION_TEXT[info.direction].code}]`)
  const { block, peer, counts } = tailParts(info)
  const where = info.device ? (block ? `${info.device} › ${block}` : info.device) : block
  const tail = [peer, counts].filter((p) => p !== '')
  const body = [where, ...tail].filter((p) => p !== '')
  // With nothing before the first separator ("[SRT] [IN] · 5 connections") the dot still separates the chips from the counts.
  const lead = head.join(' ')
  if (where === '' && body.length > 0) return `${lead}${lead ? ' ' : ''}· ${body.join(' · ')}`
  return [lead, body.join(' · ')].filter((p) => p !== '').join(' ')
}

/** A context that says nothing: no protocol, direction, device, block or count. */
export function isEmptyContext(info: ChartContextInfo): boolean {
  return contextText(info) === ''
}

export interface FittedContext {
  protocol: string | undefined
  direction: Direction | undefined
  device: string | undefined
  block: string
  peer: string
  counts: string
  /** Something was cut. */
  truncated: boolean
}

/** Length of the fitted line as text (chips included); the budget `maxChars` is measured against it. */
function lineLength(f: Omit<FittedContext, 'truncated'>): number {
  const head = (f.protocol ? protocolCode(f.protocol).length + 3 : 0) + (f.direction ? DIRECTION_TEXT[f.direction].code.length + 4 : 0)
  const where = (f.device ? f.device.length : 0) + (f.device && f.block ? 3 : 0) + f.block.length
  const tail = [f.peer, f.counts].filter((p) => p !== '').reduce((n, p) => n + 3 + p.length, 0)
  return head + where + tail
}

/**
 * Cuts the context to about `maxChars` characters for a narrow header. Order of sacrifice: the far end first (cut in
 * the middle, so the port stays), then the block, and the device name last: it is the part that tells where the chart is
 * from, so it is kept whole as long as at least 8 characters of room remain for everything else.
 */
export function fitContext(info: ChartContextInfo, maxChars: number): FittedContext {
  const tail = tailParts(info)
  const f = { protocol: info.protocol, direction: info.direction, device: info.device, block: tail.block, peer: tail.peer, counts: tail.counts }
  let truncated = false
  const shrink = (key: 'peer' | 'block' | 'device', floor: number) => {
    const over = lineLength(f) - maxChars
    const current = f[key]
    if (over <= 0 || current === undefined || current.length <= floor) return
    f[key] = middleTruncate(current, Math.max(floor, current.length - over))
    truncated = true
  }
  shrink('peer', 8)
  shrink('block', 6)
  shrink('device', 10)
  return { ...f, truncated }
}

/**
 * The context of a chart read from its lines, for charts whose caller says nothing: protocol from the metric key,
 * direction and connection count from the connection of each line, device and block when only one of each is drawn.
 */
export function deriveContext(series: readonly ChartSeries[]): ChartContextInfo {
  const info: ChartContextInfo = {}
  const protocols = new Set(series.map((s) => (s.metric ? protocolFromMetric(s.metric) : undefined)))
  const [protocol] = protocols
  if (protocols.size === 1 && protocol) info.protocol = protocol
  const directions = new Set(series.map((s) => s.connection?.direction))
  const [direction] = directions
  if (directions.size === 1 && direction) info.direction = direction
  const devices = new Map<string, string>()
  const blocks = new Set<string>()
  for (const s of series) {
    if (!s.source) continue
    devices.set(s.source.vdcmId, s.source.vdcmName)
    if (s.source.entityLabel) blocks.add(s.source.entityLabel)
  }
  const [device] = devices.values()
  if (devices.size === 1 && device) info.device = device
  const [block] = blocks
  if (blocks.size === 1 && block) info.block = block
  const keys = new Set(series.flatMap((s) => (s.connection ? [s.connection.key] : [])))
  if (keys.size > 1) {
    info.connections = keys.size
    info.devices = devices.size
  } else if (keys.size === 1) {
    const only = series.find((s) => s.connection)?.connection
    const peer = only?.config ?? only?.peer
    if (peer) info.peer = peer
  }
  return info
}
