import { keepPreviousData, queryOptions } from '@tanstack/react-query'
import { apiFetch } from './client'
import { METRICS_REFETCH_MS, resolveWindow, type MetricsRange } from './metrics'

/*
 * Alarm timeline API (API_SPEC §3.4): `GET /services/{id}/alarm-timeline` and `GET /vdcms/{id}/alarm-timeline`.
 * Shapes follow internal/alarmtimeline (model.go), which is the source of truth until api/openapi.yaml exists.
 */

/** One occurrence of an alarm. `end` is null while the alarm is not cleared; start and end are not clipped to the range. */
export interface TimelineInterval {
  alarmId: string
  /** Same for the occurrences of one alarm on one block: they share a lane. Opaque. */
  identity: string
  name: string
  severity: string
  category: string
  typeId?: number
  /** `p1`, `p2` or `p3` for the ETR 290 groups; absent for other alarms. */
  priority?: string
  /** PIDs the alarm is about (decimal strings, as the device writes them); absent when it is not PID specific. */
  pids?: string[]
  vdcmId: string
  vdcmName: string
  entityId?: string
  entityKind?: string
  entityLabel: string
  start: string
  end: string | null
  /** soaking, open, flapping, clearing or cleared: kept a string, the alarm engine may add states. */
  state: string
  flapCount: number
  clearInferred?: boolean
  /** The occurrence ended inside its raise soak: a blip, still one alarm. A graph draws it as a hollow tick. */
  suppressed?: boolean
  /** Seconds the alarm was active inside the requested range (open ones count to now). */
  activeSeconds: number
}

export interface EtrAlarm {
  alarmId: number
  name: string
  priority: string
  /** The audit baseline requires the alarm. A listed alarm that is not required is there for its applicability note. Absent: required. */
  required?: boolean
}

/** One ETR 290 priority group and the alarms the audit baseline requires for it. */
export interface EtrGroup {
  key: string
  title: string
  description: string
  alarms: EtrAlarm[]
}

export interface AuditNote {
  alarmId: number
  name: string
  priority: string
  /** disabled, northbound_off, missing, or unknown (the settings could not be read). */
  status: string
  problems: string[]
}

export interface VdcmAudit {
  vdcmId: string
  vdcmName: string
  /** ok, partial, error, never or unavailable. */
  status: string
  checkedAt: string | null
  notes: AuditNote[]
}

export interface TimelineAudit {
  available: boolean
  profileName?: string
  vdcms: VdcmAudit[]
}

/** A block of a service whose origin the server could tell. */
export interface ApplicabilityBlock {
  entityId: string
  label: string
  kind: string
  /** `processed` (transcoded or otherwise handled by the processing application) or `pass_through`. */
  origin: 'processed' | 'pass_through'
  vdcmId: string
  vdcmName: string
}

/**
 * Where an alarm that only some blocks can raise (PTS Discontinuity: transcoded blocks only) can occur in the
 * subject. The server decides; `reason` is one sentence for the operator.
 */
export interface AlarmApplicability {
  alarmId: number
  name: string
  priority: string
  rule: string
  /** `applies`, `partial` (only the processed blocks can raise it), `none` (no block can) or `unknown`. */
  applies: 'applies' | 'partial' | 'none' | 'unknown'
  reason: string
  blocks: ApplicabilityBlock[]
}

export interface AlarmTimelineResponse {
  scope: { kind: 'service' | 'vdcm'; id: string; name: string }
  from: string
  to: string
  generatedAt: string
  intervals: TimelineInterval[]
  total: number
  truncated: boolean
  etr290: EtrGroup[]
  audit: TimelineAudit
  /** One entry per alarm that applies to part of the subject only; absent from older servers. */
  applicability?: AlarmApplicability[]
  warnings?: string[]
}

/** The response with the window the UI asked for (unix seconds): the axis spans it even where nothing happened. */
export interface AlarmTimelineResult extends AlarmTimelineResponse {
  window: { from: number; to: number }
}

export type TimelineSubject = { kind: 'service' | 'vdcm'; id: string }

export const alarmTimelineKeys = {
  all: ['alarm-timeline'] as const,
  query: (subject: TimelineSubject, range: MetricsRange) =>
    ['alarm-timeline', subject.kind, subject.id, range.kind === 'preset' ? `preset:${range.id}` : `custom:${String(range.from)}-${String(range.to)}`] as const,
}

/** Alarms follow the same range selector as the metric charts; a preset that ends now refetches like they do. */
export const alarmTimelineQuery = (subject: TimelineSubject, range: MetricsRange) =>
  queryOptions({
    queryKey: alarmTimelineKeys.query(subject, range),
    queryFn: async ({ signal }): Promise<AlarmTimelineResult> => {
      const window = resolveWindow(range, Date.now())
      const params = new URLSearchParams({ from: String(window.from), to: String(window.to) })
      const base = subject.kind === 'service' ? 'services' : 'vdcms'
      const response = await apiFetch<AlarmTimelineResponse>(
        `/${base}/${encodeURIComponent(subject.id)}/alarm-timeline?${params.toString()}`,
        { signal },
      )
      return { ...response, window }
    },
    refetchInterval: range.kind === 'preset' ? METRICS_REFETCH_MS : false,
    placeholderData: keepPreviousData,
  })
