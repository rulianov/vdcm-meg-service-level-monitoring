import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { ApiError } from '@/api/client'
import { incidentQuery, type IncidentDetail } from '@/api/incidents'
import { Drawer } from '@/components/ui/Drawer'
import { QueryError } from '@/components/ui/QueryError'
import { SeverityChip } from '@/components/ui/SeverityChip'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { StateBadge } from '@/components/ui/StateBadge'
import { Where } from '@/components/ui/Where'
import { asHealth } from '@/domain/health'
import { asSeverity } from '@/domain/severity'
import { AlarmTimeJump } from '@/features/alarms/AlarmTimeJump'
import { AlarmStateChip, alarmName } from '@/features/alarms/parts'
import { OutsideFilterBanner } from '@/features/deviceTags'
import { formatDateTime, formatRelative, type TimeZoneMode } from '@/lib/format'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { AckControl, Comments } from './ackControl'
import { actionError, useAckActions } from './actions'
import { IncidentSeverity, IncidentStateText, durationText } from './parts'

interface BodyProps {
  data: IncidentDetail
  now: Date
  zone: TimeZoneMode
  onClose: () => void
  onOpenAlarm: (id: string) => void
}

function Body({ data, now, zone, onClose, onOpenAlarm }: BodyProps) {
  const { incident, rootAlarm, consequential, services, timeline, comments } = data
  const actions = useAckActions('incident', incident.id)
  const dt = (iso: string) => `${formatDateTime(new Date(iso), zone)} · ${formatRelative(new Date(iso), now)}`
  const downstream = consequential.reduce((n, g) => n + g.alarms.length, 0)
  return (
    <div className="flex flex-col gap-5">
      <OutsideFilterBanner what="incident" deviceTags={data.deviceTags} />
      <div className="flex flex-wrap items-center gap-3">
        <IncidentSeverity incident={incident} />
        <IncidentStateText incident={incident} />
        {incident.kind === 'connectivity' && <span className="text-fg-2">on the monitor’s connectivity</span>}
      </div>

      <dl className="grid grid-cols-2 gap-3">
        <div className="col-span-2 flex flex-col gap-0.5">
          <dt className="section-label">Root cause</dt>
          <dd>
            <Where where={incident.root.subject} />
          </dd>
        </div>
        <div className="flex flex-col gap-0.5">
          <dt className="section-label">Opened</dt>
          <dd>{dt(incident.openedAt)}</dd>
        </div>
        <div className="flex flex-col gap-0.5">
          <dt className="section-label">{incident.resolvedAt ? 'Resolved' : 'Duration'}</dt>
          <dd>{incident.resolvedAt ? `${dt(incident.resolvedAt)} (${durationText(incident.openedAt, incident.resolvedAt, now)})` : durationText(incident.openedAt, undefined, now)}</dd>
        </div>
      </dl>

      <AlarmTimeJump
        now={now}
        alarm={{
          id: incident.root.alarmId,
          openedAt: incident.openedAt,
          ...(incident.resolvedAt !== undefined && { clearedAt: incident.resolvedAt }),
          subject: incident.root.subject,
          services: services.map((s) => ({ id: s.serviceId, name: s.name, health: s.health ?? 'UNKNOWN' })),
        }}
        variant="text"
        onNavigate={onClose}
      />

      <AckControl
        what="incident"
        ack={incident.ack}
        canAck={actions.canAct}
        active={incident.state !== 'resolved'}
        zone={zone}
        pending={actions.ack.isPending || actions.unack.isPending}
        error={actionError(actions.ack.error ?? actions.unack.error)}
        onAck={(c) => { actions.ack.mutate(c) }}
        onUnack={() => { actions.unack.mutate() }}
      />

      <section aria-labelledby="inc-root" className="flex flex-col gap-2">
        <h3 id="inc-root" className="font-semibold">
          Root-cause alarm
        </h3>
        {rootAlarm ? (
          <button
            type="button"
            onClick={() => { onOpenAlarm(rootAlarm.id) }}
            className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-chip border border-line bg-surface px-3 py-2 text-left hover:bg-raised"
          >
            <SeverityChip severity={asSeverity(rootAlarm.severity)} acknowledged={rootAlarm.ack !== undefined} flapCount={rootAlarm.state === 'flapping' ? rootAlarm.flapCount : undefined} />
            <span className="font-medium text-accent">{alarmName(rootAlarm.name)}</span>
            <AlarmStateChip alarm={rootAlarm} />
          </button>
        ) : (
          <p className="text-fg-2">The root-cause alarm is not part of the incident any more.</p>
        )}
      </section>

      <section aria-labelledby="inc-down" className="flex flex-col gap-2">
        <h3 id="inc-down" className="font-semibold">
          Consequential alarms{downstream > 0 ? ` (${downstream})` : ''}
        </h3>
        {consequential.length === 0 ? (
          <p className="text-fg-2">Nothing else is explained by this root cause.</p>
        ) : (
          consequential.map((g) => (
            <div key={g.vdcmId} className="flex flex-col gap-1">
              <p className="section-label">{g.vdcmName}</p>
              <ul className="flex flex-col gap-1">
                {g.alarms.map((a) => (
                  <li key={a.id}>
                    <button
                      type="button"
                      onClick={() => { onOpenAlarm(a.id) }}
                      className="flex w-full flex-wrap items-center gap-x-3 rounded-chip px-2 py-1 text-left hover:bg-surface"
                    >
                      <SeverityChip severity={asSeverity(a.severity)} acknowledged={a.ack !== undefined} />
                      <span className="font-medium text-accent">{alarmName(a.name)}</span>
                      <span className="text-fg-2">
                        <Where where={a.subject} />
                      </span>
                      <AlarmStateChip alarm={a} />
                    </button>
                  </li>
                ))}
              </ul>
            </div>
          ))
        )}
      </section>

      <section aria-labelledby="inc-services" className="flex flex-col gap-2">
        <h3 id="inc-services" className="font-semibold">
          Affected services ({services.length})
        </h3>
        {services.length > 0 ? (
          <ul className="flex flex-col gap-1">
            {services.map((s) => (
              <li key={s.serviceId} className="flex items-center gap-2">
                <StateBadge state={asHealth(s.health ?? 'UNKNOWN')} />
                <Link to="/services/$id" params={{ id: s.serviceId }} onClick={onClose} className="text-accent underline-offset-2 hover:underline">
                  {s.name}
                </Link>
                {s.impact === 'redundancy' && (
                  <span className="text-fg-2" title="Only a standby leg or a redundancy alarm is affected: the service is protected">
                    redundancy only
                  </span>
                )}
                {s.impact === 'receiver' && (
                  <span className="text-fg-2" title="Only a device that receives the service's stream and forwards none of it is affected: a warning at most">
                    receiver only
                  </span>
                )}
              </li>
            ))}
          </ul>
        ) : (
          <p className="text-fg-2">No service is affected.</p>
        )}
      </section>

      <section aria-labelledby="inc-timeline" className="flex flex-col gap-2">
        <h3 id="inc-timeline" className="font-semibold">
          Timeline
        </h3>
        {timeline.length > 0 ? (
          <ol aria-label="Incident timeline">
            {timeline.map((t, i) => (
              <li key={`${t.at}-${i}`} className="flex flex-wrap items-baseline gap-x-3 border-b border-line py-1.5 last:border-b-0">
                <time dateTime={t.at} className="num text-fg-2">
                  {formatDateTime(new Date(t.at), zone)}
                </time>
                <span>{t.text}</span>
                {t.actor && t.actor !== 'system' && <span className="text-fg-2">{t.actor}</span>}
              </li>
            ))}
          </ol>
        ) : (
          <p className="text-fg-2">No events recorded.</p>
        )}
      </section>

      <Comments
        comments={comments}
        canComment={actions.canAct}
        zone={zone}
        pending={actions.comment.isPending}
        error={actionError(actions.comment.error)}
        onAdd={(t) => { actions.comment.mutate(t) }}
      />
    </div>
  )
}

interface IncidentDrawerProps {
  /** The incident to show; the drawer is closed when undefined. */
  incidentId: string | undefined
  onClose: () => void
  onOpenAlarm: (alarmId: string) => void
}

/** Incident detail: root cause, the alarms it explains, the services it affects, acknowledgement and comments (`GET /incidents/{id}`). */
export function IncidentDrawer({ incidentId, onClose, onOpenAlarm }: IncidentDrawerProps) {
  const { preferences } = usePreferences()
  const now = useNow(15_000)
  const query = useQuery({ ...incidentQuery(incidentId ?? ''), enabled: incidentId !== undefined })
  const notFound = query.error instanceof ApiError && query.error.status === 404
  return (
    <Drawer
      open={incidentId !== undefined}
      onOpenChange={(open) => {
        if (!open) onClose()
      }}
      title={query.data ? query.data.incident.title : 'Incident'}
      description={query.data ? undefined : 'Incident details'}
    >
      {query.data ? (
        <Body data={query.data} now={now} zone={preferences.timeZone} onClose={onClose} onOpenAlarm={onOpenAlarm} />
      ) : query.isError ? (
        notFound ? (
          <p role="alert">This incident does not exist (any more).</p>
        ) : (
          <QueryError what="the incident" error={query.error} onRetry={() => void query.refetch()} className="py-6" />
        )
      ) : (
        <SkeletonRows rows={5} label="Loading incident" />
      )}
    </Drawer>
  )
}
