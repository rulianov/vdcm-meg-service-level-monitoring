import { Link } from '@tanstack/react-router'
import { HealthIcon } from '@/components/icons'
import type { ServiceRelation } from '@/api/relations'
import { HEALTH_META } from '@/domain/health'
import { cn } from '@/lib/cn'
import { backupChipModel, hasIssue } from './relations'

/**
 * `Backup: Jackpot ▲ ALARM`, `Backup for FIESTA`, `Backup active`, `On air as backup for FIESTA`: a service that is the
 * backup of another one, or has one (docs/PROPOSAL_BACKUP_SERVICE.md §4). It has its own shape (dashed outline) and
 * its own word, so it can never be read as the health of the row, which it does not change. The health of the backup
 * service is a tone and a word (a triangle too for WARNING and ALARM); OK has no icon.
 *
 * One truncating line (`min-w-0`) like the merged-service chip, so the row stays readable at 375 px: the words give
 * way, the health marker stays. Names, health and state of every relation are the tooltip and the text for screen
 * readers. With one relation the chip opens the other service; the row itself opens this one.
 */
export function BackupChip({ relations, className }: { relations: readonly ServiceRelation[] | undefined; className?: string }) {
  const model = backupChipModel(relations)
  if (!model) return null
  const meta = model.health ? HEALTH_META[model.health] : undefined
  const tone = meta?.tone ?? (model.active ? 'tone-warning' : undefined)
  const cls = cn(
    'inline-flex min-w-0 max-w-[16rem] shrink items-center gap-1 rounded-chip border border-dashed px-1 text-data',
    tone ? ['border-[var(--tone)] text-fg', tone] : 'border-line text-fg-2',
    model.linkTo !== undefined && 'hover:underline',
    className,
  )
  const content = (
    <>
      <span aria-hidden="true" className="min-w-0 truncate">
        {model.text}
      </span>
      {meta && model.health && (
        <span aria-hidden="true" className="inline-flex shrink-0 items-center gap-0.5 font-semibold">
          {hasIssue(model.health) && <HealthIcon name="triangle-alert" className="tone-fg size-3.5 shrink-0" />}
          {meta.label}
        </span>
      )}
      <span className="sr-only">{`${model.text}. ${model.lines.join('; ')}`}</span>
    </>
  )
  const title = model.lines.join('\n')
  if (model.linkTo !== undefined) {
    return (
      <Link
        to="/services/$id"
        params={{ id: model.linkTo }}
        data-testid="backup-chip"
        title={title}
        onClick={(event) => {
          event.stopPropagation() // the row opens this service; the chip opens the other one
        }}
        className={cls}
      >
        {content}
      </Link>
    )
  }
  return (
    <span data-testid="backup-chip" title={title} className={cls}>
      {content}
    </span>
  )
}
