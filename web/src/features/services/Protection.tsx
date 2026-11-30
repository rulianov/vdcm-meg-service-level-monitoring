import * as Popover from '@radix-ui/react-popover'
import { Link } from '@tanstack/react-router'
import { ArrowRightLeft, ChevronDown, CircleHelp, Info, Link2, ShieldAlert, ShieldCheck, ShieldOff, ShieldQuestionMark, ShieldX, type LucideIcon } from 'lucide-react'
import type { ReactNode } from 'react'
import type { ServiceRelation } from '@/api/relations'
import type { ServiceRedundancy, ServiceSummary } from '@/api/services'
import { HealthIcon } from '@/components/icons'
import { ProtectedChip } from '@/components/ui/StateBadge'
import { HEALTH_META } from '@/domain/health'
import { cn } from '@/lib/cn'
import { BackupChip } from './BackupChip'
import { backedUpBy, backupOf, healthWord } from './relations'
import {
  backupCount,
  deviceChip,
  isProtectedRow,
  isUrlOnly,
  onAirChip,
  protectionChip,
  protectionSentence,
  type ChipTone,
  type ProtectionIconName,
} from './protectionModel'

/*
 * Identity and protection of a service (docs/UI_DESIGN.md "Service identity and protection"). The name is the main service
 * and never changes with the carrying leg; next to it three separate things say what the redundancy is doing:
 *   1. the protection chip (shield + word): does the service have a backup that can take over, and how well;
 *   2. the on-air chip (ON MAIN, ON BACKUP): which side carries it now;
 *   3. in the header, one chip per device that holds a leg, each with its own role, on-air or standby state and health.
 * The names of backup services are not shown next to the main: they are in the popover of the protection chip.
 */

const TONE: Record<ChipTone, string> = {
  ok: 'tone-ok',
  warning: 'tone-warning',
  alarm: 'tone-alarm',
  unknown: 'tone-unknown',
  info: 'tone-info',
  neutral: 'tone-unknown',
}

const ICON: Record<ProtectionIconName, { Icon: LucideIcon; name: string }> = {
  'shield-check': { Icon: ShieldCheck, name: 'shield-check' },
  'shield-alert': { Icon: ShieldAlert, name: 'shield-alert' },
  'shield-x': { Icon: ShieldX, name: 'shield-x' },
  'shield-question': { Icon: ShieldQuestionMark, name: 'shield-question' },
  'shield-off': { Icon: ShieldOff, name: 'shield-off' },
  link: { Icon: Link2, name: 'link' },
}

const chipBase = 'inline-flex shrink-0 items-center gap-1 rounded-chip border px-1.5 py-px text-data font-semibold whitespace-nowrap text-fg'

/** The shield, the word and the tone: the protection of the service. With `asButton` it is the trigger of the enclosing Popover.Root. */
export function ProtectionChip({ redundancy, count = false, className, asButton = false }: { redundancy: ServiceRedundancy; count?: boolean; className?: string; asButton?: boolean }) {
  const m = protectionChip(redundancy)
  const { Icon, name } = ICON[m.icon]
  const n = count ? backupCount(redundancy) : ''
  const body = (
    <>
      <Icon className="tone-fg size-4 shrink-0" aria-hidden="true" data-icon={name} strokeWidth={2.2} />
      <span>{m.text}</span>
      {n && <span className="font-normal text-fg-2">· {n}</span>}
      {asButton && <ChevronDown className="size-3.5 shrink-0 text-fg-2" aria-hidden="true" />}
    </>
  )
  const cls = cn(chipBase, TONE[m.tone], m.tone === 'neutral' ? 'border-line border-dashed' : 'border-[var(--tone)]', className)
  if (asButton) {
    return (
      <Popover.Trigger data-testid="protection-chip" data-status={redundancy.status} title={m.title} aria-label={`${m.text}. ${m.title}. Show the backups`} className={cn(cls, 'cursor-pointer hover:bg-raised')}>
        {body}
      </Popover.Trigger>
    )
  }
  return (
    <span data-testid="protection-chip" data-status={redundancy.status} title={m.title} className={cls}>
      {body}
    </span>
  )
}

/** ON MAIN, ON BACKUP or ON ALTERNATE, with its own glyph. `by` adds what carries when on a backup. */
export function OnAirChip({ redundancy, abnormal, by = false, className }: { redundancy: ServiceRedundancy; abnormal: boolean; by?: boolean; className?: string }) {
  const m = onAirChip(redundancy, abnormal)
  if (!m) return null
  const Icon = m.tone === 'unknown' ? CircleHelp : m.marked ? ArrowRightLeft : Info
  const tone = m.tone === 'info' ? 'border-accent' : m.tone === 'neutral' ? 'border-line' : 'border-[var(--tone)]'
  return (
    <span
      data-testid="onair-chip"
      data-on-air={redundancy.onAir}
      title={m.by ? `${m.title}\n${m.by}` : m.title}
      className={cn(chipBase, 'min-w-0 max-w-full shrink', m.tone !== 'info' && TONE[m.tone], tone, !m.marked && 'font-medium text-fg-2', className)}
    >
      {m.marked && <Icon className={cn('size-4 shrink-0', m.tone === 'info' ? 'text-accent' : 'tone-fg')} aria-hidden="true" strokeWidth={2.2} />}
      <span>{m.text}</span>
      {by && m.by && <span className="min-w-0 truncate font-normal text-fg-2">· {m.by}</span>}
      <span className="sr-only">. {m.sentence}</span>
    </span>
  )
}

/** One device of the service: "MUX 01 · main on air · WARNING". A dashed outline marks a standby device, as in the Path tab. */
export function DeviceChip({ device }: { device: ServiceRedundancy['devices'][number] }) {
  const m = deviceChip(device)
  const meta = HEALTH_META[m.health]
  return (
    <span
      data-testid="device-chip"
      data-device={device.name}
      data-standby={m.standby ? 'true' : 'false'}
      title={m.title}
      className={cn('inline-flex min-w-0 items-center gap-1 rounded-chip border px-1.5 py-px text-data whitespace-nowrap', m.standby ? 'border-dashed border-line text-fg-2' : 'border-line text-fg')}
    >
      <span className="truncate font-semibold">{m.name}</span>{' '}
      <span aria-hidden="true">·</span>{' '}
      <span>{m.state}</span>
      {m.input && (
        <>
          {' '}
          <span aria-hidden="true">·</span>{' '}
          <span>{m.input}</span>
        </>
      )}
      {m.health !== 'OK' && (
        <>
          {' '}
          <span aria-hidden="true">·</span>{' '}
          <span className={cn('inline-flex items-center gap-0.5 font-semibold', meta.tone)}>
            <HealthIcon name={meta.icon} className="tone-fg size-3.5 shrink-0" />
            <span className="text-fg">{m.healthLabel}</span>
          </span>
        </>
      )}
    </span>
  )
}

/**
 * The marks of a list row (Services, channels, Overview): the protection chip and, on a backup, the ON BACKUP chip. A service
 * without a backup has no mark (the absence is the statement; the header says NOT PROTECTED, or how many URLs a source has). An
 * unknown on-air state is a statement for the header only: a row never shows it. Without a `redundancy` field
 * (the server does not say: legacy model) it is the old PROTECTED chip for a service that runs on its backup, as before.
 */
export function ProtectionMarks({ service }: { service: Pick<ServiceSummary, 'redundancy' | 'protected'> }) {
  const r = service.redundancy
  if (!r) return service.protected ? <ProtectedChip /> : null
  if (!isProtectedRow({ redundancy: r })) return null
  const on = onAirChip(r, service.protected)
  return (
    <>
      <ProtectionChip redundancy={r} />
      {on?.marked && on.tone !== 'unknown' && <OnAirChip redundancy={r} abnormal={service.protected} />}
      <span className="sr-only">. {protectionSentence(r, service.protected)}</span>
    </>
  )
}

/**
 * The mark of a channel row that stands for several instances: ON BACKUP when any of them runs on a backup (the row is closed,
 * the instance is not in sight), with how many. Nothing otherwise: each instance carries its own marks once the row is opened.
 */
export function GroupProtectionMarks({ services }: { services: readonly Pick<ServiceSummary, 'redundancy'>[] }) {
  const on = services.filter((s) => s.redundancy?.onAir === 'backup' && s.redundancy.status !== 'none').length
  if (on === 0) return <span className="text-fg-muted">–</span>
  return (
    <span data-testid="group-onair" className={cn(chipBase, 'border-accent')} title={`${String(on)} of ${String(services.length)} instances run on a backup. It is the same channel, not another one`}>
      <ArrowRightLeft className="size-4 shrink-0 text-accent" aria-hidden="true" strokeWidth={2.2} />
      <span>ON BACKUP</span>
      <span className="font-normal text-fg-2">· {on} of {services.length}</span>
    </span>
  )
}

/** The backup chip of a list row is the old one unless the server says the protection itself: then the names are one click away. */
export function RowBackupChip({ service }: { service: Pick<ServiceSummary, 'redundancy' | 'relations'> }) {
  if (service.redundancy) return null
  return <BackupChip relations={service.relations} />
}

const LEVEL_WORD: Record<string, string> = {
  input_ts: 'Input TS backup',
  input_merge: 'Input hitless merge',
  input_url: 'Input URLs',
  svc_alternate: 'Service alternate',
  out_alternate: 'Output alternate',
  out_merge: 'Output merge',
}

function layerTitle(l: ServiceRedundancy['layers'][number]): string {
  if (l.kind === 'device') return 'Standby device'
  return LEVEL_WORD[l.level ?? ''] ?? (l.kind === 'merge' ? 'Merge' : 'Redundancy group')
}

const link = (r: ServiceRelation): ReactNode => (
  <Link to="/services/$id" params={{ id: r.serviceId }} className="font-medium text-accent underline-offset-2 hover:underline">
    {r.name}
  </Link>
)

/** What the popover of the protection chip lists: the layers, the devices with their legs, the backup services by name. */
function ProtectionDetails({ redundancy, relations, onOpenPath }: { redundancy: ServiceRedundancy; relations: readonly ServiceRelation[] | undefined; onOpenPath?: () => void }) {
  const by = backedUpBy(relations)
  const of = backupOf(relations)
  return (
    <div className="flex flex-col gap-2" data-testid="protection-details">
      <h2 className="font-semibold">Protection</h2>
      <p className="text-fg-2">{protectionChip(redundancy).title}.</p>
      {redundancy.layers.length > 0 && (
        <ul aria-label="Protection layers" className="flex flex-col gap-1">
          {redundancy.layers.map((l, i) => (
            <li key={`${l.kind}:${l.level ?? ''}:${String(i)}`}>
              <span className="font-medium">{layerTitle(l)}</span>
              <span className="text-fg-2">
                {' '}
                · {l.backups === 1 ? '1 backup' : `${String(l.backups)} backups`} · {l.status}
                {l.mode ? ` · ${l.mode}` : ''}
              </span>
            </li>
          ))}
        </ul>
      )}
      {redundancy.devices.some((d) => d.legs && d.legs.length > 0) && (
        <ul aria-label="Legs per device" className="flex flex-col gap-1">
          {redundancy.devices
            .filter((d) => d.legs && d.legs.length > 0)
            .map((d) => (
              <li key={d.id}>
                <span className="font-medium">{d.name}</span>
                <ul className="pl-3 text-fg-2">
                  {(d.legs ?? []).map((l, i) => (
                    <li key={`${l.role}:${String(l.index)}:${String(i)}`}>
                      {l.role} {l.label ?? ''} · {l.carrying ? 'carrying' : 'standby'} · {l.health}
                    </li>
                  ))}
                </ul>
              </li>
            ))}
        </ul>
      )}
      {(by.length > 0 || of.length > 0) && (
        <ul aria-label="Backup services" className="flex flex-col gap-1">
          {by.map((r) => (
            <li key={`by:${r.serviceId}:${r.via.entityId}`}>
              Backup service: {link(r)} <span className="text-fg-2">({r.active ? 'on air' : 'standby'}, {healthWord(r.health)})</span>
            </li>
          ))}
          {of.map((r) => (
            <li key={`of:${r.serviceId}:${r.via.entityId}`}>
              Used as backup for {link(r)} <span className="text-fg-2">({r.active ? 'on air' : 'standby'})</span>
            </li>
          ))}
        </ul>
      )}
      {onOpenPath && (
        <button type="button" onClick={onOpenPath} className="self-start text-accent underline-offset-2 hover:underline">
          Open the Path tab
        </button>
      )}
    </div>
  )
}

/**
 * The protection strip of the service header: the protection chip (a button: the backups are one click away), the on-air chip
 * with what carries, and one chip per device. Without `redundancy` it is the old PROTECTED chip for a service on its backup.
 */
export function ProtectionStrip({ service, relations, onOpenPath }: { service: ServiceSummary; relations: readonly ServiceRelation[] | undefined; onOpenPath?: () => void }) {
  const r = service.redundancy
  if (!r) return null
  return (
    <div data-testid="protection-strip" className="flex flex-wrap items-center gap-x-2 gap-y-1.5">
      <Popover.Root>
        <ProtectionChip redundancy={r} count asButton />
        <Popover.Portal>
          <Popover.Content
            side="bottom"
            align="start"
            sideOffset={6}
            collisionPadding={8}
            data-testid="protection-popover"
            className="z-50 max-h-[70dvh] w-[min(28rem,calc(100vw-1rem))] overflow-y-auto rounded-card border border-line bg-raised p-3 text-fg shadow-raised"
          >
            <ProtectionDetails redundancy={r} relations={relations} {...(onOpenPath && { onOpenPath })} />
          </Popover.Content>
        </Popover.Portal>
      </Popover.Root>
      <OnAirChip redundancy={r} abnormal={service.protected} by />
      {r.devices.length > 0 && !isUrlOnly(r) && (
        <ul aria-label="Devices" className="flex min-w-0 flex-wrap items-center gap-1.5">
          {r.devices.map((d) => (
            <li key={d.id} className="min-w-0">
              <DeviceChip device={d} />
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
