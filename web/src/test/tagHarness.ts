import { alarmFixture, createFakeBackend, serviceFixture, vdcmFixture, type FakeBackend, type FakeOptions, type RecordedRequest } from './fakeVdcmApi'
import { hasDeviceTag } from './fakeDeviceTagsApi'
import type { AlarmItem } from '@/api/alarms'
import type { ServiceSummary } from '@/api/services'
import type { Vdcm } from '@/api/vdcms'

/*
 * A fleet with tagged devices for the tag-filter tests, and a fetch that answers the filtered reads the way the server
 * does: it narrows services and alarms by the repeated `deviceTag` parameter (values ORed, case-insensitive, `none` = no
 * tag; an unknown tag is no error, it matches nothing). Everything else goes to the ordinary fake backend.
 */

export const TAGS = { lab: 'Lab', dallas: 'Dallas', austin: 'Austin', premium: 'Premium' } as const

const dev = (id: string, name: string, tags: string[]): Vdcm => vdcmFixture({ id, name, mgmtHost: `10.0.0.${id.charCodeAt(0) - 96}`, tags })

/**
 * Alpha: Dallas + Lab, Bravo: Austin, Charlie: Lab, Delta: no tags. Services: Skiff Action HD on Alpha (Dallas, Lab), the
 * Champions League on Alpha and Bravo (Austin, Dallas, Lab), Halcyon on Bravo (Austin), RTX2 on Delta (untagged).
 */
export function tagFleet(): FakeOptions {
  const alpha = { id: 'a', name: 'Alpha' }
  const bravo = { id: 'b', name: 'Bravo' }
  const delta = { id: 'd', name: 'Delta' }
  return {
    role: 'engineer',
    vdcms: [dev('a', 'Alpha', ['Dallas', 'Lab']), dev('b', 'Bravo', ['Austin']), dev('c', 'Charlie', ['Lab']), dev('d', 'Delta', [])],
    services: [
      serviceFixture({ id: 's1', name: 'Skiff Action HD', health: 'ALARM', alarmCount: 1, vdcms: [alpha], deviceTags: ['Dallas', 'Lab'] }),
      serviceFixture({ id: 's2', name: 'ULTRA Champions League', health: 'WARNING', vdcms: [alpha, bravo], deviceTags: ['Austin', 'Dallas', 'Lab'] }),
      serviceFixture({ id: 's3', name: 'Halcyon Channel', health: 'OK', vdcms: [bravo], deviceTags: ['Austin'] }),
      serviceFixture({ id: 's4', name: 'RTX2', health: 'UNKNOWN', vdcms: [delta], deviceTags: [] }),
    ],
    alarms: [
      alarmFixture({ id: 'al1', name: 'TS Loss', severity: 'critical', deviceTags: ['Dallas', 'Lab'], subject: { entityId: 'e1', vdcmId: 'a', vdcmName: 'Alpha', kind: 'source', label: 'Source 1' } }),
      alarmFixture({ id: 'al2', name: 'Licensing Warning', severity: 'warning', deviceTags: ['Austin'], subject: { vdcmId: 'b', vdcmName: 'Bravo', label: 'Bravo' } }),
    ],
    alarmServices: { al1: [{ id: 's1', name: 'Skiff Action HD', health: 'ALARM' }] },
    alarmsOfService: { al1: ['s1'] },
  }
}

const norm = (n: string) => n.trim().toLowerCase()

/** Whether something whose devices carry `deviceTags` is inside the filter `wanted` (tags; `none` = untagged). */
export function inFilter(wanted: readonly string[], deviceTags: readonly string[] | undefined): boolean {
  return hasDeviceTag(deviceTags ?? [], wanted)
}

/** The read endpoints the tag filter applies to. */
const FILTERED = /^\/(overview|services|alarms|incidents|search|reports\/.+)$/

export interface TagBackend {
  fetch: FakeBackend['fetch']
  /** Every request, in order, with its query. */
  calls: RecordedRequest[]
  /** Requests of the filtered reads (path matched) so far. */
  reads: (path: RegExp) => RecordedRequest[]
  /** The ordinary backend underneath (devices, device tags, writes). */
  main: FakeBackend
  /** Holds back the answers of filtered reads that ask for this tag until `release()`; for checking that nothing stale is shown meanwhile. */
  hold: (tag: string) => () => void
}

export function createTagBackend(base: FakeOptions = tagFleet()): TagBackend {
  const main = createFakeBackend(base)
  const views = new Map<string, FakeBackend>()
  const calls: RecordedRequest[] = []
  const held = new Map<string, Promise<void>>()

  const viewFor = (wanted: readonly string[]): FakeBackend => {
    const key = wanted.map(norm).sort().join('|')
    let view = views.get(key)
    if (!view) {
      const services: ServiceSummary[] = (base.services ?? []).filter((s) => inFilter(wanted, s.deviceTags))
      const alarms: AlarmItem[] = (base.alarms ?? []).filter((a) => inFilter(wanted, a.deviceTags))
      view = createFakeBackend({ ...base, services, alarms })
      views.set(key, view)
    }
    return view
  }

  const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
    const raw = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
    const url = new URL(raw, 'http://localhost')
    const path = url.pathname.replace(/^\/api\/v1/, '')
    const method = init?.method ?? 'GET'
    const body: unknown = typeof init?.body === 'string' ? JSON.parse(init.body) : undefined
    calls.push({ method, path, query: url.searchParams, body, csrf: new Headers(init?.headers).get('X-CSRF-Token') })

    const wanted = url.searchParams.getAll('deviceTag')
    if (method === 'GET' && FILTERED.test(path) && wanted.length > 0) {
      const wait = wanted.map((n) => held.get(norm(n))).find((p) => p !== undefined)
      if (wait) await wait
      const res = await viewFor(wanted).fetch(input, init)
      if (path === '/search' && res.ok) return Response.json({ ...(await res.json() as object), filtered: true, deviceTags: wanted })
      return res
    }
    return main.fetch(input, init)
  })

  return {
    fetch: fetchMock,
    calls,
    reads: (path) => calls.filter((c) => c.method === 'GET' && path.test(c.path)),
    main,
    hold: (tag) => {
      let release: () => void = () => undefined
      held.set(norm(tag), new Promise<void>((resolve) => { release = resolve }))
      return () => { held.delete(norm(tag)); release() }
    },
  }
}
