import { Link } from '@tanstack/react-router'
import type { SharedBackup } from '@/api/relations'
import { cn } from '@/lib/cn'
import { WhyButton } from './ExplainDrawer'
import { backupBoxText, type BackupFallback, type BackupRibbon } from './model'

/*
 * What both views draw for a backup service (docs/PROPOSAL_BACKUP_SERVICE.md, docs/UI_DESIGN.md §4.3): the ribbon on a
 * card that holds its chain, the chip that names it on a shared card or a block, and the small dashed box that stands
 * in for a chain that is not drawn.
 */

const OPEN = 'nodrag nopan shrink-0 text-accent underline-offset-2 hover:underline'

/** `BACKUP SERVICE · Jackpot` (or `ACTIVE: FIESTA is carrying Jackpot`) with a link to that service, on a card. */
export function BackupRibbonStrip({ ribbon, height, className }: { ribbon: BackupRibbon; height: number; className?: string }) {
  return (
    <div
      data-backup-ribbon={ribbon.serviceId}
      data-active={ribbon.active}
      style={{ height }}
      className={cn(
        'flex items-center gap-2 overflow-hidden border-t px-3 text-label font-semibold',
        ribbon.active ? 'border-state-ok bg-state-ok/10 text-fg' : 'border-dashed border-fg-2 bg-canvas text-fg-2',
        className,
      )}
    >
      <span className="min-w-0 flex-1 truncate" title={`${ribbon.text} · ${ribbon.health}`}>
        {ribbon.text}
      </span>
      <span className="shrink-0 font-normal">{ribbon.health}</span>
      <Link to="/services/$id" params={{ id: ribbon.serviceId }} aria-label={`Open ${ribbon.name}`} className={OPEN}>
        Open
      </Link>
    </div>
  )
}

/** The owner chip of a block or a shared card: the backup service it belongs to, dashed while that service is on standby. */
export function BackupChips({ backups }: { backups: readonly Pick<SharedBackup, 'serviceId' | 'name' | 'active'>[] }) {
  return (
    <>
      {backups.map((b) => (
        <span
          key={b.serviceId}
          data-backup-owner={b.serviceId}
          title={`Backup service: ${b.name} (${b.active ? 'on air' : 'standby'})`}
          className={cn(
            'inline-flex h-5 max-w-full min-w-0 items-center rounded-chip border px-1.5 text-label font-semibold',
            b.active ? 'border-state-ok text-fg' : 'border-dashed border-fg-2 text-fg-2',
          )}
        >
          <span className="truncate">Backup: {b.name}</span>
        </span>
      ))}
    </>
  )
}

/**
 * The box in place of a backup chain that is not drawn (the service was skipped, the cap was reached, or no lane could be
 * placed): who the backup service is, where its stream comes from, its health, and the two ways on.
 */
export function BackupBox({ backup, entityId, id, height, className }: { backup: BackupFallback; entityId: string; id: string; height?: number; className?: string }) {
  const text = backupBoxText(backup)
  return (
    <div
      role="note"
      data-stub={id}
      data-backup-box={backup.serviceId}
      aria-label={text}
      style={height === undefined ? undefined : { height }}
      className={cn('flex shrink-0 flex-col justify-center gap-1 overflow-hidden rounded-card border-2 border-dashed border-fg-2 bg-canvas px-3 py-2 text-data text-fg-2', className)}
    >
      <span className="font-semibold text-fg">{text}</span>
      <span className="flex flex-wrap items-center gap-x-3 gap-y-0.5">
        <span className="section-label rounded-chip border border-dashed border-line px-1">{backup.active ? 'ON AIR' : 'STANDBY'}</span>
        <Link to="/services/$id" params={{ id: backup.serviceId }} aria-label={`Open ${backup.name}`} className={OPEN}>
          Open
        </Link>
        <WhyButton entityId={entityId} label="Why?" />
      </span>
    </div>
  )
}
