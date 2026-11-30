import type { MetricsSeries } from '@/api/metrics'
import { connectionColour, connectionOf, peerText, type ConnectionName } from './connections'
import { protocolFromMetric, type Direction } from './context'
import { eventsSummary, seriesStats } from './series'

/*
 * The connection roster of a section: one row per connection, with what an operator wants first (is it up, how
 * much does it carry, how much was lost in the range, how far away is it). Built from the series the section's
 * charts already loaded; the roster asks for nothing.
 */

export type LinkState = 'up' | 'down' | 'unknown'

export interface RosterRow {
  /** Connection key; what `onFilter` is called with. */
  key: string
  deviceId: string
  device: string
  block: string
  /** Port or address of the block, when the caller knows it (`addressOf`). */
  address?: string
  direction?: Direction
  /** Protocol code source ("srt"), from the metric keys of the row's series. */
  protocol?: string
  /** `← 192.0.2.16` or the config text: the far end. */
  peer: string
  state: LinkState
  /** Newest bit rate, bit/s. */
  bitrate: number | null
  /** Events (lost packets) in the range; null when no loss metric was loaded for the connection. */
  lost: number | null
  /** `lost` is the rate times the step, not a count (the metric is still a per-second rate). */
  lostEstimated: boolean
  /** Newest round-trip time, ms. */
  rtt: number | null
  /** Bit rate over the range, oldest first, for the sparkline. */
  spark: number[]
  colour: string
}

export interface RosterOptions {
  /** Port or address of a block, by entity id: ":25005". */
  addressOf?: (entityId: string, connection: ConnectionName) => string | undefined
  /** Colours by connection key (`connectionColours`). */
  colours?: ReadonlyMap<string, string>
  /** Step of the answer in seconds: only used to estimate loss when the metric is still served as a rate. */
  step?: number
}

const suffix = (metric: string) => metric.slice(metric.lastIndexOf('.') + 1)
const MAX_SPARK = 60

/** Thins a long series to at most `MAX_SPARK` samples, keeping the first and the last. */
function thin(values: number[]): number[] {
  if (values.length <= MAX_SPARK) return values
  return Array.from({ length: MAX_SPARK }, (_, i) => values[Math.round((i * (values.length - 1)) / (MAX_SPARK - 1))] ?? 0)
}

/** One row for each connection found in `series` (series without a connection are ignored). */
export function buildRoster(series: readonly MetricsSeries[], options: RosterOptions = {}): RosterRow[] {
  const rows = new Map<string, RosterRow>()
  const connected = new Map<string, number | null>()
  const step = options.step
  for (const s of series) {
    const connection = connectionOf(s)
    if (!connection) continue
    let row = rows.get(connection.key)
    if (!row) {
      const address = s.entity ? options.addressOf?.(s.entity.entityId, connection) : undefined
      const protocol = protocolFromMetric(s.metric)
      row = {
        key: connection.key,
        deviceId: connection.deviceId,
        device: connection.device,
        block: connection.block,
        ...(address && { address }),
        ...(connection.direction && { direction: connection.direction }),
        ...(protocol && { protocol }),
        peer: peerText(connection),
        state: 'unknown',
        bitrate: null,
        lost: null,
        lostEstimated: false,
        rtt: null,
        spark: [],
        colour: options.colours?.get(connection.key) ?? connectionColour(connection.key),
      }
      rows.set(connection.key, row)
    }
    const stats = seriesStats(s.points)
    switch (suffix(s.metric)) {
      case 'connected':
        connected.set(connection.key, stats.latest?.v ?? null)
        break
      case 'bitrate':
        row.bitrate = stats.latest?.v ?? null
        row.spark = thin(
          s.points
            .filter((p): p is readonly [number, number] => p[1] !== null && Number.isFinite(p[1]))
            .sort((a, b) => a[0] - b[0])
            .map((p) => p[1]),
        )
        break
      case 'rtt':
        row.rtt = stats.latest?.v ?? null
        break
      case 'lost':
        if (s.kind === 'events') row.lost = (row.lost ?? 0) + eventsSummary(s.points).total
        else if (step !== undefined) {
          row.lost = (row.lost ?? 0) + s.points.reduce((sum, [, v]) => sum + (v !== null && Number.isFinite(v) && v > 0 ? v * step : 0), 0)
          row.lostEstimated = true
        }
        break
      default:
        break
    }
  }
  for (const row of rows.values()) {
    const flag = connected.get(row.key)
    if (flag !== undefined && flag !== null) row.state = flag >= 0.5 ? 'up' : 'down'
    else if (row.bitrate !== null) row.state = row.bitrate > 0 ? 'up' : 'down'
  }
  return [...rows.values()].sort(
    (a, b) =>
      a.device.localeCompare(b.device, undefined, { numeric: true }) ||
      a.block.localeCompare(b.block, undefined, { numeric: true }) ||
      a.peer.localeCompare(b.peer, undefined, { numeric: true }),
  )
}

/** The context of a roster or a chart that shows these rows: protocol and direction when they agree, device and counts. */
export function rosterContext(rows: readonly RosterRow[]): { protocol?: string; direction?: Direction; device?: string; connections: number; devices: number } {
  const protocols = new Set(rows.map((r) => r.protocol))
  const directions = new Set(rows.map((r) => r.direction))
  const devices = new Map(rows.map((r) => [r.deviceId, r.device]))
  const [protocol] = protocols
  const [direction] = directions
  const [device] = devices.values()
  return {
    ...(protocols.size === 1 && protocol && { protocol }),
    ...(directions.size === 1 && direction && { direction }),
    ...(devices.size === 1 && device && { device }),
    connections: rows.length,
    devices: devices.size,
  }
}
