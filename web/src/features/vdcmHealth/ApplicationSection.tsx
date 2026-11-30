import { useQuery } from '@tanstack/react-query'
import { useState, type ReactNode } from 'react'
import { vdcmApplicationQuery, type AppView, type ProcessingStatus } from '@/api/vdcmHealth'
import { Button } from '@/components/ui/Button'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { formatDuration } from '@/lib/duration'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { cell, NoData, PlainTable, StateWord, Updated } from './parts'

/** How many processing services are listed before "Show all". Problems come first. */
const SHOWN = 25

const yesNo = (v: boolean | undefined, goodWhen: boolean): ReactNode =>
  v === undefined ? <span className="text-fg-muted">–</span> : <StateWord tone={v === goodWhen ? 'ok' : 'alarm'} label={v ? 'Yes' : 'No'} />

/** Whether a status shows something wrong (the same conditions the monitor raises alarms for). */
export function processingProblem(s: ProcessingStatus): boolean {
  return (
    s.inputPresent === false ||
    s.serviceLoss === true ||
    s.processingActive === false ||
    (s.publish ?? []).some((p) => p.publish.toLowerCase() !== 'enabled')
  )
}

function Part({ name, failure }: { name: string; failure: boolean | undefined }) {
  return (
    <div className="flex flex-col gap-0.5">
      <dt className="section-label">{name}</dt>
      <dd>
        {failure === undefined ? (
          <span className="text-fg-muted" title="The status could not be read">unknown</span>
        ) : (
          <StateWord tone={failure ? 'alarm' : 'ok'} label={failure ? 'Operational failure' : 'Operational'} />
        )}
      </dd>
    </div>
  )
}

function Overview({ app }: { app: AppView }) {
  const node = app.node
  return (
    <dl className="grid grid-cols-2 gap-3 lg:grid-cols-4">
      <div className="flex flex-col gap-0.5">
        <dt className="section-label">Node</dt>
        <dd>
          {node === undefined ? (
            <span className="text-fg-muted">unknown</span>
          ) : (
            <>
              <StateWord tone={node.operationalFailure ? 'alarm' : node.active ? 'ok' : 'warning'} label={node.operationalFailure ? 'Operational failure' : node.activeState} />
              {node.activeForSeconds > 0 && <span className="ml-2 text-data text-fg-2">for {formatDuration(node.activeForSeconds)}</span>}
            </>
          )}
        </dd>
      </div>
      <Part name="I/O application (Xgress)" failure={app.xgress?.operationalFailure} />
      <Part name="Processing application (vMFP)" failure={app.vmfp?.operationalFailure} />
      <div className="flex flex-col gap-0.5">
        <dt className="section-label">Data ports</dt>
        <dd>
          {app.ports === undefined || app.ports.length === 0 ? (
            <span className="text-fg-muted">none reported</span>
          ) : app.ports.some((p) => p.linkLoss) ? (
            <StateWord tone="alarm" label={`Link loss on ${String(app.ports.filter((p) => p.linkLoss).length)} of ${String(app.ports.length)}`} />
          ) : (
            <StateWord tone="ok" label={`${String(app.ports.length)} streaming`} />
          )}
        </dd>
      </div>
    </dl>
  )
}

function Ports({ app }: { app: AppView }) {
  if (!app.ports || app.ports.length === 0) return null
  return (
    <PlainTable caption="Data ports of the device" headers={[{ label: 'Port' }, { label: 'Interface' }, { label: 'Streaming' }, { label: 'Link' }]}>
      {app.ports.map((p) => (
        <tr key={`${p.interface}-${String(p.number)}`} className="border-b border-line last:border-b-0">
          <td className={cell}>{p.name || `Port ${String(p.number + 1)}`}</td>
          <td className={cell}>{p.interface}</td>
          <td className={cell}>{p.streaming}</td>
          <td className={cell}>{p.linkLoss ? <StateWord tone="alarm" label="Link loss" /> : <StateWord tone="ok" label="Up" />}</td>
        </tr>
      ))}
    </PlainTable>
  )
}

function Proxies({ app }: { app: AppView }) {
  if (!app.proxies || app.proxies.length === 0) return null
  return (
    <div className="flex flex-col gap-1">
      <h3 className="section-label">Conditional access proxies</h3>
      <PlainTable caption="Conditional access proxies and their connections" headers={[{ label: 'Proxy' }, { label: 'Name' }, { label: 'Connection' }, { label: 'State' }]}>
        {app.proxies.map((p) => (
          <tr key={`${p.kind}-${p.id}`} className="border-b border-line last:border-b-0">
            <td className={cell}>{p.kind}</td>
            <td className={cell}>{p.name}</td>
            <td className={cell}>
              {p.connections && p.connections.length > 0 ? p.connections.map((c) => <div key={c.addr} className="num">{c.addr}</div>) : <span className="text-fg-muted">–</span>}
            </td>
            <td className={cell}>
              <StateWord tone={p.connected ? 'ok' : 'warning'} label={p.connected ? 'Connected' : 'Not connected'} title={p.connections?.map((c) => c.state).join(', ') ?? p.state} />
              <span className="ml-2 text-data text-fg-2">{p.connections && p.connections.length > 0 ? p.connections.map((c) => c.state).join(', ') : p.state}</span>
            </td>
          </tr>
        ))}
      </PlainTable>
    </div>
  )
}

function Processing({ items }: { items: readonly ProcessingStatus[] }) {
  const [all, setAll] = useState(false)
  const sorted = [...items].sort((a, b) => Number(b.error === undefined && processingProblem(b)) - Number(a.error === undefined && processingProblem(a)))
  const problems = items.filter((s) => !s.error && processingProblem(s)).length
  const unreadable = items.filter((s) => s.error).length
  const shown = all ? sorted : sorted.slice(0, SHOWN)
  return (
    <div className="flex flex-col gap-1">
      <h3 className="section-label">Processing services and packagers</h3>
      <p className="text-data text-fg-2">
        {items.length} read, {problems} with a problem{unreadable > 0 && `, ${String(unreadable)} could not be read`}.
      </p>
      <PlainTable
        caption="Status of the processing services and packagers"
        headers={[{ label: 'Name' }, { label: 'Kind' }, { label: 'Input present' }, { label: 'Processing active' }, { label: 'Service loss' }, { label: 'Publish' }]}
      >
        {shown.map((s) => (
          <tr key={s.entityId} data-problem={!s.error && processingProblem(s) ? 'true' : undefined} className="border-b border-line last:border-b-0">
            <td className={cell}>{s.name}</td>
            <td className={cell}>{s.family.replaceAll('_', ' ')}</td>
            {s.error ? (
              <td colSpan={4} className={`${cell} text-fg-2`}>
                <StateWord tone="unknown" label="Not read" /> <span className="ml-1">{s.error}</span>
              </td>
            ) : (
              <>
                <td className={cell}>{yesNo(s.inputPresent, true)}</td>
                <td className={cell}>{yesNo(s.processingActive, true)}</td>
                <td className={cell}>{yesNo(s.serviceLoss, false)}</td>
                <td className={cell}>
                  {s.publish && s.publish.length > 0 ? (
                    s.publish.map((p) => (
                      <div key={p.format}>
                        <StateWord tone={p.publish.toLowerCase() === 'enabled' ? 'ok' : 'warning'} label={p.publish} /> <span className="text-data text-fg-2">{p.format}</span>
                      </div>
                    ))
                  ) : (
                    <span className="text-fg-muted">–</span>
                  )}
                </td>
              </>
            )}
          </tr>
        ))}
      </PlainTable>
      {!all && items.length > SHOWN && (
        <div>
          <Button onClick={() => { setAll(true) }}>Show all {items.length}</Button>
        </div>
      )}
    </div>
  )
}

/**
 * Application section of the Health tab (docs/TASKS.md M3-07): what the device itself says about its node and
 * applications, its data ports and CA proxies, and the status of each processing service and packager. These
 * come from the REST API and are read with the read credential; a status the account may not read is listed
 * as not read, with the reason, never as healthy.
 */
export function ApplicationSection({ vdcmId }: { vdcmId: string }) {
  const query = useQuery(vdcmApplicationQuery(vdcmId))
  const { preferences } = usePreferences()
  const now = useNow(15_000)
  const app = query.data?.application ?? null

  return (
    <section aria-labelledby="health-application" data-section="application" className="flex flex-col gap-3">
      <h2 id="health-application" className="font-semibold">
        Application
      </h2>
      {query.isPending ? (
        <SkeletonRows rows={3} label="Loading the application status" />
      ) : query.isError && !query.data ? (
        <QueryError what="the application status" error={query.error} onRetry={() => void query.refetch()} />
      ) : app === null ? (
        <NoData title="No application status yet" description="The monitor has not read the status from the REST API of this device yet. It is read every 30 seconds while the REST interface answers." />
      ) : (
        <>
          <Updated iso={query.data.observedAt} now={now} zone={preferences.timeZone} />
          <Overview app={app} />
          <Ports app={app} />
          <Proxies app={app} />
          {app.packagers && app.packagers.length > 0 && (
            <div className="flex flex-col gap-1">
              <h3 className="section-label">Packager flags (service metrics)</h3>
              <ul className="flex flex-wrap gap-x-4 gap-y-1">
                {app.packagers.map((p) => (
                  <li key={p.name}>
                    <StateWord tone={p.alarmed ? 'alarm' : 'ok'} label={p.alarmed ? 'Alarmed' : 'OK'} /> <span className="ml-1">{p.name}</span>
                  </li>
                ))}
              </ul>
            </div>
          )}
          {app.processing && app.processing.length > 0 ? (
            <Processing items={app.processing} />
          ) : (
            <p className="text-data text-fg-2">
              {app.processingPolledAt ? 'No processing service or packager has been found on this device.' : 'The status of the processing services and packagers has not been read yet; it is read a few at a time.'}
            </p>
          )}
          {app.warnings && app.warnings.length > 0 && (
            <p role="status" className="rounded-chip border border-state-warning px-2 py-1">
              Part of the status could not be read: {app.warnings.join('; ')}
            </p>
          )}
        </>
      )}
    </section>
  )
}
