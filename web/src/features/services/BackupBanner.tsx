import { keepPreviousData, useInfiniteQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useMemo, type ReactNode } from 'react'
import { alarmsQuery } from '@/api/alarms'
import { flatten } from '@/api/readApi'
import type { ServiceRelation } from '@/api/relations'
import { HealthIcon } from '@/components/icons'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { HEALTH_META, asHealth } from '@/domain/health'
import { alarmName } from '@/features/alarms/parts'
import { IssueGroups } from '@/features/incidents/IssueGroups'
import { useTableEnv } from '@/preferences/useTableEnv'
import { backedUpBy, backupOf, hasIssue, healthWord } from './relations'

const link = (r: ServiceRelation, label: string = r.name): ReactNode => (
  <Link to="/services/$id" params={{ id: r.serviceId }} className="font-medium text-accent underline-offset-2 hover:underline">
    {label}
  </Link>
)

/** One line of the banner for a service that has a backup service (the relation describes the backup). */
function BackupLine({ main, r }: { main: string; r: ServiceRelation }) {
  const issue = r.worstIssue ? alarmName(r.worstIssue.name) : undefined
  if (r.active) {
    // On air with it: the problems of its chain count for the main service.
    return (
      <li data-relation="active" className="rounded-card border border-state-warning px-4 py-2">
        <span className="font-medium">{main} is on air with</span> {link(r)}
        {hasIssue(r.health) && (
          <span className="text-fg-2">{issue ? `. It has an issue: ${issue}.` : `. It is ${healthWord(r.health)}.`}</span>
        )}
      </li>
    )
  }
  if (hasIssue(r.health)) {
    const meta = HEALTH_META[asHealth(r.health)]
    return (
      <li data-relation="standby-issue" className={`${meta.tone} rounded-card border border-[var(--tone)] px-4 py-2`}>
        <HealthIcon name="triangle-alert" className="tone-fg mr-1 inline size-4 align-text-bottom" />
        Backup service {link(r)} {issue ? `has an issue: ${issue}.` : `is ${meta.label}.`} {main} is not affected while it is on standby.
      </li>
    )
  }
  return (
    <li data-relation="standby" className="text-fg-2">
      Backup service: {link(r)} (standby{asHealth(r.health) === 'OK' ? '' : `, ${healthWord(r.health)}`})
    </li>
  )
}

/** One line for a service that is used as the backup of another one (the relation describes the main). */
function MainLine({ r }: { r: ServiceRelation }) {
  if (r.active) {
    return (
      <li data-relation="backup-active" className="rounded-card border border-state-warning px-4 py-2">
        Used as backup for {link(r)} <span className="font-semibold">(ON AIR)</span>
      </li>
    )
  }
  return (
    <li data-relation="backup" className="text-fg-2">
      Used as backup for {link(r)} (standby)
    </li>
  )
}

/**
 * Under the header of a service that has a backup service or is one (docs/PROPOSAL_BACKUP_SERVICE.md §4). A problem of
 * a backup that is on standby is information: it never changes the health shown on this page. Nothing without
 * relations.
 */
export function BackupBanner({ serviceName, relations }: { serviceName: string; relations: readonly ServiceRelation[] | undefined }) {
  const by = backedUpBy(relations)
  const of = backupOf(relations)
  if (by.length === 0 && of.length === 0) return null
  return (
    <ul aria-label="Backup services" className="flex flex-col gap-2">
      {by.map((r) => (
        <BackupLine key={`by:${r.serviceId}:${r.via.entityId}`} main={serviceName} r={r} />
      ))}
      {of.map((r) => (
        <MainLine key={`of:${r.serviceId}:${r.via.entityId}`} r={r} />
      ))}
    </ul>
  )
}

/** The backup services that have open alarms: their alarms are listed in the Issues area of the main service. */
export const backupsWithAlarms = (relations: readonly ServiceRelation[] | undefined): ServiceRelation[] =>
  backedUpBy(relations).filter((r) => r.alarmCount > 0)

function BackupIssueList({ relation, onOpenAlarm }: { relation: ServiceRelation; onOpenAlarm: (id: string) => void }) {
  const env = useTableEnv()
  // The same query as the Alarms tab of the backup service, for its open alarms.
  const list = useInfiniteQuery({ ...alarmsQuery({ serviceId: relation.serviceId, state: 'open' }), placeholderData: keepPreviousData })
  const items = useMemo(() => flatten(list.data), [list.data])
  return (
    <div className="flex flex-col gap-2">
      <h3 className="font-medium">
        {link(relation)} <span className="font-normal text-fg-2">{relation.active ? '(on air)' : '(standby)'}</span>
      </h3>
      {list.isError && !list.data ? (
        <QueryError what="the backup service issues" error={list.error} onRetry={() => void list.refetch()} />
      ) : list.isPending ? (
        <SkeletonRows rows={2} label="Loading backup service issues" />
      ) : (
        items.length > 0 && <IssueGroups alarms={items} now={env.now} zone={env.zone} onOpenAlarm={onOpenAlarm} />
      )}
    </div>
  )
}

/**
 * "Backup service issues": the open alarms of the backup service, under the issues of this service. Only for a service
 * that is backed up by another one and whose backup has alarms. While the backup is on standby they are information.
 */
export function BackupIssues({ serviceName, relations, onOpenAlarm }: { serviceName: string; relations: readonly ServiceRelation[] | undefined; onOpenAlarm: (id: string) => void }) {
  const withAlarms = backupsWithAlarms(relations)
  if (withAlarms.length === 0) return null
  const standbyOnly = withAlarms.every((r) => !r.active)
  return (
    <section aria-labelledby="backup-issues-title" className="flex flex-col gap-2">
      <h2 id="backup-issues-title" className="section-label">
        Backup service issues
      </h2>
      {standbyOnly && <p className="text-fg-2">{serviceName} is not affected while its backup service is on standby.</p>}
      {withAlarms.map((r) => (
        <BackupIssueList key={r.serviceId} relation={r} onOpenAlarm={onOpenAlarm} />
      ))}
    </section>
  )
}
