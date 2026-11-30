import { useQuery } from '@tanstack/react-query'
import { AlertTriangle, CheckCircle2, Circle, XOctagon } from 'lucide-react'
import { useMemo, useState, type ReactNode } from 'react'
import { systemQuery, type LoopReport, type LoopStatus, type OverallStatus, type SystemReport, type VdcmPollReport } from '@/api/admin'
import { redundancyModelQuery } from '@/api/settings'
import { Button } from '@/components/ui/Button'
import { QueryError } from '@/components/ui/QueryError'
import { RelativeTime } from '@/components/ui/RelativeTime'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { cn } from '@/lib/cn'
import { formatCount } from '@/lib/format'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { DiskSection } from './DiskSection'
import { formatBytes, formatMs, formatPercent, formatSpan } from './systemFormat'

const STATUS_LABEL: Record<OverallStatus, string> = { ok: 'Healthy', degraded: 'Degraded', critical: 'Unhealthy' }
const STATUS_TEXT: Record<OverallStatus, string> = {
  ok: 'Every critical loop is running on time and both stores answer.',
  degraded: 'The monitor works, but something needs attention.',
  critical: 'The absence of alarms cannot be trusted until this is fixed.',
}

/** Icon and text as well as colour, so the state is never colour alone. */
function StatusMark({ tone, label }: { tone: 'ok' | 'warn' | 'bad' | 'idle'; label: string }) {
  const Icon = tone === 'ok' ? CheckCircle2 : tone === 'warn' ? AlertTriangle : tone === 'bad' ? XOctagon : Circle
  const color = tone === 'ok' ? 'text-state-ok' : tone === 'warn' ? 'text-state-warning' : tone === 'bad' ? 'text-state-alarm' : 'text-fg-2'
  return (
    <span className={cn('inline-flex items-center gap-1 font-medium whitespace-nowrap', color)}>
      <Icon className="size-4 shrink-0" aria-hidden="true" />
      {label}
    </span>
  )
}

const LOOP_MARK: Record<LoopStatus, { tone: 'ok' | 'warn' | 'bad' | 'idle'; label: string }> = {
  ok: { tone: 'ok', label: 'On time' },
  degraded: { tone: 'warn', label: 'Some devices failing' },
  failing: { tone: 'warn', label: 'Last run failed' },
  stale: { tone: 'bad', label: 'Stale' },
  idle: { tone: 'idle', label: 'Idle' },
}

function Card({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section aria-label={title} className="rounded-card border border-line bg-surface p-3">
      <h3 className="section-label mb-2 uppercase">{title}</h3>
      {children}
    </section>
  )
}

function Facts({ rows }: { rows: [string, ReactNode][] }) {
  return (
    <dl className="grid grid-cols-[minmax(7rem,auto)_1fr] gap-x-3 gap-y-1">
      {rows.map(([k, v]) => (
        <div key={k} className="contents">
          <dt className="text-fg-2">{k}</dt>
          <dd className="num min-w-0 break-words">{v}</dd>
        </div>
      ))}
    </dl>
  )
}

function Summary({ report, now, zone }: { report: SystemReport; now: Date; zone: 'local' | 'utc' }) {
  const mark = report.status === 'ok' ? 'ok' : report.status === 'degraded' ? 'warn' : 'bad'
  return (
    <section aria-label="Overall status" className={cn('rounded-card border bg-surface p-3', report.status === 'critical' ? 'border-state-alarm' : 'border-line')}>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
        <h2 className="text-title font-semibold">
          <StatusMark tone={mark} label={STATUS_LABEL[report.status]} />
        </h2>
        <p className="text-fg-2">{STATUS_TEXT[report.status]}</p>
        <span className="ml-auto text-data text-fg-2">
          Checked <RelativeTime iso={report.checkedAt} now={now} zone={zone} />
        </span>
      </div>
      {report.issues.length > 0 && (
        <ul className="mt-2 flex flex-col gap-1" aria-label="Problems">
          {report.issues.map((i) => (
            <li key={i.code} className="flex items-start gap-2">
              <StatusMark tone={i.severity === 'critical' ? 'bad' : 'warn'} label={i.severity === 'critical' ? 'Critical' : 'Warning'} />
              <span>{i.message}</span>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

const MODEL_TEXT: Record<string, string> = {
  legacy: 'the per-hop roles of the first release',
  shadow: 'legacy shown, groups computed beside it',
  groups: 'redundancy groups',
}

/**
 * The redundancy model in force, read only: it changes how paths, PROTECTED and ON BACKUP are computed, and it is set through the API only
 * (docs/REDUNDANCY_ROLLOUT.md), so this line is where two installations that draw the same devices differently can be told apart.
 */
function RedundancyModelFact({ now, zone }: { now: Date; zone: 'local' | 'utc' }) {
  const q = useQuery(redundancyModelQuery())
  if (q.isPending) return <span className="text-fg-2">…</span>
  if (q.isError) return <span className="text-fg-2">unknown</span>
  const m = q.data
  return (
    <span data-testid="redundancy-model" data-model={m.model} title="Set through the API: PUT /api/v1/settings/redundancy-model (an administrator); see the rollout guide.">
      <span className="font-medium">{m.model}</span>
      {MODEL_TEXT[m.model] && <span className="text-fg-2"> ({MODEL_TEXT[m.model]})</span>}
      <span className="block text-data text-fg-2">
        {m.custom ? (
          <>
            saved{m.updatedBy ? ` by ${m.updatedBy}` : ''}
            {m.updatedAt && (
              <>
                {' '}
                <RelativeTime iso={m.updatedAt} now={now} zone={zone} />
              </>
            )}
            {m.model !== m.defaults.model && `; the default is ${m.defaults.model}`}
          </>
        ) : (
          'the default, never saved'
        )}
      </span>
    </span>
  )
}

function Stores({ report, now, zone }: { report: SystemReport; now: Date; zone: 'local' | 'utc' }) {
  const db = report.database
  const ts = report.tsdb
  const w = ts.writer
  const q = report.notifications
  return (
    <div className="grid gap-3 md:grid-cols-2 xl:grid-cols-4">
      <Card title="Monitor">
        <Facts
          rows={[
            ['Version', report.version],
            ['Build', report.buildTag ?? 'unknown'],
            ['Go', report.goVersion],
            ['Uptime', formatSpan(report.uptimeSeconds)],
            ['Roles here', report.roles.join(', ') || 'none'],
            ['Redundancy model', <RedundancyModelFact key="m" now={now} zone={zone} />],
          ]}
        />
        {report.absentRoles.length > 0 && (
          <p className="mt-2 text-data text-fg-2">
            Not run by this process: {report.absentRoles.join(', ')}. Their loops are not visible here.
          </p>
        )}
      </Card>
      <Card title="Database">
        <Facts
          rows={[
            ['Status', <StatusMark key="s" tone={db.ok ? 'ok' : 'bad'} label={db.ok ? 'Reachable' : 'Down'} />],
            ['Latency', db.ok ? formatMs(db.latencyMs) : '–'],
            ['Schema', db.schemaVersion === null ? 'unknown' : `version ${db.schemaVersion}${db.migrationsPending ? ' (migrations pending)' : ''}`],
            ...(db.error ? ([['Error', db.error]] as [string, ReactNode][]) : []),
          ]}
        />
      </Card>
      <Card title="Metrics store">
        {!ts.configured ? (
          <p className="text-fg-2">Not configured: charts have no history.</p>
        ) : (
          <Facts
            rows={[
              ['Status', <StatusMark key="s" tone={ts.ok ? 'ok' : 'bad'} label={ts.ok ? 'Reachable' : 'Down'} />],
              ['Latency', ts.ok ? formatMs(ts.latencyMs) : '–'],
              ...(ts.error ? ([['Error', ts.error]] as [string, ReactNode][]) : []),
              ...(w
                ? ([
                    ['Buffer', `${formatBytes(w.queuedBytes)} in ${formatCount(w.queuedChunks)} chunks`],
                    ['Sent', formatCount(w.samplesSent)],
                    ['Dropped', <span key="d" className={cn(w.samplesDropped > 0 && 'text-state-warning')}>{formatCount(w.samplesDropped)}</span>],
                    ['Rejected', formatCount(w.samplesRejected)],
                    ['Failed writes in a row', formatCount(w.consecutiveFailures)],
                    ['Last write', w.lastSuccess ? <RelativeTime key="l" iso={w.lastSuccess} now={now} zone={zone} /> : 'never'],
                    ...(w.lastError ? ([['Last error', w.lastError]] as [string, ReactNode][]) : []),
                  ] as [string, ReactNode][])
                : ([['Writer', 'not running in this process']] as [string, ReactNode][])),
            ]}
          />
        )}
      </Card>
      <Card title="Queues and alarms">
        <Facts
          rows={[
            [
              'Notification queue',
              q.available && q.queue
                ? `${formatCount(q.queue.depth)} waiting${q.queue.depth > 0 ? `, oldest ${formatSpan(q.queue.oldestAgeSeconds)}` : ''}`
                : 'n/a',
            ],
            ...(q.available && q.queue ? ([['Dead in 24 h', formatCount(q.queue.deadLast24h)]] as [string, ReactNode][]) : []),
            [
              'Open alarms',
              report.alarms === null
                ? 'n/a'
                : Object.keys(report.alarms).length === 0
                  ? '0'
                  : Object.entries(report.alarms)
                      .map(([sev, n]) => `${n} ${sev}`)
                      .join(', '),
            ],
          ]}
        />
      </Card>
    </div>
  )
}

function Loops({ loops, now, zone }: { loops: LoopReport[]; now: Date; zone: 'local' | 'utc' }) {
  if (loops.length === 0) {
    return <p className="text-fg-2">No loops are registered in this process (the collector and engine roles are not running here).</p>
  }
  return (
    <div className="overflow-x-auto rounded-card border border-line bg-surface">
      <table className="w-full text-left">
        <caption className="sr-only">Background loops</caption>
        <thead>
          <tr className="border-b border-line">
            {['Loop', 'Status', 'Every', 'Last run', 'Lag', 'Took', 'Runs', 'Errors', 'Devices failing', 'Last error'].map((h) => (
              <th key={h} scope="col" className="section-label px-3 py-2 font-normal uppercase">{h}</th>
            ))}
          </tr>
        </thead>
        <tbody>
          {loops.map((l) => {
            const m = LOOP_MARK[l.status]
            return (
              <tr key={l.name} className="border-b border-line align-top last:border-b-0">
                <th scope="row" className="px-3 py-1.5 font-medium">
                  {l.name}
                  {!l.critical && <span className="ml-1.5 text-data font-normal text-fg-2">(informational)</span>}
                </th>
                <td className="px-3 py-1.5"><StatusMark tone={m.tone} label={m.label} /></td>
                <td className="num px-3 py-1.5">{l.intervalSeconds > 0 ? formatSpan(l.intervalSeconds) : '–'}</td>
                <td className="px-3 py-1.5 text-fg-2">
                  {l.lastRunAt ? <RelativeTime iso={l.lastRunAt} now={now} zone={zone} /> : 'never'}
                </td>
                <td className="num px-3 py-1.5" title={l.staleAfterSeconds > 0 ? `Stale after ${formatSpan(l.staleAfterSeconds)}` : undefined}>
                  {formatSpan(l.lagSeconds)}
                </td>
                <td className="num px-3 py-1.5">{formatMs(l.lastDurationMs)}</td>
                <td className="num px-3 py-1.5">{formatCount(l.runs)}</td>
                <td className="num px-3 py-1.5">{formatCount(l.errors)}</td>
                <td className="num px-3 py-1.5">{l.kind === 'collector' ? `${l.failingTargets ?? 0} of ${l.targets ?? 0}` : '–'}</td>
                <td className="max-w-72 truncate px-3 py-1.5 text-fg-2" title={l.lastError}>{l.lastError ?? '–'}</td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}

const POLL_COLUMNS: [string, string][] = [['liveness', 'REST probe'], ['svc_metrics', 'Service scrape'], ['host_metrics', 'Host scrape']]
const SHOWN = 20

function Vdcms({ report }: { report: SystemReport }) {
  const [all, setAll] = useState(false)
  const [text, setText] = useState('')
  const rows = useMemo(() => {
    const q = text.trim().toLowerCase()
    return report.vdcms.filter((v) => q === '' || (v.name ?? '').toLowerCase().includes(q) || v.id.toLowerCase().includes(q))
  }, [report.vdcms, text])
  const visible = all || text !== '' ? rows : rows.slice(0, SHOWN)

  if (report.vdcms.length === 0) {
    return <p className="text-fg-2">No device has been polled yet.</p>
  }
  const cell = (v: VdcmPollReport, key: string) => {
    const p = v.polls[key]
    if (!p) return <span className="text-fg-2">–</span>
    return (
      <span title={`${p.runs} runs, ${p.errors} failed; slowest 5 %: ${formatMs(p.p95Ms)}`} className={cn(!p.lastOk && 'text-state-alarm')}>
        {formatMs(p.avgMs)} <span className="text-fg-2">avg</span>
      </span>
    )
  }
  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center gap-3">
        <label className="flex items-center gap-1.5">
          <span className="text-fg-2">Find a device</span>
          <input
            value={text}
            onChange={(e) => { setText(e.target.value) }}
            className="rounded-chip border border-line bg-canvas px-2 py-1"
            autoComplete="off"
          />
        </label>
        <span className="text-fg-2">
          {report.vdcmsFailing} of {report.vdcmsPolled} fail most polls · worst first · last {report.observedWindow} runs of each loop
        </span>
      </div>
      <div className="overflow-x-auto rounded-card border border-line bg-surface">
        <table className="w-full text-left">
          <caption className="sr-only">Polling of each device</caption>
          <thead>
            <tr className="border-b border-line">
              {['Device', 'Error rate', ...POLL_COLUMNS.map(([, l]) => l), 'Breaker', 'Last error'].map((h) => (
                <th key={h} scope="col" className="section-label px-3 py-2 font-normal uppercase">{h}</th>
              ))}
            </tr>
          </thead>
          <tbody>
            {visible.map((v) => (
              <tr key={v.id} className="border-b border-line align-top last:border-b-0">
                <th scope="row" className="px-3 py-1.5 font-medium">{v.name || v.id}</th>
                <td className={cn('num px-3 py-1.5', v.errorRate >= 0.5 ? 'text-state-alarm' : v.errorRate > 0 ? 'text-state-warning' : '')}>
                  {formatPercent(v.errorRate)}
                </td>
                {POLL_COLUMNS.map(([key]) => <td key={key} className="num px-3 py-1.5">{cell(v, key)}</td>)}
                <td className="px-3 py-1.5">{v.breakerOpen ? <StatusMark tone="bad" label="Open" /> : <span className="text-fg-2">closed</span>}</td>
                <td className="max-w-72 truncate px-3 py-1.5 text-fg-2" title={v.lastError}>{v.lastError ?? '–'}</td>
              </tr>
            ))}
            {visible.length === 0 && (
              <tr><td colSpan={6} className="px-3 py-3 text-fg-2">No device matches “{text}”.</td></tr>
            )}
          </tbody>
        </table>
      </div>
      {!all && text === '' && rows.length > SHOWN && (
        <div>
          <Button onClick={() => { setAll(true) }}>Show all {rows.length} devices</Button>
        </div>
      )}
    </div>
  )
}

/** System health section of the Admin page (docs/UI_DESIGN.md §4.11): the monitor watching itself. */
export function SystemPanel() {
  const report = useQuery(systemQuery())
  const now = useNow()
  const { preferences } = usePreferences()
  const zone = preferences.timeZone

  if (report.isPending) return <SkeletonRows rows={6} label="Loading system health" />
  if (report.isError && !report.data) {
    return <QueryError what="the system health" error={report.error} onRetry={() => void report.refetch()} />
  }
  const r = report.data

  return (
    <div className="flex flex-col gap-4">
      {report.isError && (
        <p role="alert" className="rounded-chip border border-state-warning px-2 py-1.5 text-state-warning">
          The last refresh failed: {report.error.message}. The figures below are from {formatSpan((now.getTime() - new Date(r.checkedAt).getTime()) / 1000)} ago.
        </p>
      )}
      <Summary report={r} now={now} zone={zone} />
      <DiskSection />
      <Stores report={r} now={now} zone={zone} />
      <section aria-labelledby="loops-title" className="flex flex-col gap-2">
        <h2 id="loops-title" className="text-title font-semibold">Loops</h2>
        <Loops loops={r.loops} now={now} zone={zone} />
      </section>
      <section aria-labelledby="polling-title" className="flex flex-col gap-2">
        <h2 id="polling-title" className="text-title font-semibold">Device polling</h2>
        <Vdcms report={r} />
      </section>
      <p className="text-data text-fg-2">
        Measured here: probe latencies of the database and metrics store, loop run times, outcomes and counts, and the
        sample buffer of the metrics writer. Derived: loop status (a loop is stale after three of its intervals, or
        three back-off periods for per-device loops), the overall status, and per-device error rates and averages over the
        last {r.observedWindow} runs. Everything describes the process serving this page and restarts from zero with it.
      </p>
    </div>
  )
}
