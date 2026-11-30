import { appliedTags } from './active'

/*
 * The tag filter at the transport: a small, explicit allowlist of read endpoints gets the selected tags as repeated
 * `deviceTag=` parameters, and the two bulk-acknowledge-by-filter bodies get `filter.deviceTag`. Everything else
 * (details, device pages, settings, metrics, notifications, admin) is untouched. Requests that already name their own
 * object or their own tags are left as they are: a page that asks for one device's alarms or one service's issues wants
 * all of them whatever the filter says.
 */

/** Paths (without the query) that take `deviceTag`. Prefix entries end with `/`. */
const READ_EXACT = new Set(['/overview', '/services', '/alarms', '/incidents', '/search'])
const READ_PREFIX = ['/reports/']

/** A request with one of these names its own scope. */
const SCOPED_BY = ['vdcmId', 'serviceId', 'incidentId', 'entityId', 'deviceTag']

/** A filter (query parameters or an ack-matching `filter`) that names its own object or tags: the tag filter is not added. */
export const namesItsOwnScope = (keys: Iterable<string>): boolean => {
  const present = new Set(keys)
  return SCOPED_BY.some((k) => present.has(k))
}

const ACK_MATCHING = new Set(['/alarms/ack-matching', '/incidents/ack-matching'])

function takesTags(path: string): boolean {
  return READ_EXACT.has(path) || READ_PREFIX.some((p) => path.startsWith(p)) || path === '/reports'
}

/** `path` is `/alarms?state=open`; the result is the same with one `deviceTag=` per selected tag, or `path` itself when none applies. */
export function withDeviceTags(path: string, method: string): string {
  const tags = appliedTags()
  if (tags.length === 0 || method !== 'GET') return path
  const q = path.indexOf('?')
  const base = q < 0 ? path : path.slice(0, q)
  if (!takesTags(base)) return path
  const params = new URLSearchParams(q < 0 ? '' : path.slice(q + 1))
  if (namesItsOwnScope(params.keys())) return path
  for (const tag of tags) params.append('deviceTag', tag)
  return `${base}?${params.toString()}`
}

/** The body of a POST to `/alarms|incidents/ack-matching` with the tags added to `filter` (the same rule as for the list). */
export function withDeviceTagsInBody(path: string, method: string, body: unknown): unknown {
  const tags = appliedTags()
  if (tags.length === 0 || method !== 'POST') return body
  const base = path.split('?')[0] ?? path
  if (!ACK_MATCHING.has(base) || typeof body !== 'object' || body === null) return body
  const filter = (body as { filter?: unknown }).filter
  if (typeof filter !== 'object' || filter === null) return body
  const f = filter as Record<string, unknown>
  if (namesItsOwnScope(Object.keys(f))) return body
  return { ...body, filter: { ...f, deviceTag: [...tags] } }
}
