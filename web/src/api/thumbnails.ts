import { queryOptions } from '@tanstack/react-query'
import { normaliseRef, type NetEndpoint } from '@/domain/netEndpoint'
import { API_BASE, ApiError, apiFetch } from './client'

/*
 * Live thumbnails of a service (API_SPEC §3.7, internal/thumb). The listing says where on the path a picture can be
 * taken and why not where it cannot; the picture itself comes through the monitor, never from the device, so the
 * page never sees a device address or credential.
 */

export type ThumbSide = 'input' | 'output'

/** Why a position has no picture. Unknown codes from a newer backend fall back to the text the server sent. */
export type ThumbReason =
  | 'thumbnails_disabled'
  | 'device_thumbnails_disabled'
  | 'device_unreachable'
  | 'unsupported_kind'
  | 'no_address'
  | 'no_video'
  | 'fetch_failed'
  | 'busy'
  | 'timeout'
  | 'no_credential'
  | 'not_permitted'

export interface ThumbOutcome {
  at: string
  ok: boolean
  reason?: string
}

export interface ThumbPosition {
  /** The entity ID; addresses the image. */
  id: string
  stage: number
  side: ThumbSide
  leg: string
  role: string
  active: boolean
  vdcmId: string
  vdcmName: string
  entityId: string
  kind: string
  label: string
  protocol?: string
  /** Network port or destination of an SRT, RIST or Zixi stream. */
  endpoint?: NetEndpoint
  health: string
  /** `service`: the picture of this service inside a multi-service TS; `stream`: the whole TS. */
  scope?: 'stream' | 'service'
  supported: boolean
  /** One of `ThumbReason` (typed as string: a newer backend may add codes). */
  reason?: string
  reasonText?: string
  last?: ThumbOutcome
}

export interface ThumbListing {
  serviceId: string
  /** False while an administrator has switched thumbnails off. */
  enabled: boolean
  refreshSeconds: number
  pathVersion: number
  positions: ThumbPosition[]
}

export const thumbKeys = {
  /** Every service's listing (a switch-on of a vDCM changes the positions of any service that uses it). */
  all: ['services', 'thumbnails'] as const,
  list: (serviceId: string) => ['services', 'thumbnails', serviceId] as const,
  settings: ['settings', 'thumbnails'] as const,
}

export const serviceThumbnailsQuery = (serviceId: string) =>
  queryOptions({
    queryKey: thumbKeys.list(serviceId),
    queryFn: ({ signal }) =>
      apiFetch<ThumbListing>(`/services/${encodeURIComponent(serviceId)}/thumbnails`, { signal }).then((l) => ({ ...l, positions: l.positions.map(normaliseRef) })),
    staleTime: 15_000,
    // The positions follow the path, which changes with the inventory. TanStack stops this while the tab is hidden.
    refetchInterval: 30_000,
  })

export interface ThumbFrame {
  /** An object URL of the picture; the caller revokes it. */
  url: string
  /** When the vDCM captured it (X-Captured-At). */
  capturedAt: Date | undefined
  /** The last capture failed and this is the previous picture. */
  stale: boolean
}

/** A failed picture: the reason code the monitor gave, and the sentence for it. */
export class ThumbError extends Error {
  readonly status: number
  readonly code: string | undefined
  constructor(status: number, code: string | undefined, message: string) {
    super(message)
    this.name = 'ThumbError'
    this.status = status
    this.code = code
  }
}

/** Sentences for the reason codes, used when the server's own text is not at hand (a failed fetch). */
export const REASON_TEXT: Record<ThumbReason, string> = {
  thumbnails_disabled: 'Thumbnails are switched off by an administrator.',
  device_thumbnails_disabled: 'Thumbnail generation is disabled on this device.',
  device_unreachable: 'The device is not reachable.',
  unsupported_kind: 'The device offers no thumbnail for this kind of stream.',
  no_address: "The stream's address is not known, so the device cannot be asked for its picture.",
  no_video: 'The device has no picture for this stream: it carries no video, is not flowing, or was not found.',
  fetch_failed: 'The device could not produce a picture.',
  busy: 'The device is busy with other pictures; try again in a moment.',
  timeout: 'The device did not answer in time.',
  no_credential: 'The monitor has no usable read credential for this device.',
  not_permitted: "The monitor's account on this device may not read thumbnails.",
}

export const reasonText = (code: string | undefined, fallback?: string): string =>
  (code !== undefined && code in REASON_TEXT ? REASON_TEXT[code as ThumbReason] : undefined) ?? fallback ?? 'No picture is available.'

/**
 * Fetches one picture. `fresh` asks for a new capture instead of the shared one (the server still limits how often a
 * stream is captured). The bytes become an object URL so that the page keeps showing the previous picture until the
 * next one has arrived, and so that a failure can say why (an `<img>` error carries no reason).
 */
export async function fetchThumbnail(serviceId: string, positionId: string, opts: { fresh?: boolean; signal?: AbortSignal } = {}): Promise<ThumbFrame> {
  const q = opts.fresh === true ? '?fresh=1' : ''
  const response = await fetch(`${API_BASE}/services/${encodeURIComponent(serviceId)}/thumbnails/${encodeURIComponent(positionId)}/image${q}`, {
    headers: { Accept: 'image/*' },
    credentials: 'same-origin',
    signal: opts.signal,
  })
  if (!response.ok) {
    let problem: { detail?: string; errors?: { code?: string }[] } | undefined
    try {
      problem = (await response.json()) as typeof problem
    } catch {
      problem = undefined
    }
    if (response.status === 401) throw new ApiError(401)
    const code = problem?.errors?.[0]?.code
    throw new ThumbError(response.status, code, reasonText(code, problem?.detail))
  }
  const blob = await response.blob()
  const captured = response.headers.get('X-Captured-At')
  const at = captured ? new Date(captured) : undefined
  return {
    url: URL.createObjectURL(blob),
    capturedAt: at && !Number.isNaN(at.getTime()) ? at : undefined,
    stale: response.headers.get('X-Thumbnail-Stale') === '1',
  }
}

/** The kill switch and limits (`/settings/thumbnails`); everybody signed in reads them, an administrator changes them. */
export interface ThumbSettings {
  enabled: boolean
  refreshSeconds: number
  maxPerDevice: number
}

export interface ThumbSettingsResponse extends ThumbSettings {
  defaults: ThumbSettings
  custom: boolean
  updatedAt: string | null
  updatedBy?: string
}

export const thumbnailSettingsQuery = () =>
  queryOptions({
    queryKey: thumbKeys.settings,
    queryFn: ({ signal }) => apiFetch<ThumbSettingsResponse>('/settings/thumbnails', { signal }),
    staleTime: 60_000,
  })

export const saveThumbnailSettings = (body: ThumbSettings, csrfToken: string) =>
  apiFetch<ThumbSettingsResponse>('/settings/thumbnails', { method: 'PUT', body, csrfToken })
