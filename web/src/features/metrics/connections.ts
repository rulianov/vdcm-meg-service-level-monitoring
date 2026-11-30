import type { MetricsSeries } from '@/api/metrics'
import { readDirection, type Direction } from './context'
import { SERIES_SLOTS } from './chartTheme'

/*
 * A "connection" is one link of a protocol on a block: an SRT caller feeding an input, one client of an output
 * listener. The same connection has a series in many metrics (bitrate, RTT, loss), and all of them must be named
 * alike and drawn in one colour, so the name and the key are made here, once, from the series' entity and labels.
 *
 * The `channel_id` label is never used: in the lab it is the literal text `content_name` on every series.
 */

export interface ConnectionName {
  /** Stable key: the same for every metric of the connection, and not changing with filters or refreshes. */
  key: string
  deviceId: string
  /** Device (vDCM) name. */
  device: string
  /** The block (entity label), e.g. "Input A": it carries the TS. */
  block: string
  direction?: Direction
  /** `client_name (client_ip)`, `client_ip` or `client_name`; the far end as the vDCM reports it. */
  peer?: string
  /** The raw `srt_config` / `rist_config` text ("caller 192.0.2.16:34001"). */
  config?: string
  /** The vDCM's own client counter ("0"); only for telling two otherwise equal names apart. */
  clientId?: string
}

/** Labels that mark a series as belonging to a connection. */
const CONNECTION_LABELS = ['client_ip', 'client_name', 'srt_config', 'rist_config', 'direction'] as const

/** Far end of a connection from its labels: name and address, whichever the vDCM gave. */
export function peerOf(labels: Readonly<Record<string, string>>): string | undefined {
  const ip = labels.client_ip?.trim() ?? ''
  const name = labels.client_name?.trim() ?? ''
  if (ip && name && ip !== name) return `${name} (${ip})`
  return ip || name || undefined
}

/** The connection a series belongs to, or undefined when it has no entity or none of the connection labels. */
export function connectionOf(s: Pick<MetricsSeries, 'entity' | 'labels'>): ConnectionName | undefined {
  const { entity, labels } = s
  if (!entity) return undefined
  // A status flag (`type` names it) has a direction but is not a link: it must not become a roster row ("Unknown") or take a connection's name.
  if ((labels.type ?? '') !== '') return undefined
  if (!CONNECTION_LABELS.some((l) => (labels[l] ?? '') !== '')) return undefined
  const direction = readDirection(labels.direction)
  const peer = peerOf(labels)
  const config = (labels.srt_config ?? labels.rist_config ?? '').trim() || undefined
  const clientId = labels.client_id?.trim() || undefined
  // Not the client counter: the counters of loss carry none, and one link must have one key in every metric.
  const key = [entity.entityId, direction ?? '', config ?? '', labels.client_ip ?? '', labels.client_name ?? ''].join('|')
  return {
    key,
    deviceId: entity.vdcmId,
    device: entity.vdcmName,
    block: entity.label,
    ...(direction && { direction }),
    ...(peer && { peer }),
    ...(config && { config }),
    ...(clientId && { clientId }),
  }
}

/** `← 192.0.2.16`, `→ cam-1 (192.0.2.4)`: the far end with an arrow for the way the stream goes; the config text when there is no address. */
export function peerText(c: Pick<ConnectionName, 'direction' | 'peer' | 'config'>): string {
  const arrow = c.direction === 'in' ? '← ' : c.direction === 'out' ? '→ ' : ''
  if (c.peer) return `${arrow}${c.peer}`
  return c.config ?? ''
}

/** The name of a connection: `xCoder-03 › Input · ← 192.0.2.16`. */
export function connectionLabel(c: ConnectionName): string {
  const where = `${c.device} › ${c.block}`
  const peer = peerText(c)
  return peer ? `${where} · ${peer}` : where
}

/** A hash of the key, 0..2^32: the same text always lands on the same number. */
function hash(text: string): number {
  let h = 2166136261
  for (let i = 0; i < text.length; i++) {
    h ^= text.charCodeAt(i)
    h = Math.imul(h, 16777619)
  }
  return h >>> 0
}

/** A colour for a connection from its key alone: stable, but two keys may share one; prefer `connectionColours` for a whole section. */
export function connectionColour(key: string): string {
  return `var(--series-${String((hash(key) % SERIES_SLOTS) + 1)})`
}

/**
 * Colours for all the connections of a section: sorted by key and dealt out in turn, so no two of the first eight
 * share one. Give it every connection of the section (not the filtered ones), and each keeps its colour in every
 * chart of the section while the filter changes.
 */
export function connectionColours(keys: Iterable<string>): Map<string, string> {
  const sorted = [...new Set(keys)].sort((a, b) => a.localeCompare(b))
  return new Map(sorted.map((key, i) => [key, `var(--series-${String((i % SERIES_SLOTS) + 1)})`]))
}
