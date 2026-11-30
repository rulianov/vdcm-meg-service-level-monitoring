import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { useMemo, useState } from 'react'
import {
  deleteWindow,
  endSilence,
  notifyKeys,
  silencesQuery,
  windowsQuery,
  type Labels,
  type MaintenanceWindow,
  type Silence,
  type SilenceMatcher,
  type WindowState,
} from '@/api/notifications'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { ConfirmDialog } from '@/components/ui/ConfirmDialog'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { useToast } from '@/components/ui/Toast'
import { formatDateTime, type TimeZoneMode } from '@/lib/format'
import { mergedLabel } from '@/features/services/mergedLabel'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { CalendarStrip } from './CalendarStrip'
import { scopeText, writeError } from './common'
import { SilenceDialog, SilenceHelp } from './SilenceDialog'
import { recurrenceText } from './windowForm'
import { WindowDialog } from './WindowDialog'

const STRIP_DAYS = 14
const DAY_MS = 86_400_000

const STATE_LABEL: Record<WindowState, string> = { active: 'Active', upcoming: 'Upcoming', ended: 'Ended' }

function StateChip({ state }: { state: WindowState | Silence['state'] }) {
  const active = state === 'active'
  return (
    <span
      className={`inline-flex rounded-chip border px-1.5 py-px text-data font-semibold ${active ? 'border-state-maintenance text-fg' : 'border-line text-fg-2'}`}
    >
      {state === 'expired' ? 'Expired' : STATE_LABEL[state]}
    </span>
  )
}

/** The next time the window is, or was last: when it is active the current occurrence. */
function whenText(w: MaintenanceWindow, zone: TimeZoneMode, now: Date): string {
  const current = w.occurrences.find((o) => new Date(o.from) <= now && now < new Date(o.to))
  const next = current ?? w.occurrences.find((o) => new Date(o.from) > now)
  const o = next ?? { from: w.nextStart ?? w.from, to: w.to }
  const base = `${formatDateTime(new Date(o.from), zone)} – ${formatDateTime(new Date(o.to), zone)}`
  return w.recurrence ? `${base} · ${recurrenceText(w.recurrence)}` : base
}

export function matcherText(m: SilenceMatcher, labels: Labels): string {
  const parts: string[] = []
  if (m.alarmName) parts.push(`alarm “${m.alarmName}”`)
  if (m.alarmId) parts.push(`alarm ${m.alarmId.slice(0, 8)}`)
  if (m.vdcmId) parts.push(`on device ${labels[m.vdcmId]?.name ?? m.vdcmId.slice(0, 8)}`)
  if (m.serviceId) parts.push(`affecting ${labels[m.serviceId] ? mergedLabel(labels[m.serviceId]?.name ?? '', labels[m.serviceId]?.memberCount) : m.serviceId.slice(0, 8)}`)
  if (m.entityId) parts.push(`entity ${m.entityId.slice(0, 8)}`)
  return parts.join(' ')
}

export function MaintenancePanel() {
  const { preferences } = usePreferences()
  const zone = preferences.timeZone
  const now = useNow(60_000)
  // The strip starts at the start of today (UTC midnight is close enough and keeps the query key stable all day).
  const day = Math.floor(now.getTime() / DAY_MS)
  const range = useMemo(() => {
    const from = new Date(day * DAY_MS)
    return { from, fromIso: from.toISOString(), toIso: new Date(from.getTime() + STRIP_DAYS * DAY_MS).toISOString() }
  }, [day])

  return (
    <div className="flex flex-col gap-6">
      <Windows range={range} zone={zone} now={now} />
      <Silences zone={zone} />
    </div>
  )
}

function Windows({ range, zone, now }: { range: { from: Date; fromIso: string; toIso: string }; zone: TimeZoneMode; now: Date }) {
  const session = useSession()
  const queryClient = useQueryClient()
  const toast = useToast()
  const { data, error, isPending, refetch } = useQuery(windowsQuery(range.fromIso, range.toIso))
  const [editing, setEditing] = useState<MaintenanceWindow | 'new' | null>(null)
  const [deleting, setDeleting] = useState<MaintenanceWindow | null>(null)

  const remove = useMutation({
    mutationFn: (w: MaintenanceWindow) => deleteWindow(w.id, session.csrfToken),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: notifyKeys.allWindows })
      toast.success('Maintenance window deleted.')
    },
    onError: (e) => {
      toast.error(writeError(e, 'delete the window'))
      throw e
    },
  })

  return (
    <section aria-labelledby="windows-title" className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-3">
        <div className="min-w-0 flex-1">
          <h2 id="windows-title" className="text-title font-semibold">
            Maintenance windows
          </h2>
          <p className="text-fg-2">
            Planned work. Covered services show MAINTENANCE, their alarms are still recorded, nobody is notified, and the time is left out of availability.
          </p>
        </div>
        <Button
          variant="primary"
          onClick={() => {
            setEditing('new')
          }}
        >
          <Plus className="size-4" aria-hidden="true" />
          New window
        </Button>
      </div>

      {isPending ? (
        <SkeletonRows label="Loading maintenance windows" rows={3} />
      ) : error ? (
        <QueryError what="the maintenance windows" error={error} onRetry={() => void refetch()} />
      ) : (
        <>
          <CalendarStrip windows={data.items} from={range.from} days={STRIP_DAYS} now={now} zone={zone} />
          {data.items.length === 0 ? (
            <EmptyState
              title="No maintenance windows"
              description="Plan one before work that will raise alarms, so that nobody is paged for it."
              action={
                <Button
                  variant="primary"
                  onClick={() => {
                    setEditing('new')
                  }}
                >
                  New window
                </Button>
              }
            />
          ) : (
            <div className="overflow-x-auto rounded-card border border-line">
              <table className="w-full min-w-[44rem] text-left">
                <caption className="sr-only">Maintenance windows</caption>
                <thead className="border-b border-line bg-surface text-fg-2">
                  <tr>
                    <th scope="col" className="px-3 py-1.5 font-medium">State</th>
                    <th scope="col" className="px-3 py-1.5 font-medium">Reason</th>
                    <th scope="col" className="px-3 py-1.5 font-medium">Covers</th>
                    <th scope="col" className="px-3 py-1.5 font-medium">When</th>
                    <th scope="col" className="px-3 py-1.5 font-medium">Created by</th>
                    <th scope="col" className="px-3 py-1.5 text-right font-medium">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {data.items.map((w) => (
                    <tr key={w.id} className="border-b border-line align-top last:border-b-0">
                      <td className="px-3 py-1.5"><StateChip state={w.state} /></td>
                      <th scope="row" className="px-3 py-1.5 font-medium">{w.reason}</th>
                      <td className="max-w-[18rem] px-3 py-1.5">{scopeText(w.scope, data.labels)}</td>
                      <td className="px-3 py-1.5">{whenText(w, zone, now)}</td>
                      <td className="px-3 py-1.5">{w.createdBy}</td>
                      <td className="px-3 py-1.5">
                        <div className="flex justify-end gap-1.5">
                          <Button aria-label={`Edit the window “${w.reason}”`} onClick={() => { setEditing(w) }}>
                            Edit
                          </Button>
                          <Button variant="ghost" aria-label={`Delete the window “${w.reason}”`} onClick={() => { setDeleting(w) }}>
                            Delete
                          </Button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          {editing !== null && (
            <WindowDialog
              open
              onOpenChange={(open) => {
                if (!open) setEditing(null)
              }}
              window={editing === 'new' ? undefined : editing}
              labels={data.labels}
              onSaved={() => {
                toast.success('Maintenance window saved.')
              }}
            />
          )}
        </>
      )}
      <ConfirmDialog
        open={deleting !== null}
        onOpenChange={(open) => {
          if (!open) setDeleting(null)
        }}
        title="Delete this maintenance window?"
        description={
          deleting?.state === 'active'
            ? 'It is active now. Deleting it ends the maintenance at once: the covered services leave MAINTENANCE and their alarms notify again.'
            : 'It will no longer cover anything. Alarms in it that were recorded stay recorded.'
        }
        confirmLabel="Delete window"
        destructive
        onConfirm={async () => {
          if (deleting) await remove.mutateAsync(deleting)
        }}
      />
    </section>
  )
}

function Silences({ zone }: { zone: TimeZoneMode }) {
  const session = useSession()
  const queryClient = useQueryClient()
  const toast = useToast()
  const [expired, setExpired] = useState(false)
  const { data, error, isPending, refetch } = useQuery(silencesQuery(expired))
  const [creating, setCreating] = useState(false)
  const [ending, setEnding] = useState<Silence | null>(null)
  const [editing, setEditing] = useState<Silence | null>(null)

  const end = useMutation({
    mutationFn: (s: Silence) => endSilence(s.id, session.csrfToken),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: notifyKeys.allSilences })
      toast.success('Silence ended.')
    },
    onError: (e) => {
      toast.error(writeError(e, 'end the silence'))
      throw e
    },
  })

  return (
    <section aria-labelledby="silences-title" className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-3">
        <div className="min-w-0 flex-1">
          <h2 id="silences-title" className="text-title font-semibold">
            Silences
          </h2>
          <SilenceHelp />
        </div>
        <Button
          variant="primary"
          onClick={() => {
            setCreating(true)
          }}
        >
          <Plus className="size-4" aria-hidden="true" />
          New silence
        </Button>
      </div>
      <label className="inline-flex items-center gap-2">
        <input
          type="checkbox"
          checked={expired}
          onChange={(e) => {
            setExpired(e.target.checked)
          }}
          className="size-4 accent-accent"
        />
        Show silences that ended in the last 7 days
      </label>

      {isPending ? (
        <SkeletonRows label="Loading silences" rows={2} />
      ) : error ? (
        <QueryError what="the silences" error={error} onRetry={() => void refetch()} />
      ) : data.items.length === 0 ? (
        <EmptyState title="No silences" description="A silence mutes notifications for matching alarms for a while. Create one from here, or from an alarm." />
      ) : (
        <div className="overflow-x-auto rounded-card border border-line">
          <table className="w-full min-w-[40rem] text-left">
            <caption className="sr-only">Silences</caption>
            <thead className="border-b border-line bg-surface text-fg-2">
              <tr>
                <th scope="col" className="px-3 py-1.5 font-medium">State</th>
                <th scope="col" className="px-3 py-1.5 font-medium">Silences</th>
                <th scope="col" className="px-3 py-1.5 font-medium">Until</th>
                <th scope="col" className="px-3 py-1.5 font-medium">Reason</th>
                <th scope="col" className="px-3 py-1.5 font-medium">Created by</th>
                <th scope="col" className="px-3 py-1.5 text-right font-medium">Actions</th>
              </tr>
            </thead>
            <tbody>
              {data.items.map((s) => (
                <tr key={s.id} className="border-b border-line align-top last:border-b-0">
                  <td className="px-3 py-1.5"><StateChip state={s.state} /></td>
                  <th scope="row" className="px-3 py-1.5 font-medium">{matcherText(s.matcher, data.labels)}</th>
                  <td className="px-3 py-1.5">
                    <time dateTime={s.to}>{formatDateTime(new Date(s.to), zone)}</time>
                    {s.state === 'upcoming' && <span className="text-fg-2"> (starts {formatDateTime(new Date(s.from), zone)})</span>}
                  </td>
                  <td className="px-3 py-1.5">{s.reason}</td>
                  <td className="px-3 py-1.5">{s.createdBy}</td>
                  <td className="px-3 py-1.5">
                    <div className="flex justify-end gap-1">
                      {s.state !== 'expired' && (
                        <Button aria-label={`Edit the silence ${matcherText(s.matcher, data.labels)}`} onClick={() => { setEditing(s) }}>
                          Edit
                        </Button>
                      )}
                      {s.state !== 'expired' && (
                        <Button aria-label={`End the silence ${matcherText(s.matcher, data.labels)}`} onClick={() => { setEnding(s) }}>
                          End now
                        </Button>
                      )}
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <SilenceDialog
        open={creating}
        onOpenChange={setCreating}
        onSaved={() => {
          toast.success('Silence created.')
        }}
      />
      {editing !== null && (
        <SilenceDialog
          key={editing.id}
          open
          silence={editing}
          labels={data?.labels}
          onOpenChange={(open) => {
            if (!open) setEditing(null)
          }}
          onSaved={() => {
            toast.success('Silence updated.')
          }}
        />
      )}
      <ConfirmDialog
        open={ending !== null}
        onOpenChange={(open) => {
          if (!open) setEnding(null)
        }}
        title="End this silence?"
        description="Notifications for the alarms it matches resume at once. A reminder that was held back is sent when it is next due."
        confirmLabel="End silence"
        onConfirm={async () => {
          if (ending) await end.mutateAsync(ending)
        }}
      />
    </section>
  )
}
