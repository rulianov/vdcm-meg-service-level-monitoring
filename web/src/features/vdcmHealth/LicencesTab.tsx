import { useQuery } from '@tanstack/react-query'
import { TriangleAlert } from 'lucide-react'
import { vdcmLicencesQuery } from '@/api/vdcmHealth'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { formatCount, formatDateTime } from '@/lib/format'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { formatDistance, formatSpan } from './format'
import { cell, NoData, numCell, PlainTable, StateWord, Updated } from './parts'

/** Licences tab (UI_DESIGN §4.5): the licence file, its expiry and the licensed functions. */
export function LicencesTab({ vdcmId }: { vdcmId: string }) {
  const query = useQuery(vdcmLicencesQuery(vdcmId))
  const { preferences } = usePreferences()
  const zone = preferences.timeZone
  const now = useNow(60_000)

  if (query.isPending) return <SkeletonRows rows={5} label="Loading the licences" />
  if (query.isError && !query.data) return <QueryError what="the licences" error={query.error} onRetry={() => void query.refetch()} />
  const data = query.data
  const l = data.licence
  if (!l) {
    return (
      <NoData
        title="No licence data yet"
        description="The monitor reads the licence status from the REST API once an hour, and right after it starts watching a device. A device whose account may not read it stays empty."
      />
    )
  }
  const authorised = l.state?.toLowerCase() === 'authorized'
  const left = l.expiresAt ? (new Date(l.expiresAt).getTime() - now.getTime()) / 1000 : undefined
  const units = l.functions.reduce((n, f) => n + f.entitlement, 0)

  return (
    <div className="flex flex-col gap-4">
      <Updated iso={data.observedAt} now={now} zone={zone} />
      <dl className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        <div className="flex flex-col gap-0.5">
          <dt className="section-label">State</dt>
          <dd>{l.state ? <StateWord tone={authorised ? 'ok' : 'warning'} label={l.state} /> : '–'}</dd>
        </div>
        <div className="flex flex-col gap-0.5">
          <dt className="section-label">Licence file</dt>
          <dd>
            {l.type ?? '–'}
            {l.mode && <span className="text-fg-2"> · {l.mode}</span>}
          </dd>
        </div>
        <div className="flex flex-col gap-0.5">
          <dt className="section-label">Expires</dt>
          <dd data-expiring-soon={l.expiringSoon || undefined}>
            {l.expiresAt && left !== undefined ? (
              <>
                <time dateTime={l.expiresAt} title={formatDateTime(new Date(l.expiresAt), zone)}>
                  {formatDistance(left)}
                </time>
                {l.expiringSoon && (
                  <span className="tone-warning ml-2 inline-flex items-center gap-1 rounded-chip border border-[var(--tone)] px-1.5 text-data font-semibold" title="Within 30 days of the end of the licence file, or past it">
                    <TriangleAlert className="tone-fg size-3.5" aria-hidden="true" />
                    Expiring soon
                  </span>
                )}
              </>
            ) : (
              <span className="text-fg-2">does not apply{l.type === 'perpetual' ? ' (perpetual)' : ''}</span>
            )}
          </dd>
        </div>
        <div className="flex flex-col gap-0.5">
          <dt className="section-label">Authorization period left</dt>
          <dd title="evalPeriodLeft of the licence status. For a managed licence in the authorized state the device does not say what it counts down to.">
            {l.evalSecondsLeft !== undefined ? formatSpan(l.evalSecondsLeft) : '–'}
          </dd>
        </div>
        <div className="flex flex-col gap-0.5">
          <dt className="section-label">Licence server</dt>
          <dd className="num">
            {l.serverId ?? '–'}
            {l.serverVersion && <span className="text-fg-2"> v{l.serverVersion}</span>}
          </dd>
        </div>
        <div className="flex flex-col gap-0.5">
          <dt className="section-label">Host ID</dt>
          <dd className="num">{l.hostId ?? '–'}</dd>
        </div>
        <div className="flex flex-col gap-0.5">
          <dt className="section-label">Deployment</dt>
          <dd>{l.deployMode ?? '–'}</dd>
        </div>
        <div className="flex flex-col gap-0.5">
          <dt className="section-label">Licensed functions</dt>
          <dd>
            {l.functions.length} · {formatCount(units)} units
          </dd>
        </div>
      </dl>
      {l.functions.length === 0 ? (
        <p className="text-fg-2">The device lists no licensed function.</p>
      ) : (
        <PlainTable
          caption="Licensed functions"
          headers={[{ label: 'Function' }, { label: 'Licence' }, { label: 'Licences', align: 'right' }, { label: 'Entitlement units', align: 'right' }, { label: 'Available', align: 'right' }]}
        >
          {l.functions.map((f) => (
            <tr key={`${f.tag}-${f.name}`} className="border-b border-line last:border-b-0">
              <th scope="row" className={`${cell} font-medium`}>{f.name}</th>
              <td className={`${cell} num`}>{f.tag}</td>
              <td className={numCell}>{formatCount(f.count)}</td>
              <td className={numCell}>{formatCount(f.entitlement)}</td>
              <td className={numCell}>{formatCount(f.available)}</td>
            </tr>
          ))}
        </PlainTable>
      )}
      <p className="text-data text-fg-2">
        The device reports how many licences of each function it holds and the units they grant, not a capacity: “available” is 0 on every
        device seen so far, so there is no “used of total” figure and no history of use. The expiry is the end of the licence file.
      </p>
      {data.warnings && data.warnings.length > 0 && (
        <p role="status" className="rounded-chip border border-state-warning px-2 py-1">Part of the licence status could not be read: {data.warnings.join('; ')}</p>
      )}
    </div>
  )
}
