/*
 * The real network endpoint of an SRT, RIST or Zixi stream (docs/DESIGN_STREAM_ENDPOINTS.md): the UDP port a listener waits on, or the
 * host and port a caller sends to or pulls from. The label of an entity (`OUT RIST listener :26000`) carries the device's internal port and
 * never changes; the endpoint is a separate field, `EntityRef.endpoint`, shown next to it after the word `net`.
 *
 * The server builds the grammar (internal/netendpoint: `text` is the short form with its arrow, `detail` the sentence). Nothing here
 * re-implements it: this module reads the field defensively, joins the backup leg, and cuts a text to a width. A stream ID is never part
 * of it.
 */

export type NetMode = 'listener' | 'caller' | 'rendezvous'

/** One leg of an endpoint: the main one, or the backup of dual streaming / hitless merge. */
export interface NetLeg {
  mode: NetMode
  /** The listen port (listener), the destination or source port (caller), the shared port (rendezvous). */
  port: number
  /** The remote end of a caller or a rendezvous. */
  host?: string
  /** A listener on one address, and the interface it is on. */
  bind?: string
  iface?: string
  /** A caller with a fixed local port. */
  localPort?: number
  /** Short form with its arrow: `:34004`, `→ 203.0.113.12:5000`, `← 192.0.2.16:34001`, `↔ host:port`. */
  text: string
  /** The whole sentence, for tooltips, the Selected panel and screen readers. */
  detail: string
}

export interface NetEndpoint extends NetLeg {
  /** RIST only: `Simple` or `Main`. */
  profile?: string
  backup?: NetLeg
}

const MODES: readonly string[] = ['listener', 'caller', 'rendezvous']
const isRec = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v)
const str = (v: unknown): string | undefined => (typeof v === 'string' && v.trim() !== '' ? v : undefined)
const int = (v: unknown): number | undefined => (typeof v === 'number' && Number.isFinite(v) ? v : undefined)

function legOf(raw: unknown): NetLeg | undefined {
  if (!isRec(raw)) return undefined
  const mode = str(raw.mode)
  const text = str(raw.text)
  const port = int(raw.port)
  // A stream without a usable text gets none: the screen shows nothing rather than a half sentence.
  if (mode === undefined || !MODES.includes(mode) || text === undefined || port === undefined) return undefined
  const host = str(raw.host)
  const bind = str(raw.bind)
  const iface = str(raw.iface)
  const localPort = int(raw.localPort)
  return {
    mode: mode as NetMode,
    port,
    ...(host !== undefined && { host }),
    ...(bind !== undefined && { bind }),
    ...(iface !== undefined && { iface }),
    ...(localPort !== undefined && { localPort }),
    text,
    detail: str(raw.detail) ?? text,
  }
}

/** The `endpoint` of an entity as the page uses it; undefined for an absent, null or unreadable one (an older server, a UDP stream). */
export function normaliseNetEndpoint(raw: unknown): NetEndpoint | undefined {
  const main = legOf(raw)
  if (main === undefined || !isRec(raw)) return undefined
  const profile = str(raw.profile)
  const backup = legOf(raw.backup)
  return { ...main, ...(profile !== undefined && { profile }), ...(backup !== undefined && { backup }) }
}

/** The same object when it has no `endpoint`; otherwise a copy whose `endpoint` is the normalised one (or gone, when it could not be read). */
export function normaliseRef<T extends { endpoint?: unknown }>(ref: T): T {
  if (typeof ref !== 'object' || !('endpoint' in ref)) return ref
  const { endpoint, ...rest } = ref
  const ep = normaliseNetEndpoint(endpoint)
  return (ep ? { ...rest, endpoint: ep } : rest) as T
}

const PLUS = ' + '

/** Text of the main leg alone (the compact tiles draw only this). The server joins the legs into `text`; an older shape that does not is joined by `netJoined`. */
function mainText(ep: NetEndpoint): string {
  const b = ep.backup
  if (b !== undefined && ep.text.endsWith(PLUS + b.text)) return ep.text.slice(0, ep.text.length - PLUS.length - b.text.length)
  return ep.text
}

/** The short form of the whole endpoint, backup leg included: `:34004`, `→ 203.0.113.12:5000 + → 203.0.113.13:5000`. */
export function netJoined(ep: NetEndpoint): string {
  const b = ep.backup
  return b === undefined || ep.text.endsWith(PLUS + b.text) ? ep.text : ep.text + PLUS + b.text
}

/** The short form with the word `net` in front (`net :34004`, `net → host:port`); `prefix: false` for a column or a field already named for it. */
export function netText(ep: NetEndpoint, o: { prefix?: boolean } = {}): string {
  const t = netJoined(ep)
  return o.prefix === false ? t : `net ${t}`
}

/** The sentence, with the backup stream's after it. For a tooltip, the Selected panel, Path as text and the accessible name. */
export function netTitle(ep: NetEndpoint): string {
  const b = ep.backup
  return b === undefined || ep.detail.includes(b.detail) ? ep.detail : `${ep.detail} Backup stream: ${b.detail}`
}

/** The value of the Selected panel's Network row: `listener :34004`, `caller → 203.0.113.12:5000`. */
export function netRowText(ep: NetEndpoint): string {
  const main = `${ep.mode} ${mainText(ep)}`
  const b = ep.backup
  return b === undefined ? main : `${main}${PLUS}${b.mode} ${b.text}`
}

/** `Path as text` and the origin chain: `OUT RIST listener :26000 (net :34004)`. */
export function withNet(label: string, ep: NetEndpoint | undefined): string {
  return ep === undefined ? label : `${label} (${netText(ep)})`
}

/**
 * Cuts the middle out of an address so that its end, the port, stays: `203.0.113.12:5000` in 12 characters is `203.…12:5000`. The part from the
 * last colon on and two characters before it are kept as long as the room allows.
 */
export function middleEllipsis(text: string, max: number): string {
  if (text.length <= max) return text
  if (max <= 1) return '…'
  const colon = text.lastIndexOf(':')
  const portLen = colon < 0 ? 0 : text.length - 1 - colon
  const tail = Math.max(1, Math.min(portLen + 3, max - 2))
  const head = max - 1 - tail
  return `${text.slice(0, Math.max(head, 0))}…${text.slice(text.length - tail)}`
}

/**
 * The text of a compact tile in `maxChars` characters: `net :34004` when it fits, else the arrow form without the word (`→ 203.…12:5000`) or
 * the word and a cut address (`net 203.0…4:34004`). Only the main leg: a tile has no room for two.
 */
export function compactNet(ep: NetEndpoint, maxChars: number): string {
  const main = mainText(ep)
  const full = `net ${main}`
  if (full.length <= maxChars) return full
  const arrow = /^(→|←|↔) (.+)$/.exec(main)
  const head = arrow ? `${arrow[1] ?? ''} ` : 'net '
  const addr = arrow ? (arrow[2] ?? '') : main
  if (head.length + addr.length <= maxChars) return head + addr
  return head + middleEllipsis(addr, Math.max(maxChars - head.length, 3))
}
