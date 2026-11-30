import { Link } from '@tanstack/react-router'
import type { MemberBrief, ServiceSummary } from '@/api/services'
import { RelativeTime } from '@/components/ui/RelativeTime'
import { ProtectedChip, StateBadge } from '@/components/ui/StateBadge'
import { asHealth } from '@/domain/health'
import { DeviceTagChips } from '@/features/deviceTags'
import type { TimeZoneMode } from '@/lib/format'
import { BackupBanner } from './BackupBanner'
import { IdentityLine } from './Identity'
import { FunctionChips, healthBreakdown } from './parts'
import { ProtectionStrip } from './Protection'
import { ServiceTags } from './ServiceTags'

/**
 * The services a merged service is made of (they read one input and only go through different processing stages): each
 * with its own health in words, so the problem branch is named. Nothing for a single service.
 */
function MemberBreakdown({ members, count, truncated }: { members: readonly MemberBrief[]; count: number; truncated: boolean }) {
  if (count < 2) return null
  return (
    <ul aria-label="Services in this merged service" className="flex flex-wrap gap-x-4 gap-y-1">
      {members.map((m) => (
        <li key={m.id} className="inline-flex min-w-0 flex-wrap items-center gap-1.5">
          <StateBadge state={asHealth(m.health)} />
          <span className="min-w-0 font-medium">{m.name}</span>
          <FunctionChips functions={m.functions} />
          {m.alarmCount > 0 && (
            <span className="text-fg-2">
              {m.alarmCount} {m.alarmCount === 1 ? 'alarm' : 'alarms'}
            </span>
          )}
          {m.devices.length > 0 && <span className="text-fg-2">on {m.devices.join(', ')}</span>}
        </li>
      ))}
      {truncated && <li className="text-fg-2">and {count - members.length} more</li>}
    </ul>
  )
}

interface ServiceHeaderProps {
  service: ServiceSummary
  deviceTags: readonly string[] | undefined
  now: Date
  zone: TimeZoneMode
  /** Opens the Path tab: the protection popover offers it. */
  onOpenPath?: () => void
}

/**
 * The header of the service page (docs/UI_DESIGN.md "Service identity and protection"): the health, the name of the MAIN
 * service (it does not change with the carrying leg), then the protection strip (protected or not, on main or on backup, one
 * chip per device), then the facts. The names of backup services are not in it: they are in the popover of the protection
 * chip. Without the protection of the server (legacy model) it is the header it always was.
 */
export function ServiceHeader({ service, deviceTags, now, zone, onOpenPath }: ServiceHeaderProps) {
  return (
    <>
      <header className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center gap-3">
          <StateBadge state={asHealth(service.health)} />
          <h1 id="page-title" className="text-title font-semibold" {...(service.names.length > 0 && { title: `Also named: ${service.names.join(', ')}` })}>
            {service.name}
          </h1>
          {service.memberCount > 1 && (
            <span className="rounded-chip border border-line px-1 text-data text-fg-2" title="Services that read the same input are shown as one">
              {service.memberCount} services · {healthBreakdown(service.healthCounts)}
            </span>
          )}
          {service.channelId && <span className="text-fg-2">{service.channelId}</span>}
          {!service.redundancy && service.protected && <ProtectedChip />}
        </div>
        <ProtectionStrip service={service} relations={service.relations} {...(onOpenPath && { onOpenPath })} />
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-fg-2">
          <FunctionChips functions={service.functions} />
          <span>
            {service.health} since <RelativeTime iso={service.healthSince} now={now} zone={zone} />
          </span>
          <span>
            {service.alarmCount} open {service.alarmCount === 1 ? 'alarm' : 'alarms'}
          </span>
          <span className="inline-flex flex-wrap items-center gap-x-2">
            on
            {service.vdcms.map((v) => (
              <Link key={v.id} to="/devices/$id" params={{ id: v.id }} className="text-accent underline-offset-2 hover:underline">
                {v.name}
              </Link>
            ))}
          </span>
          {deviceTags && deviceTags.length > 0 && (
            <span className="inline-flex items-center gap-1.5">
              Device tags <DeviceTagChips tags={deviceTags} />
            </span>
          )}
          <ServiceTags service={service} />
        </div>
        <MemberBreakdown members={service.members} count={service.memberCount} truncated={service.membersTruncated === true} />
        <IdentityLine service={service} />
        {service.notes && service.notes.length > 0 && service.alarmCount === 0 && (
          <p className="text-fg-2">
            <span className="font-medium text-fg">Why {service.health}:</span> {service.notes.join('; ')}.
          </p>
        )}
      </header>
      {/* With the protection of the service said by the server, the backup services are named in the popover of the protection chip. */}
      {!service.redundancy && <BackupBanner serviceName={service.name} relations={service.relations} />}

    </>
  )
}
