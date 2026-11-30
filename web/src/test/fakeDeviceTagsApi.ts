import type { Vdcm } from '@/api/vdcms'
import type { DeviceTagList } from '@/api/deviceTags'

/*
 * In-memory stand-in for the device tags of the registry (API_SPEC: `GET /device-tags`, the `deviceTag` filter, tag
 * normalisation on write). A tag exists when a device carries it, so the list is derived from the devices. The server
 * groups tags without regard to case and picks the spelling shown (here: the first one met); on write it trims, drops
 * repeats in any case, and refuses more than 20 tags or one over 40 characters with a 400.
 */

const LIMITS = { perDevice: 20, length: 40 }

const key = (tag: string) => tag.trim().toLowerCase()

const problem = (status: number, detail: string) =>
  new Response(JSON.stringify({ title: String(status), status, detail }), { status, headers: { 'Content-Type': 'application/problem+json' } })

/** Trim, drop empties and repeats in any case (the first spelling stays). */
export function normalizeTags(tags: readonly string[]): string[] {
  const seen = new Set<string>()
  const out: string[] = []
  for (const raw of tags) {
    const tag = raw.trim()
    if (tag !== '' && !seen.has(key(tag))) {
      seen.add(key(tag))
      out.push(tag)
    }
  }
  return out
}

/** The 400 the server answers for tags it refuses, or null. */
export function tagsProblem(tags: readonly string[] | undefined): Response | null {
  if (tags === undefined) return null
  const clean = normalizeTags(tags)
  if (clean.length > LIMITS.perDevice) return problem(400, `at most ${LIMITS.perDevice} tags per device`)
  const long = clean.find((t) => t.length > LIMITS.length)
  if (long !== undefined) return problem(400, `a tag is at most ${LIMITS.length} characters: “${long}”`)
  return null
}

/** `GET /device-tags` over these devices. */
export function listDeviceTags(devices: readonly Vdcm[]): DeviceTagList {
  const groups = new Map<string, { tag: string; devices: number }>()
  let untagged = 0
  for (const v of devices) {
    const tags = normalizeTags(v.tags)
    if (tags.length === 0) untagged++
    for (const t of tags) {
      const g = groups.get(key(t))
      if (g) g.devices++
      else groups.set(key(t), { tag: t, devices: 1 })
    }
  }
  const tags = [...groups.values()].sort((a, b) => key(a.tag).localeCompare(key(b.tag)))
  return { tags, untagged }
}

/** The `deviceTag` values ORed, case-insensitively; `none` = devices without tags; an unknown tag just matches nothing. */
export function hasDeviceTag(tags: readonly string[], wanted: readonly string[]): boolean {
  const asked = wanted.filter((w) => w !== '')
  if (asked.length === 0) return true
  if (tags.length === 0) return asked.some((w) => key(w) === 'none')
  return asked.some((w) => key(w) !== 'none' && tags.some((t) => key(t) === key(w)))
}

export function createDeviceTagsApi(deps: { vdcms: () => Vdcm[]; unauthorized: () => boolean }) {
  return {
    handle(method: string, path: string): Response | null {
      if (path !== '/device-tags') return null
      if (deps.unauthorized()) return problem(401, 'sign in')
      if (method !== 'GET') return problem(405, 'read only')
      return Response.json(listDeviceTags(deps.vdcms()))
    },
    filter: (devices: Vdcm[], wanted: string[]): Vdcm[] => devices.filter((v) => hasDeviceTag(v.tags, wanted)),
  }
}

export type FakeDeviceTagsApi = ReturnType<typeof createDeviceTagsApi>
