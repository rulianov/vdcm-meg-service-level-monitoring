import { useQuery } from '@tanstack/react-query'
import { AlertTriangle, CheckCircle2, XOctagon } from 'lucide-react'
import type { ReactNode } from 'react'
import { storageQuery, type Disk, type DiskLevel, type StorageReport } from '@/api/storage'
import { useSession } from '@/api/session'
import { QueryError } from '@/components/ui/QueryError'
import { RelativeTime } from '@/components/ui/RelativeTime'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { hasRole } from '@/domain/roles'
import { cn } from '@/lib/cn'
import { formatCount } from '@/lib/format'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { DiskSettingsPanel } from './DiskSettingsPanel'
import { COMPONENT_LABEL, LEVEL_LABEL, formatEta, formatFree, formatRate, gaugeMarks, volumesLabel } from './diskFormat'
import { formatBytes } from './systemFormat'

const TONE: Record<DiskLevel, { icon: typeof CheckCircle2; text: string; bar: string }> = {
  ok: { icon: CheckCircle2, text: 'text-state-ok', bar: 'bg-state-ok' },
  low: { icon: AlertTriangle, text: 'text-state-warning', bar: 'bg-state-warning' },
  critical: { icon: XOctagon, text: 'text-state-alarm', bar: 'bg-state-alarm' },
}

function LevelMark({ level, label }: { level: DiskLevel; label?: string }) {
  const { icon: Icon, text } = TONE[level]
  return (
    <span className={cn('inline-flex items-center gap-1 font-medium whitespace-nowrap', text)}>
      <Icon className="size-4 shrink-0" aria-hidden="true" />
      {label ?? LEVEL_LABEL[level]}
    </span>
  )
}

/** Colours of the split bar; the table under it names every slice, so the colour is never the only cue. */
const SLICE_COLOR: Record<string, string> = {
  postgres: 'bg-[var(--series-1)]',
  victoriametrics: 'bg-[var(--series-3)]',
  other: 'bg-[var(--series-4)]',
}

function Gauge({ disk, report }: { disk: Disk; report: StorageReport }) {
  const used = disk.totalBytes > 0 ? 100 - disk.percentFree : 0
  const { warnAt, criticalAt } = gaugeMarks(disk, report.thresholds)
  const t = report.thresholds
  const tone = TONE[disk.level]
  return (
    <div className="flex flex-col gap-1">
      <div className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5">
        <span className="num text-title font-semibold">{formatFree(disk.percentFree)} free</span>
        <span className="num text-fg-2">
          {formatBytes(disk.freeBytes)} of {formatBytes(disk.totalBytes)}
        </span>
        <LevelMark level={disk.level} />
      </div>
      <div
        role="meter"
        aria-label={`Used space of the disk ${volumesLabel(disk.volumes)}`}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={Math.round(used)}
        aria-valuetext={`${formatFree(100 - disk.percentFree)} used, ${formatFree(disk.percentFree)} free`}
        className="relative h-4 w-full overflow-hidden rounded-chip border border-line bg-canvas"
      >
        <div className={cn('h-full', tone.bar)} style={{ width: `${Math.min(100, Math.max(0, used))}%` }} />
        <span aria-hidden="true" className="absolute top-0 h-full w-0.5 bg-state-warning" style={{ left: `${warnAt}%` }} />
        <span aria-hidden="true" className="absolute top-0 h-full w-0.5 bg-state-alarm" style={{ left: `${criticalAt}%` }} />
      </div>
      <p className="text-data text-fg-2">
        The yellow mark is the warning: below {t.warnPercentFree} % or {t.warnFreeGiB} GiB free. The red mark is critical: below{' '}
        {t.criticalPercentFree} % or {t.criticalFreeGiB} GiB. An alarm clears only {report.clearMarginPercent} points above its mark.
      </p>
      {disk.readOnly && (
        <p role="alert" className="text-state-alarm">
          VictoriaMetrics has stopped accepting new data because this disk is almost full.
        </p>
      )}
    </div>
  )
}

function SplitBar({ disk }: { disk: Disk }) {
  const total = disk.totalBytes || 1
  const parts = [...disk.components.map((c) => ({ key: c.component, label: COMPONENT_LABEL[c.component] ?? c.component, bytes: c.bytes })), { key: 'free', label: 'Free', bytes: disk.freeBytes }]
  return (
    <div className="flex flex-col gap-1.5">
      <div role="img" aria-label={`Who uses the disk: ${parts.map((p) => `${p.label} ${formatBytes(p.bytes)}`).join(', ')}`} className="flex h-3 w-full overflow-hidden rounded-chip border border-line bg-canvas">
        {parts.map((p) => (
          <div key={p.key} className={cn('h-full', SLICE_COLOR[p.key] ?? 'bg-transparent')} style={{ width: `${(p.bytes / total) * 100}%` }} title={`${p.label}: ${formatBytes(p.bytes)}`} />
        ))}
      </div>
      <table className="w-full text-left">
        <caption className="sr-only">Who uses the disk</caption>
        <tbody>
          {parts.map((p) => (
            <tr key={p.key}>
              <th scope="row" className="py-0.5 pr-3 font-normal">
                <span className="inline-flex items-center gap-1.5">
                  <span aria-hidden="true" className={cn('inline-block size-2.5 rounded-sm border border-line', SLICE_COLOR[p.key])} />
                  {p.label}
                </span>
              </th>
              <td className="num py-0.5 pr-3 text-right">{formatBytes(p.bytes)}</td>
              <td className="num py-0.5 text-right text-fg-2">{((p.bytes / total) * 100).toFixed(p.bytes / total < 0.1 ? 1 : 0)} %</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function Forecast({ disk }: { disk: Disk }) {
  const f = disk.forecast
  if (!f) return null
  return (
    <div className="flex flex-col gap-1" aria-label="Growth and estimate">
      <p>
        <span className="text-fg-2">Estimated time until full (an estimate at the current rate): </span>
        <strong className="num">{formatEta(f.daysUntilFull)}</strong>
        {f.basis !== undefined && f.daysUntilFull !== null && <span className="text-fg-2"> (from the last {f.basis})</span>}
      </p>
      {f.windows.length > 0 && (
        <ul className="text-fg-2">
          {f.windows.map((w) => (
            <li key={w.window} className="num">
              Last {w.window}: {w.consumedPerDay > 0 ? `free space shrinks by ${formatRate(w.consumedPerDay)}` : w.consumedPerDay < 0 ? `free space grows by ${formatRate(w.consumedPerDay)}` : 'no change'}
            </li>
          ))}
        </ul>
      )}
      {f.components && Object.keys(f.components).length > 0 && (
        <p className="text-fg-2">
          Growth over 24 hours:{' '}
          {Object.entries(f.components)
            .map(([c, v]) => `${COMPONENT_LABEL[c] ?? c} ${v >= 0 ? '+' : '−'}${formatRate(v)}`)
            .join(', ')}
          .
        </p>
      )}
      <p className="text-data text-fg-2">{f.note}</p>
    </div>
  )
}

function Card({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section aria-label={title} className="rounded-card border border-line bg-surface p-3">
      <h3 className="section-label mb-2 uppercase">{title}</h3>
      {children}
    </section>
  )
}

function Rows({ rows }: { rows: [string, ReactNode][] }) {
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

function PostgresCard({ report }: { report: StorageReport }) {
  const pg = report.postgres
  if (!pg.reachable) {
    return (
      <Card title="PostgreSQL size">
        <p className="text-state-alarm">{pg.error ?? 'The size cannot be read.'}</p>
      </Card>
    )
  }
  const other = Math.max(0, pg.clusterBytes - pg.databaseBytes)
  return (
    <Card title="PostgreSQL size">
      <Rows
        rows={[
          ['This database', formatBytes(pg.databaseBytes)],
          ['Other databases on the server', formatBytes(other)],
          ['Write-ahead log', pg.walKnown ? formatBytes(pg.walBytes) : 'not readable with this role'],
          ['On disk in total', formatBytes(pg.clusterBytes + pg.walBytes)],
        ]}
      />
      {pg.topTables.length > 0 && (
        <table className="mt-2 w-full text-left">
          <caption className="section-label pb-1 text-left uppercase">Largest tables</caption>
          <thead className="sr-only">
            <tr>
              <th scope="col">Table</th>
              <th scope="col">Size</th>
              <th scope="col">Rows</th>
            </tr>
          </thead>
          <tbody>
            {pg.topTables.map((t) => (
              <tr key={t.name}>
                <th scope="row" className="py-0.5 pr-3 font-normal">{t.name}</th>
                <td className="num py-0.5 pr-3 text-right">{formatBytes(t.bytes)}</td>
                <td className="num py-0.5 text-right text-fg-2">{formatCount(t.rows)} rows</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </Card>
  )
}

function VMCard({ report, now, zone }: { report: StorageReport; now: Date; zone: 'local' | 'utc' }) {
  const vm = report.victoriametrics
  if (!vm.reachable) {
    return (
      <Card title="VictoriaMetrics size">
        <p className="text-fg-2">{vm.error ?? 'The metrics store is not configured.'}</p>
      </Card>
    )
  }
  return (
    <Card title="VictoriaMetrics size">
      <Rows
        rows={[
          ['Data on disk', formatBytes(vm.dataBytes)],
          ['Series', formatCount(vm.series)],
          ['Keeps data for', vm.retention !== undefined ? `${vm.retention}${vm.retentionDays !== undefined ? ` (${Math.round(vm.retentionDays)} days)` : ''}` : 'unknown'],
          ['History reaches back to', vm.oldestSample !== null ? <RelativeTime key="o" iso={vm.oldestSample} now={now} zone={zone} /> : 'not known yet'],
          ['Stops accepting data below', formatBytes(vm.freeLimitBytes)],
        ]}
      />
      <p className="mt-2 text-data text-fg-2">
        The monitor cannot shorten this retention. To free metrics space, lower VM_RETENTION in the deployment and restart VictoriaMetrics.
      </p>
    </Card>
  )
}

/** Disk space section of the System health tab (docs/UI_DESIGN.md §4.11.1). */
export function DiskSection() {
  const session = useSession()
  const q = useQuery(storageQuery())
  const now = useNow()
  const { preferences } = usePreferences()
  if (q.isPending) return <SkeletonRows rows={4} label="Loading disk space" />
  if (q.isError && !q.data) return <QueryError what="the disk space" error={q.error} onRetry={() => void q.refetch()} />
  const r = q.data
  const zone = preferences.timeZone
  const disks = r.disks
  return (
    <section aria-labelledby="disk-title" className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
        <h2 id="disk-title" className="text-title font-semibold">
          Disk space
        </h2>
        <LevelMark level={r.level} />
        <span className="ml-auto text-data text-fg-2">
          Measured <RelativeTime iso={r.checkedAt} now={now} zone={zone} />, every {r.sampleSeconds} s
        </span>
      </div>
      {r.alarms.length > 0 && (
        <ul aria-label="Disk alarms" className="flex flex-col gap-1">
          {r.alarms.map((a) => (
            <li key={a.name} className="flex items-start gap-2">
              <LevelMark level={a.severity === 'critical' ? 'critical' : 'low'} label={a.severity === 'critical' ? 'Critical alarm' : 'Warning alarm'} />
              <span>
                <code>{a.name}</code> since <RelativeTime iso={a.openedAt} now={now} zone={zone} />: {a.subject}
              </span>
            </li>
          ))}
        </ul>
      )}
      {r.notices.map((n) => (
        <p key={n} className="rounded-chip border border-line px-2 py-1.5 text-fg-2">{n}</p>
      ))}
      {r.unmeasured.map((u) => (
        <p key={u.volume} role={u.configured ? 'alert' : undefined} className={cn('rounded-chip border px-2 py-1.5', u.configured ? 'border-state-warning text-state-warning' : 'border-line text-fg-2')}>
          The disk of {COMPONENT_LABEL[u.volume] ?? u.volume} is not measured: {u.reason}.
        </p>
      ))}
      {disks.length === 0 && <p className="text-fg-2">No disk could be measured yet.</p>}
      <div className="grid gap-3 xl:grid-cols-2">
        {disks.map((d) => (
          <section key={d.id} aria-label={`Disk ${volumesLabel(d.volumes)}`} className={cn('flex flex-col gap-3 rounded-card border bg-surface p-3', d.level === 'critical' ? 'border-state-alarm' : 'border-line')}>
            <h3 className="font-semibold">Disk {volumesLabel(d.volumes)}</h3>
            <Gauge disk={d} report={r} />
            <SplitBar disk={d} />
            <Forecast disk={d} />
            <p className="text-data text-fg-2">
              Measured {d.method === 'statfs' ? `with statfs on ${d.path ?? 'the mounted directory'}` : `from the metrics store's own report${d.path ? ` (${d.path})` : ''}`}.
            </p>
            {d.assumed && d.assumed.length > 0 && (
              <p className="text-data text-fg-2">
                {volumesLabel(d.assumed)} is placed on this disk by the setting VDCM_MON_DISK_SHARED: its free space is taken from this disk, it is not measured on its own. If the data directories are on different disks, change the setting.
              </p>
            )}
          </section>
        ))}
      </div>
      <div className="grid gap-3 md:grid-cols-2">
        <PostgresCard report={r} />
        <VMCard report={r} now={now} zone={zone} />
      </div>
      <DiskSettingsPanel report={r} canChange={hasRole(session.role, 'admin')} />
    </section>
  )
}
