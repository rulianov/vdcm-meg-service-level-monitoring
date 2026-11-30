import type { ThumbListing, ThumbPosition, ThumbSettings } from '@/api/thumbnails'
import type { Role } from '@/domain/roles'

/*
 * Thumbnail part of the fake monitor API (tests only): `GET /services/{id}/thumbnails`,
 * `GET /services/{id}/thumbnails/{position}/image` and `/settings/thumbnails`. It mirrors internal/thumb/http.go:
 * the image is a real JPEG header with `X-Captured-At`, failures are problem documents with the reason code in
 * `errors[0].code`, and every image request is counted so a test can say how often a tile asked.
 */

const problem = (status: number, detail: string, code?: string) =>
  new Response(JSON.stringify({ title: String(status), status, detail, ...(code && { errors: [{ field: 'position', code, message: detail }] }) }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })

export interface FakeThumbnailOptions {
  /** Positions by service id. A service that is not listed answers 404. */
  positions?: Record<string, ThumbPosition[]>
  /** Kill switch in the listing; default on. */
  enabled?: boolean
  refreshSeconds?: number
  /** Answer the listing with this status. */
  failListWith?: number
  /** Image failures by position id: status and reason code. */
  failures?: Record<string, { status: number; code: string }>
  /** Position ids whose picture is the previous one (the server marks it stale). */
  stale?: string[]
  settings?: Partial<ThumbSettings>
}

export function positionFixture(patch: Partial<ThumbPosition> & { id: string }): ThumbPosition {
  return {
    stage: 1,
    side: 'input',
    leg: 'main',
    role: 'main',
    active: true,
    vdcmId: 'v1',
    vdcmName: 'Gateway A',
    entityId: `e-${patch.id}`,
    kind: 'source',
    label: `IN ${patch.id}`,
    health: 'OK',
    scope: 'stream',
    supported: true,
    ...patch,
  }
}

/** The lab case: an input and an output that work, an output TS over HTTP that cannot, a vDCM with thumbnails off. */
export function labThumbnails(): ThumbPosition[] {
  return [
    positionFixture({ id: 'in1', label: 'IN 233.1.1.1:5000', scope: 'service' }),
    positionFixture({ id: 'out1', side: 'output', kind: 'output_ts', label: 'OUT 234.1.1.1:6000', stage: 2, vdcmId: 'v2', vdcmName: 'Gateway B', health: 'ALARM' }),
    positionFixture({
      id: 'http1', side: 'output', kind: 'output_ts', label: 'OUT http://cdn/live', stage: 2, vdcmId: 'v2', vdcmName: 'Gateway B',
      supported: false, reason: 'unsupported_kind', reasonText: 'The device offers no thumbnail for this kind of stream.',
    }),
    positionFixture({
      id: 'off1', label: 'IN 235.1.1.1:7000', stage: 3, vdcmId: 'v3', vdcmName: 'Gateway C',
      supported: false, reason: 'device_thumbnails_disabled', reasonText: 'Thumbnail generation is disabled on this device.',
    }),
  ]
}

const JPEG = new Uint8Array([0xff, 0xd8, 0xff, 0xe0, 0, 0x10, 0x4a, 0x46, 0x49, 0x46, 0, 1, 1, 0, 0, 1, 0, 1, 0, 0, 0xff, 0xd9])

export function createThumbnailApi(options: FakeThumbnailOptions = {}, env: { role: Role; unauthorized: () => boolean }) {
  const defaults: ThumbSettings = { enabled: true, refreshSeconds: 5, maxPerDevice: 4 }
  let settings: ThumbSettings & { custom?: boolean; updatedBy?: string; updatedAt?: string | null } = { ...defaults, ...options.settings }
  const settingsBody = () => ({ ...settings, custom: settings.custom ?? false, updatedAt: settings.updatedAt ?? null, defaults })
  let captures = 0
  return {
    /** How many pictures were served. */
    get captures() {
      return captures
    },
    handle(method: string, path: string, _query: URLSearchParams, body: unknown): Response | null {
      const seg = path.split('/').filter(Boolean)
      if (seg[0] === 'settings' && seg[1] === 'thumbnails') {
        if (env.unauthorized()) return problem(401, 'sign in')
        if (method === 'GET') return Response.json(settingsBody())
        if (method === 'PUT') {
          if (env.role !== 'admin') return problem(403, 'admin only')
          const b = body as ThumbSettings
          if (b.refreshSeconds < 2 || b.refreshSeconds > 300) return problem(422, 'refreshSeconds must be between 2 and 300')
          settings = { ...b, custom: true, updatedBy: 'admin', updatedAt: '2026-11-07T10:00:00.000Z' }
          return Response.json(settingsBody())
        }
        return null
      }
      if (seg[0] !== 'services' || seg[2] !== 'thumbnails' || method !== 'GET') return null
      if (env.unauthorized()) return problem(401, 'sign in')
      const id = seg[1] ?? ''
      const list = options.positions?.[id]
      if (seg.length === 3) {
        if (options.failListWith !== undefined) return problem(options.failListWith, 'could not read the thumbnails')
        if (!list) return problem(404, 'no such service')
        const out: ThumbListing = {
          serviceId: id,
          enabled: options.enabled ?? true,
          refreshSeconds: options.refreshSeconds ?? 5,
          pathVersion: 3,
          positions: list,
        }
        return Response.json(out)
      }
      if (seg.length === 5 && seg[4] === 'image') {
        if (!list) return problem(404, 'no such service')
        if (options.enabled === false) return problem(404, 'Thumbnails are switched off by an administrator.', 'thumbnails_disabled')
        const pos = list.find((p) => p.id === decodeURIComponent(seg[3] ?? ''))
        if (!pos) return problem(404, 'the service has no such thumbnail position')
        if (!pos.supported) return problem(404, pos.reasonText ?? 'unsupported', pos.reason)
        const fail = options.failures?.[pos.id]
        if (fail) return problem(fail.status, `device said ${fail.code}`, fail.code)
        captures += 1
        const headers: Record<string, string> = {
          'Content-Type': 'image/jpeg',
          'X-Captured-At': '2026-11-06T12:00:00Z',
          'Cache-Control': 'private, max-age=5',
        }
        if (options.stale?.includes(pos.id)) headers['X-Thumbnail-Stale'] = '1'
        return new Response(JPEG, { status: 200, headers })
      }
      return null
    },
  }
}
