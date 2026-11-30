import type { Incident, IncidentDetail } from '@/api/incidents'
import type { UnhealthyGroup } from '@/api/overview'
import type { ServiceSummary } from '@/api/services'

/*
 * The grouping of GET /overview (internal/query/overviewgroups.go) for the fake monitor API: services that an open
 * incident affects are one group, the worst of them leads, and the groups are ordered by the lead's state, the
 * severity, unacknowledged first and the longest first. Tests only.
 */

const HEALTH_RANK: Record<string, number> = { ALARM: 0, WARNING: 1, UNKNOWN: 2, MAINTENANCE: 3, OK: 4 }
const SEVERITY_RANK: Record<string, number> = { critical: 0, major: 1, minor: 2, warning: 3, info: 4 }
const sev = (s: string | undefined) => (s === undefined ? 5 : (SEVERITY_RANK[s] ?? 5))
const health = (s: ServiceSummary) => HEALTH_RANK[s.health] ?? 9

const MEMBER_LIMIT = 50
export const GROUP_LIMIT = 50

/** The open incident a service is grouped under: impact on the service itself, then severity, then the wider one. */
function primaryIncident(serviceId: string, incidents: readonly IncidentDetail[]): IncidentDetail | undefined {
  const mine = incidents
    .filter((d) => d.incident.state !== 'resolved' && d.services.some((s) => s.serviceId === serviceId))
    .map((d) => ({ d, onService: d.services.find((s) => s.serviceId === serviceId)?.impact === 'service' }))
  mine.sort(
    (a, b) =>
      Number(b.onService) - Number(a.onService) ||
      sev(a.d.incident.severity) - sev(b.d.incident.severity) ||
      b.d.services.length - a.d.services.length ||
      a.d.incident.openedAt.localeCompare(b.d.incident.openedAt) ||
      a.d.incident.id.localeCompare(b.d.incident.id),
  )
  return mine[0]?.d
}

const unacked = (incident: Incident | null) => incident === null || incident.state !== 'acknowledged'

export function overviewGroups(unhealthy: readonly ServiceSummary[], incidents: readonly IncidentDetail[]): { groups: UnhealthyGroup[]; groupTotal: number; groupedServices: number } {
  const byKey = new Map<string, { incident: Incident | null; members: ServiceSummary[] }>()
  for (const s of unhealthy) {
    const d = primaryIncident(s.id, incidents)
    const key = d ? d.incident.id : `svc:${s.id}`
    const entry = byKey.get(key) ?? { incident: d ? { ...d.incident, affectedServices: { count: d.services.length } } : null, members: [] }
    entry.members.push(s)
    byKey.set(key, entry)
  }
  const worse = (a: ServiceSummary, b: ServiceSummary) =>
    health(a) - health(b) ||
    sev(a.worstIssue?.severity) - sev(b.worstIssue?.severity) ||
    a.healthSince.localeCompare(b.healthSince) ||
    a.name.localeCompare(b.name) ||
    a.id.localeCompare(b.id)
  const all = [...byKey.values()].map((g) => ({ ...g, members: [...g.members].sort(worse) }))
  all.sort((a, b) => {
    const [la, lb] = [a.members[0] as ServiceSummary, b.members[0] as ServiceSummary]
    const since = (g: typeof a) => g.members.map((m) => m.healthSince).sort()[0] ?? ''
    return (
      health(la) - health(lb) ||
      sev(a.incident?.severity ?? la.worstIssue?.severity) - sev(b.incident?.severity ?? lb.worstIssue?.severity) ||
      Number(unacked(b.incident)) - Number(unacked(a.incident)) ||
      since(a).localeCompare(since(b)) ||
      la.name.localeCompare(lb.name) ||
      la.id.localeCompare(lb.id)
    )
  })
  const shown = all.slice(0, GROUP_LIMIT)
  const groups = shown.map((g): UnhealthyGroup => {
    const [lead, ...rest] = g.members as [ServiceSummary, ...ServiceSummary[]]
    return {
      incident: g.incident,
      lead,
      others: rest.length,
      members: rest.slice(0, MEMBER_LIMIT),
      ...(rest.length > MEMBER_LIMIT && { membersTruncated: true }),
    }
  })
  return { groups, groupTotal: all.length, groupedServices: shown.reduce((n, g) => n + g.members.length, 0) }
}
