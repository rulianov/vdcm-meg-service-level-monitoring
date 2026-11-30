import * as DropdownMenu from '@radix-ui/react-dropdown-menu'
import { Link } from '@tanstack/react-router'
import { Activity, ChevronDown } from 'lucide-react'
import type { AlarmItem } from '@/api/alarms'
import { cn } from '@/lib/cn'
import { windowAround } from '@/lib/timeWindow/windowAround'

/*
 * "Jump to this alarm's time": the Metrics tab of the first service the alarm affects (of the vDCM when no service is
 * affected) with a frozen window around the alarm, `at` for the marker and `alarm` for the highlighted lane
 * (docs/UI_DESIGN.md "Global time window", "Zoom and links").
 */

/** What an alarm needs for the link. */
export type JumpAlarm = Pick<AlarmItem, 'id' | 'openedAt' | 'clearedAt' | 'services' | 'subject'>

export interface JumpTarget {
  kind: 'service' | 'vdcm'
  id: string
  name: string
}

/** One target per affected service; the vDCM itself when the alarm affects none. */
export function jumpTargets(alarm: Pick<AlarmItem, 'services' | 'subject'>): JumpTarget[] {
  if (alarm.services && alarm.services.length > 0) return alarm.services.map((s) => ({ kind: 'service' as const, id: s.id, name: s.name }))
  return alarm.subject.vdcmId ? [{ kind: 'vdcm', id: alarm.subject.vdcmId, name: alarm.subject.vdcmName }] : []
}

const LINK = 'inline-flex items-center gap-1.5 text-accent underline-offset-2 hover:underline'

type JumpLinkProps = Omit<React.ComponentProps<'a'>, 'href'> & { alarm: JumpAlarm; to: JumpTarget; now: Date; onNavigate?: () => void }

/** The link to one target. It passes unknown props on, so that the menu item of Radix can wrap it (`asChild`). */
function JumpLink({ alarm, to: target, now, onNavigate, onClick, ...rest }: JumpLinkProps) {
  const around = windowAround(alarm, now.getTime())
  if (!around) return null
  const search = { tab: 'metrics' as const, ...around.params, alarm: alarm.id }
  const handle = (event: React.MouseEvent<HTMLAnchorElement>) => {
    onClick?.(event)
    event.stopPropagation() // the row must not open the drawer as well
    onNavigate?.()
  }
  return target.kind === 'service' ? (
    <Link to="/services/$id" params={{ id: target.id }} search={search} {...rest} onClick={handle} />
  ) : (
    <Link to="/devices/$id" params={{ id: target.id }} search={search} {...rest} onClick={handle} />
  )
}

interface AlarmTimeJumpProps {
  alarm: JumpAlarm
  /** The page's clock: an alarm that is still open ends its window now. */
  now: Date
  /** `icon`: a compact button for a table row. `text`: the words, for a drawer. */
  variant: 'icon' | 'text'
  /** Called when a link is followed (a drawer closes itself). */
  onNavigate?: () => void
}

/** The link or, for an alarm that affects several services, a small menu to choose the service whose metrics to open. */
export function AlarmTimeJump({ alarm, now, variant, onNavigate }: AlarmTimeJumpProps) {
  const targets = jumpTargets(alarm)
  if (targets.length === 0 || Number.isNaN(Date.parse(alarm.openedAt))) return null
  const label = "Jump to this alarm's time"
  const first = targets[0]
  if (!first) return null
  const where = first.kind === 'service' ? `service ${first.name}` : 'the device'
  const iconClass = 'inline-flex size-6 items-center justify-center rounded-chip text-fg-2 hover:bg-surface hover:text-fg'
  const content =
    variant === 'icon' ? (
      <Activity className="size-4" aria-hidden="true" />
    ) : (
      <>
        <Activity className="size-4" aria-hidden="true" />
        {label}
      </>
    )

  if (targets.length === 1) {
    return (
      <JumpLink alarm={alarm} now={now} to={first} {...(onNavigate && { onNavigate })} className={variant === 'icon' ? iconClass : LINK}>
        {content}
        {variant === 'icon' && <span className="sr-only">{`${label}: metrics of ${where}`}</span>}
      </JumpLink>
    )
  }

  return (
    // The wrapper keeps clicks and keys on the menu from reaching the table row.
    // eslint-disable-next-line jsx-a11y/no-static-element-interactions -- only stops propagation
    <span
      onClick={(event) => {
        event.stopPropagation()
      }}
      onKeyDown={(event) => {
        event.stopPropagation()
      }}
      className="inline-flex"
    >
      <DropdownMenu.Root>
        <DropdownMenu.Trigger
          aria-label={`${label}: choose a service`}
          className={cn(variant === 'icon' ? iconClass : LINK, 'cursor-pointer')}
        >
          {content}
          <ChevronDown className="size-3" aria-hidden="true" />
        </DropdownMenu.Trigger>
        <DropdownMenu.Portal>
          <DropdownMenu.Content align="start" sideOffset={4} className="z-50 min-w-40 rounded-card border border-line bg-raised p-1 text-fg shadow-raised">
            <DropdownMenu.Label className="px-2 py-1 text-data text-fg-2">Open the metrics of</DropdownMenu.Label>
            {targets.map((t) => (
              <DropdownMenu.Item key={`${t.kind}-${t.id}`} asChild>
                <JumpLink alarm={alarm} now={now} to={t} {...(onNavigate && { onNavigate })} className="block rounded-chip px-2 py-1 outline-none data-[highlighted]:bg-surface">
                  {t.name}
                </JumpLink>
              </DropdownMenu.Item>
            ))}
          </DropdownMenu.Content>
        </DropdownMenu.Portal>
      </DropdownMenu.Root>
    </span>
  )
}
