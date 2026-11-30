import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { alarmQuery, type AlarmDetail, type AlarmEvent, type AlarmItem } from '@/api/alarms'
import { ApiError } from '@/api/client'
import { Drawer } from '@/components/ui/Drawer'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { StateBadge } from '@/components/ui/StateBadge'
import { SeverityChip } from '@/components/ui/SeverityChip'
import { Where } from '@/components/ui/Where'
import { asHealth } from '@/domain/health'
import { asSeverity } from '@/domain/severity'
import { cn } from '@/lib/cn'
import { formatDuration } from '@/lib/duration'
import { formatDateTime, formatRelative, type TimeZoneMode } from '@/lib/format'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { DeviceTagChips, OutsideFilterBanner } from '@/features/deviceTags'
import { MaskThisAlarm } from '@/features/masks/MaskDialog'
import { SilenceThisAlarm } from '@/features/notifications/SilenceThisAlarm'
import { AckControl, Comments } from '@/features/incidents/ackControl'
import { actionError, useAckActions } from '@/features/incidents/actions'
import {
  AlarmStateChip,
  CLEARED_BY_TEXT,
  PidChips,
  alarmDetailRows,
  alarmEventMeta,
  alarmName,
  alarmPids,
  categoryLabel,
  eventMessageNumber,
} from './parts'
import { AlarmTimeJump } from './AlarmTimeJump'
import { DeleteAlarm } from './DeleteAlarm'

const ROLE_TEXT: Record<string, string> = {
  root: 'Root cause of its incident',
  consequential: 'Consequential: grouped under the root-cause alarm of its incident',
  standalone: 'Standalone: not part of an incident',
}
const IMPACT_TEXT: Record<string, string> = {
  service: 'Affects the service (on the active path)',
  redundancy: 'Redundancy only (standby leg or redundancy alarm)',
  receiver: 'On a receive-only input: the service shows a warning at most',
  none: 'No service affected',
}

function Json({ value }: { value: unknown }) {
  return <pre className="num max-h-60 overflow-auto rounded-chip border border-line bg-canvas p-2 break-all whitespace-pre-wrap">{JSON.stringify(value, null, 2)}</pre>
}

const isEmpty = (v: unknown) =>
  v === null || v === undefined || (typeof v === 'object' && Object.keys(v).length === 0)

function EventRow({ event, zone }: { event: AlarmEvent; zone: TimeZoneMode }) {
  const meta = alarmEventMeta(event)
  const message = eventMessageNumber(event)
  return (
    <li className="flex flex-col gap-1 border-b border-line py-1.5 last:border-b-0">
      <div className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5">
        <time dateTime={event.at} className="num text-fg-2">
          {formatDateTime(new Date(event.at), zone)}
        </time>
        <span className={cn('chip-tone inline-flex items-center gap-1 rounded-chip px-1.5 py-px font-semibold uppercase', meta.tone)}>
          <meta.Icon className="tone-fg size-3.5 shrink-0" aria-hidden="true" strokeWidth={2.4} />
          {meta.label}
        </span>
        {meta.note && <span className="min-w-0">{meta.note}</span>}
        <span className="text-fg-2">{event.source}</span>
        {message !== undefined && <span className="num text-fg-2">Device message #{message}</span>}
      </div>
      {!isEmpty(event.payload) && (
        <details>
          <summary className="cursor-pointer text-fg-2">Event data</summary>
          <Json value={event.payload} />
        </details>
      )}
    </li>
  )
}

/**
 * One alarm from its raise to its clear, as two rows with the time between them. An alarm that is not cleared says
 * how long it has been there. Times are in the zone of the top-bar toggle.
 */
function Lifecycle({ alarm, now, zone }: { alarm: AlarmItem; now: Date; zone: TimeZoneMode }) {
  const at = (iso: string) => (
    <>
      <time dateTime={iso} className="num">
        {formatDateTime(new Date(iso), zone)}
      </time>{' '}
      <span className="text-fg-2">· {formatRelative(new Date(iso), now)}</span>
    </>
  )
  const opened = new Date(alarm.openedAt)
  const cleared = alarm.clearedAt !== undefined ? new Date(alarm.clearedAt) : undefined
  const held = cleared === undefined && alarm.state === 'clearing' && alarm.stateSince !== undefined
  const seconds = cleared !== undefined ? (alarm.durationSeconds ?? Math.max(0, Math.round((cleared.getTime() - opened.getTime()) / 1000))) : undefined
  const sinceWord = alarm.state === 'soaking' ? 'Soaking since' : 'Open since'
  return (
    <section aria-labelledby="alarm-lifecycle" className="flex flex-col gap-2 rounded-card border border-line bg-surface p-3">
      <h3 id="alarm-lifecycle" className="font-semibold">
        Raised and cleared
      </h3>
      <dl className="flex flex-col gap-1.5">
        <div className="flex flex-col gap-0.5">
          <dt className="section-label">Raised</dt>
          <dd>
            {at(alarm.openedAt)}
            {alarm.raiseNumber !== undefined ? (
              <span className="num text-fg-2"> · device message #{alarm.raiseNumber}</span>
            ) : (
              alarm.origin === 'vdcm' && <span className="text-fg-2"> · device message number not known</span>
            )}
          </dd>
        </div>
        <div className="flex flex-col gap-0.5 border-l-2 border-line pl-3">
          <dt className="section-label">Duration</dt>
          <dd>
            {seconds !== undefined ? (
              <>Lasted {formatDuration(seconds)}</>
            ) : (
              <>
                {sinceWord} {formatDateTime(opened, zone)} (for {formatDuration((now.getTime() - opened.getTime()) / 1000)})
              </>
            )}
          </dd>
        </div>
        <div className="flex flex-col gap-0.5">
          <dt className="section-label">Cleared</dt>
          <dd>
            {cleared !== undefined && alarm.clearedAt !== undefined ? (
              <>
                {at(alarm.clearedAt)}
                {alarm.clearNumber !== undefined && <span className="num text-fg-2"> · device message #{alarm.clearNumber}</span>}
                <div className="text-fg-2">
                  {alarm.clearedBy !== undefined ? CLEARED_BY_TEXT[alarm.clearedBy] : alarm.clearInferred ? CLEARED_BY_TEXT.inferred : null}
                  {alarm.suppressed ? '. It ended inside its raise soak, so it never counted as an open alarm.' : ''}
                </div>
              </>
            ) : held && alarm.stateSince !== undefined ? (
              <>
                Cleared on the device at {at(alarm.stateSince)}
                <div className="text-fg-2">Held for the clear soak: it still counts as open until the hold has passed, and is raised again if it comes back.</div>
              </>
            ) : (
              <span className="text-fg-2">Not cleared{alarm.state === 'flapping' ? ' (flapping)' : ''}</span>
            )}
          </dd>
        </div>
      </dl>
    </section>
  )
}

function Body({ data, now, zone, onClose }: { data: AlarmDetail; now: Date; zone: TimeZoneMode; onClose: () => void }) {
  const { alarm, events, comments = [] } = data
  const actions = useAckActions('alarm', alarm.id)
  const details = alarmDetailRows(alarm)
  const deviceTags = data.deviceTags ?? alarm.deviceTags
  return (
    <div className="flex flex-col gap-5">
      <OutsideFilterBanner what="alarm" deviceTags={deviceTags} />
      <div className="flex flex-wrap items-center gap-2">
        <SeverityChip severity={asSeverity(alarm.severity)} acknowledged={alarm.ack !== undefined} flapCount={alarm.state === 'flapping' ? alarm.flapCount : undefined} />
        <AlarmStateChip alarm={alarm} />
      </div>

      <Lifecycle alarm={alarm} now={now} zone={zone} />

      <AlarmTimeJump alarm={alarm} now={now} variant="text" onNavigate={onClose} />

      <dl className="grid grid-cols-2 gap-3">
        <div className="col-span-2 flex flex-col gap-0.5">
          <dt className="section-label">Where</dt>
          <dd>
            <Where where={alarm.subject} />{' '}
            <DeviceTagChips tags={deviceTags} />{' '}
            <Link to="/devices/$id" params={{ id: alarm.subject.vdcmId }} onClick={onClose} className="text-accent underline-offset-2 hover:underline">
              Open device
            </Link>
          </dd>
        </div>
        <div className="col-span-2 flex flex-col gap-0.5">
          <dt className="section-label">In the roll-up</dt>
          <dd>
            {ROLE_TEXT[alarm.role] ?? alarm.role}. {IMPACT_TEXT[alarm.impact] ?? alarm.impact}.
            {alarm.incidentId && (
              <>
                {' '}
                <Link
                  to="/alarms"
                  search={{ view: 'incidents', incident: alarm.incidentId }}
                  onClick={onClose}
                  className="text-accent underline-offset-2 hover:underline"
                >
                  Open the incident
                </Link>
              </>
            )}
          </dd>
        </div>
        {alarm.state === 'flapping' && (
          <div className="col-span-2 flex flex-col gap-0.5">
            <dt className="section-label">Flapping</dt>
            <dd>
              {alarm.flapCount} changes counted{alarm.raised === false ? '; the condition is clear at the moment' : ''}. It stays one alarm until it has been
              stable for the hold-down period.
            </dd>
          </div>
        )}
        {alarm.state === 'soaking' && (
          <div className="col-span-2 flex flex-col gap-0.5">
            <dt className="section-label">Soaking</dt>
            <dd>Raised on the device but held back: it opens if it is still there when the raise soak ends, and does not count until then.</dd>
          </div>
        )}
        <div className="flex flex-col gap-0.5">
          <dt className="section-label">Category</dt>
          <dd>{categoryLabel(alarm.category)}</dd>
        </div>
        <div className="flex flex-col gap-0.5">
          <dt className="section-label">Origin</dt>
          <dd>{alarm.origin}</dd>
        </div>
        {alarm.vdcmSeverity !== undefined && alarm.vdcmSeverity !== '' && (
          <div className="flex flex-col gap-0.5">
            <dt className="section-label">Severity on the device</dt>
            <dd>{alarm.vdcmSeverity}</dd>
          </div>
        )}
        {alarm.subjectText !== undefined && alarm.subjectText !== '' && (
          <div className="col-span-2 flex flex-col gap-0.5">
            <dt className="section-label">Subject</dt>
            <dd className="break-words">{alarm.subjectText}</dd>
          </div>
        )}
      </dl>

      {details.length > 0 && (
        <section aria-labelledby="alarm-details" className="flex flex-col gap-2">
          <h3 id="alarm-details" className="font-semibold">
            Details
          </h3>
          <dl className="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1">
            {details.map((d) => (
              <div key={d.label} className="contents">
                <dt className="section-label self-baseline">{d.label}</dt>
                <dd className="num break-words">{d.value}</dd>
              </div>
            ))}
          </dl>
          {alarm.identityKey !== undefined && (
            <p className="text-fg-2">
              The device sends no id for an alarm: its raise and its clear are matched by the identity{' '}
              <code className="num break-all">{alarm.identityKey}</code>.
            </p>
          )}
        </section>
      )}

      <AckControl
        what="alarm"
        ack={alarm.ack}
        canAck={actions.canAct}
        active={alarm.state !== 'cleared'}
        zone={zone}
        pending={actions.ack.isPending || actions.unack.isPending}
        error={actionError(actions.ack.error ?? actions.unack.error)}
        onAck={(c) => { actions.ack.mutate(c) }}
        onUnack={() => { actions.unack.mutate() }}
      />

      <DeleteAlarm alarm={alarm} onDeleted={onClose} />

      <section aria-labelledby="alarm-services" className="flex flex-col gap-2">
        <h3 id="alarm-services" className="font-semibold">
          Affected services
        </h3>
        {alarm.services && alarm.services.length > 0 ? (
          <ul className="flex flex-col gap-1">
            {alarm.services.map((s) => (
              <li key={s.id} className="flex items-center gap-2">
                <StateBadge state={asHealth(s.health)} />
                <Link to="/services/$id" params={{ id: s.id }} onClick={onClose} className="text-accent underline-offset-2 hover:underline">
                  {s.name}
                </Link>
              </li>
            ))}
          </ul>
        ) : (
          <p className="text-fg-2">
            No service is affected. {alarm.subject.entityId ? 'The alarm is bound to an entity that no service uses.' : 'It belongs to the device itself, not to a service.'}
          </p>
        )}
      </section>

      <section aria-labelledby="alarm-events" className="flex flex-col gap-2">
        <h3 id="alarm-events" className="font-semibold">
          Event history
        </h3>
        {events.length > 0 ? (
          <ol aria-label="Alarm events">
            {events.map((e, i) => (
              <EventRow key={`${e.at}-${i}`} event={e} zone={zone} />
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

      {!isEmpty(alarm.detail) && (
        <section aria-labelledby="alarm-detail" className="flex flex-col gap-2">
          <h3 id="alarm-detail" className="font-semibold">
            Alarm data from the device
          </h3>
          <Json value={alarm.detail} />
        </section>
      )}
    </div>
  )
}

interface AlarmDrawerProps {
  /** The alarm to show; the drawer is closed when undefined. */
  alarmId: string | undefined
  onClose: () => void
}

/** Alarm detail: the alarm, the services it affects and its event timeline (`GET /alarms/{id}`). */
export function AlarmDrawer({ alarmId, onClose }: AlarmDrawerProps) {
  const { preferences } = usePreferences()
  const now = useNow(15_000)
  const query = useQuery({ ...alarmQuery(alarmId ?? ''), enabled: alarmId !== undefined })
  const title = query.data ? alarmName(query.data.alarm.name) : 'Alarm'
  const notFound = query.error instanceof ApiError && query.error.status === 404
  return (
    <Drawer
      open={alarmId !== undefined}
      onOpenChange={(open) => {
        if (!open) onClose()
      }}
      title={title}
      titleExtra={query.data ? <PidChips pids={alarmPids(query.data.alarm)} /> : undefined}
      description={query.data ? undefined : 'Alarm details'}
      footer={
        query.data ? (
          <>
            <SilenceThisAlarm alarm={query.data.alarm} />
            <MaskThisAlarm alarm={query.data.alarm} />
          </>
        ) : undefined
      }
    >
      {query.data ? (
        <Body data={query.data} now={now} zone={preferences.timeZone} onClose={onClose} />
      ) : query.isError ? (
        notFound ? (
          <p role="alert">This alarm does not exist (any more).</p>
        ) : (
          <QueryError what="the alarm" error={query.error} onRetry={() => void query.refetch()} className="py-6" />
        )
      ) : (
        <SkeletonRows rows={5} label="Loading alarm" />
      )}
    </Drawer>
  )
}
