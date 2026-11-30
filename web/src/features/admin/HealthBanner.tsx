import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { AlertTriangle, XOctagon } from 'lucide-react'
import { healthSummaryQuery, type HealthIssue } from '@/api/admin'
import { useSession } from '@/api/session'
import { hasRole } from '@/domain/roles'

/** The most problems named in the banner; the System health page lists them all. */
const SHOWN = 3

/** Disk problems have codes that start with this (internal/diskhealth). */
const isDisk = (i: HealthIssue) => i.code.startsWith('disk_')
/** The disk warnings that interrupt every page: the space is running low, or cannot be measured. */
const DISK_WARNINGS = new Set(['disk_space_low', 'disk_unknown'])

/**
 * Global banner (docs/UI_DESIGN.md §4.11): shown on every page when the monitor itself is unhealthy, because the
 * absence of alarms cannot be trusted then. It watches GET /health-summary, which every signed-in user may read.
 * A failed check shows nothing: the live indicator in the top bar already says when the monitor cannot be reached.
 *
 * A disk that is running low gets a quieter bar of its own (a warning, not "untrustworthy"); a disk that is almost
 * full is critical and speaks in the critical banner, with its own words when it is the only problem.
 */
export function HealthBanner() {
  const session = useSession()
  const summary = useQuery(healthSummaryQuery())
  const data = summary.data
  if (!data) return null
  const critical = data.issues.filter((i) => i.severity === 'critical')
  const diskWarnings = data.issues.filter((i) => i.severity === 'warning' && DISK_WARNINGS.has(i.code))
  const link = hasRole(session.role, 'engineer') && (
    <Link to="/admin" search={{ tab: 'system' } as never} className="shrink-0 font-medium text-accent underline-offset-2 hover:underline">
      System health
    </Link>
  )
  const onlyDisk = critical.length > 0 && critical.every(isDisk)
  return (
    <>
      {data.status === 'critical' && (
        <div
          role="alert"
          aria-label={onlyDisk ? 'The disk is almost full' : 'The monitor is unhealthy'}
          className="flex items-start gap-3 border-b border-state-alarm bg-surface px-4 py-2"
        >
          <XOctagon className="mt-0.5 size-5 shrink-0 text-state-alarm" aria-hidden="true" />
          <div className="min-w-0 flex-1">
            <p className="font-semibold text-state-alarm">
              {onlyDisk
                ? 'The disk is almost full. The monitor may soon be unable to store alarms and metrics.'
                : 'The monitor itself is unhealthy. The absence of alarms cannot be trusted.'}
            </p>
            <ul className="mt-0.5 text-fg-2">
              {critical.slice(0, SHOWN).map((i) => (
                <li key={i.code}>{i.message}</li>
              ))}
              {critical.length > SHOWN && <li>And {critical.length - SHOWN} more.</li>}
            </ul>
          </div>
          {link}
        </div>
      )}
      {diskWarnings.length > 0 && (
        <div role="status" aria-label="Disk space is running low" className="flex items-start gap-3 border-b border-state-warning bg-surface px-4 py-2">
          <AlertTriangle className="mt-0.5 size-5 shrink-0 text-state-warning" aria-hidden="true" />
          <div className="min-w-0 flex-1">
            <p className="font-semibold text-state-warning">
              {diskWarnings.some((i) => i.code === 'disk_space_low') ? 'Disk space is running low.' : 'The disk space cannot be measured.'}
            </p>
            <ul className="mt-0.5 text-fg-2">
              {diskWarnings.slice(0, SHOWN).map((i) => (
                <li key={i.code}>{i.message}</li>
              ))}
            </ul>
          </div>
          {link}
        </div>
      )}
    </>
  )
}
