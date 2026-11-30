import { useQuery } from '@tanstack/react-query'
import { vdcmProcessesQuery } from '@/api/vdcmHealth'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { formatDateTime, formatRelative } from '@/lib/format'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { EventList } from './HealthTab'
import { formatBytes, formatDistance, formatRate, formatSpan } from './format'
import { cell, NoData, numCell, PlainTable, StateWord, Updated } from './parts'

/** Processes tab (UI_DESIGN §4.5): the process groups of the host with restart detection. */
export function ProcessesTab({ vdcmId }: { vdcmId: string }) {
  const query = useQuery(vdcmProcessesQuery(vdcmId))
  const { preferences } = usePreferences()
  const zone = preferences.timeZone
  const now = useNow(15_000)

  if (query.isPending) return <SkeletonRows rows={8} label="Loading the processes" />
  if (query.isError && !query.data) return <QueryError what="the processes" error={query.error} onRetry={() => void query.refetch()} />
  const data = query.data
  if (data.observedAt === null || data.processes.length === 0) {
    return (
      <NoData
        title="No process data yet"
        description="The monitor has not read the host metrics (:9103) of this device yet. The process table appears after the first scrape."
      />
    )
  }
  const stopped = data.processes.filter((p) => !p.running)

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-baseline gap-x-4">
        <Updated iso={data.observedAt} now={now} zone={zone} stale={data.stale} />
        {data.bootTime && (
          <span className="text-data text-fg-2">
            booted <time dateTime={data.bootTime} title={formatDateTime(new Date(data.bootTime), zone)}>{formatRelative(new Date(data.bootTime), now)}</time>
          </span>
        )}
      </div>
      {query.isError && (
        <p role="status" className="rounded-chip border border-state-warning px-2 py-1">Could not refresh. Showing the data loaded earlier.</p>
      )}
      {stopped.length > 0 && (
        <p role="status" className="rounded-chip border border-state-alarm px-2 py-1.5" data-stopped>
          {stopped.length === 1 ? 'A process group is' : `${String(stopped.length)} process groups are`} not running: {stopped.map((p) => p.name).join(', ')}.
        </p>
      )}
      <PlainTable
        caption="Process groups of the device host"
        headers={[
          { label: 'Process' },
          { label: 'Status' },
          { label: 'Count', align: 'right' },
          { label: 'Threads', align: 'right' },
          { label: 'Memory (RSS)', align: 'right' },
          { label: 'CPU rate', align: 'right' },
          { label: 'Running' },
          { label: 'Restarts 24 h', align: 'right' },
          { label: 'Last restart' },
        ]}
      >
        {data.processes.map((p) => (
          <tr key={p.name} data-running={p.running} className="border-b border-line last:border-b-0">
            <th scope="row" className={`${cell} font-medium`}>
              {p.name}
              {p.core && <span className="ml-1.5 rounded-chip border border-line px-1 text-data font-normal text-fg-2" title="Part of the device application: its restarts raise an alarm">core</span>}
            </th>
            <td className={cell}>
              {p.running ? (
                <StateWord tone="ok" label="running" />
              ) : (
                <StateWord tone="alarm" label="stopped" title={p.stoppedAt ? `Stopped ${formatDateTime(new Date(p.stoppedAt), zone)}` : undefined} />
              )}
            </td>
            <td className={numCell}>{p.running ? p.count : '–'}</td>
            <td className={numCell}>{p.running ? p.threads : '–'}</td>
            <td className={numCell}>{p.running ? formatBytes(p.rssBytes) : '–'}</td>
            <td className={numCell} title="Increase of the CPU time the host reports, per second. The unit of that counter is not documented, so it is not converted to a percentage.">
              {p.running ? formatRate(p.cpuRate) : '–'}
            </td>
            <td className={cell}>
              {p.running && p.upSince ? (
                <time
                  dateTime={p.upSince}
                  title={`${p.upSinceExact ? 'Started' : 'First seen running'} ${formatDateTime(new Date(p.upSince), zone)}${p.upSinceExact ? '' : ': the monitor did not see it start, so it has run at least this long'}`}
                >
                  {p.upSinceExact ? '' : '≥ '}
                  {formatSpan((now.getTime() - new Date(p.upSince).getTime()) / 1000)}
                </time>
              ) : (
                <span className="text-fg-muted">–</span>
              )}
            </td>
            <td className={numCell}>
              {p.restarts24h > 0 ? <span className="font-semibold text-state-warning" data-restarted>{p.restarts24h}</span> : 0}
              {p.restarts7d > p.restarts24h && <span className="text-fg-2"> ({p.restarts7d} in 7 d)</span>}
            </td>
            <td className={cell}>
              {p.lastRestartAt ? (
                <time dateTime={p.lastRestartAt} title={formatDateTime(new Date(p.lastRestartAt), zone)}>
                  {formatRelative(new Date(p.lastRestartAt), now)}
                </time>
              ) : (
                <span className="text-fg-muted">–</span>
              )}
            </td>
          </tr>
        ))}
      </PlainTable>
      <section aria-labelledby="proc-events" className="flex flex-col gap-2">
        <h2 id="proc-events" className="font-semibold">Restarts, stops and reboots</h2>
        <EventList events={data.events} zone={zone} empty="Nothing has been seen restarting, stopping or rebooting since the monitor started watching this device." />
      </section>
      <p className="text-data text-fg-2">
        The host exposes no process start time. A restart is recognised when a process group disappears and comes back, or when its CPU time
        starts over; the time shown is that of the scrape that noticed it. A group the monitor has not seen start is shown with “≥”.
        {data.lastReboot && <> Last reboot seen {formatDistance((new Date(data.lastReboot.at).getTime() - now.getTime()) / 1000)}.</>}
      </p>
    </div>
  )
}
