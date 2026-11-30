import { Link } from '@tanstack/react-router'
import { Info } from 'lucide-react'
import { HealthIcon } from '@/components/icons'
import type { HealthIconName } from '@/domain/health'
import { netText, netTitle } from '@/domain/netEndpoint'
import { cn } from '@/lib/cn'
import { GROUP_BOX, groupParts, type GroupFlag, type GroupLegView, type GroupTone, type GroupView } from './groups'

/*
 * The box of a redundancy group in the card of a device (flow view; docs/REDUNDANCY_REBUILD.md WP7): the level, the mode the
 * device is configured with, the state in words and a shape (never colour alone), the note of the rules, and one row for each
 * leg with its role, whether it carries, and what is worth a tag (idle standby, fallback, not in use, the backup service the
 * sender belongs to). The heights are fixed (groups.ts `groupHeight`), so the blocks of the card are where the layout says.
 */

const TONE_CLASS: Record<GroupTone, string> = {
  ok: 'tone-ok chip-tone',
  warning: 'tone-warning chip-tone',
  alarm: 'tone-alarm chip-tone',
  neutral: 'tone-unknown chip-tone border-dashed',
  info: 'border border-accent/55 bg-accent/10 text-fg',
}

const TONE_ICON: Record<Exclude<GroupTone, 'info'>, HealthIconName> = {
  ok: 'circle-check',
  warning: 'triangle-alert',
  alarm: 'octagon-x',
  neutral: 'circle-help',
}

function ToneIcon({ tone }: { tone: GroupTone }) {
  if (tone === 'info') return <Info className="size-4 shrink-0 text-accent" aria-hidden="true" data-icon="info" />
  return <HealthIcon name={TONE_ICON[tone]} className="tone-fg size-4 shrink-0" />
}

/** The state of a group: shape, tone and words. `title` is what it means. */
export function GroupStateBadge({ group }: { group: Pick<GroupView, 'stateText' | 'stateTone' | 'stateTitle' | 'stateKind'> }) {
  return (
    <span
      data-group-state={group.stateKind}
      data-tone={group.stateTone}
      title={group.stateTitle}
      className={cn('inline-flex shrink-0 items-center gap-1 rounded-chip px-1.5 py-px text-data font-semibold whitespace-nowrap', TONE_CLASS[group.stateTone])}
    >
      <ToneIcon tone={group.stateTone} />
      <span>{group.stateText}</span>
    </span>
  )
}

const FLAG_CLASS: Record<GroupTone, string> = {
  ok: 'border-state-ok text-fg',
  warning: 'border-state-warning text-fg',
  alarm: 'border-state-alarm text-state-alarm',
  neutral: 'border-dashed border-fg-2 text-fg-2',
  info: 'border-accent/55 bg-accent/10 text-accent',
}

function Flag({ flag }: { flag: GroupFlag }) {
  return (
    <span
      data-group-flag={flag.id}
      title={flag.title}
      className={cn('inline-flex h-6 shrink-0 items-center rounded-chip border px-1.5 text-label font-semibold whitespace-nowrap', FLAG_CLASS[flag.tone])}
    >
      {flag.text}
    </span>
  )
}

const CHIP_BASE = 'inline-flex h-5 min-w-0 shrink-0 items-center rounded-chip border px-1.5 text-label font-semibold whitespace-nowrap'

function LegRow({ leg, height }: { leg: GroupLegView; height: number }) {
  const idle = leg.idle && !leg.carrying
  return (
    <li
      data-leg={leg.pos}
      data-leg-role={leg.role}
      data-leg-carrying={leg.carrying || undefined}
      data-leg-status={leg.status.text}
      style={{ height }}
      className={cn('flex flex-col justify-center gap-0.5 overflow-hidden border-t border-line px-2', leg.notInUse && 'opacity-70')}
    >
      <span className="flex min-w-0 items-center gap-1.5">
        {leg.letter && <span className="section-label shrink-0 rounded-chip border border-accent/55 bg-accent/10 px-1 text-accent">{leg.letter}</span>}
        <span title={leg.label} className={cn('num min-w-0 truncate font-semibold', leg.endpoint ? 'shrink' : 'flex-1', leg.virtual && 'italic font-normal text-fg-2')}>
          {leg.label}
        </span>
        {leg.endpoint && (
          // The network port or destination, muted, after the label whose internal port stays; the sentence is the tooltip.
          <span data-net title={netTitle(leg.endpoint)} className="num min-w-0 max-w-[55%] flex-1 truncate text-fg-2">
            {netText(leg.endpoint)}
          </span>
        )}
        <span
          data-tone={leg.status.tone}
          title={leg.status.title}
          className={cn('inline-flex shrink-0 items-center gap-1 rounded-chip px-1.5 text-label font-semibold whitespace-nowrap', TONE_CLASS[leg.status.tone])}
        >
          {leg.status.text}
        </span>
      </span>
      <span className="flex min-w-0 items-center gap-1 overflow-hidden">
        <span
          title={`${leg.roleLabel} leg`}
          className={cn(CHIP_BASE, leg.carrying ? 'border-accent/55 bg-accent/10 text-accent' : 'border-dashed border-fg-2 text-fg-2')}
        >
          {leg.roleLabel}
        </span>
        {leg.fallback && (
          <span
            title="Mixed mode: the last-priority backup. It is the only leg of this group that warns while it carries"
            className={cn(CHIP_BASE, leg.carrying ? 'border-state-warning text-fg' : 'border-dashed border-fg-2 text-fg-2')}
          >
            FALLBACK
          </span>
        )}
        {idle && (
          <span title={leg.status.title} className={cn(CHIP_BASE, 'border-dashed border-fg-2 text-fg-2')}>
            IDLE
          </span>
        )}
        {leg.chip &&
          (leg.chip.serviceId !== undefined ? (
            <Link
              to="/services/$id"
              params={{ id: leg.chip.serviceId }}
              data-leg-chip={leg.chip.serviceId}
              title={leg.chip.title}
              className={cn(CHIP_BASE, 'nodrag nopan border-dashed border-fg-2 text-fg-2 hover:border-accent hover:text-accent')}
            >
              <span className="truncate">{leg.chip.text}</span>
            </Link>
          ) : (
            <span data-leg-chip="" title={leg.chip.title} className={cn(CHIP_BASE, 'border-dashed border-fg-2 text-fg-2')}>
              <span className="truncate">{leg.chip.text}</span>
            </span>
          ))}
      </span>
    </li>
  )
}

const BORDER_CLASS: Record<GroupTone, string> = {
  ok: 'border-line',
  info: 'border-accent/55',
  warning: 'border-state-warning',
  alarm: 'border-state-alarm',
  neutral: 'border-dashed border-line',
}

/** One group. `textW` is the width the text has inside the card (the height of the note and the flags were counted from it). */
export function GroupBox({ group, textW, height }: { group: GroupView; textW: number; height: number }) {
  const parts = groupParts(group, textW)
  return (
    <div
      role="group"
      aria-label={group.sentence}
      data-group={group.id}
      data-group-level={group.level}
      data-group-tone={group.tone}
      style={{ height }}
      className={cn('shrink-0 overflow-hidden rounded-card border-2 bg-surface', BORDER_CLASS[group.tone])}
    >
      <div style={{ height: GROUP_BOX.head }} className="flex flex-col justify-center gap-1 px-2">
        <span className="section-label flex min-w-0 items-center gap-1.5 text-fg-2">
          <span className="truncate font-semibold">{group.levelLabel}</span>
          {group.laneLabel && <span className="min-w-0 truncate normal-case" title={group.laneLabel}>· {group.laneLabel}</span>}
        </span>
        <span className="flex min-w-0 items-center gap-2">
          <GroupStateBadge group={group} />
          {group.modeText !== '' && (
            <span data-group-mode title={group.modeTitle} className="min-w-0 truncate text-data text-fg-2">
              {group.modeText}
            </span>
          )}
        </span>
      </div>
      {group.flags.length > 0 && (
        <div style={{ height: parts.flags }} className="flex flex-wrap content-start gap-1 overflow-hidden px-2 pt-0.5">
          {group.flags.map((f) => (
            <Flag key={f.id} flag={f} />
          ))}
        </div>
      )}
      {group.note && (
        <p
          data-group-note
          data-tone={group.noteTone}
          title={group.note}
          style={{ height: parts.note }}
          className={cn('overflow-hidden px-2 py-1 text-data', group.noteTone === 'warning' || group.noteTone === 'alarm' ? 'text-fg' : 'text-fg-2')}
        >
          {group.note}
        </p>
      )}
      {!group.compact && (
        <ul aria-label={`Legs of ${group.levelLabel}`}>
          {group.legs.map((l) => (
            <LegRow key={l.pos} leg={l} height={GROUP_BOX.legRow} />
          ))}
        </ul>
      )}
    </div>
  )
}
