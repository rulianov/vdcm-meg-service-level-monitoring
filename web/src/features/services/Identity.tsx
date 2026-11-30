import { Link } from '@tanstack/react-router'
import type { ServiceIdentityInfo, ServiceSummary } from '@/api/services'
import { cn } from '@/lib/cn'

const BASIS_TEXT: Record<string, string> = {
  sync_id: 'sync ID',
  channel_id: 'channel ID',
  name: 'name',
  generic_name: 'generated name',
  anchor: 'no name',
}

/** The identity a row speaks with: the one of a service, or the least reliable instance of a channel group. */
export function identityOf(services: readonly ServiceSummary[]): ServiceIdentityInfo | undefined {
  let worst: ServiceIdentityInfo | undefined
  for (const s of services) {
    if (s.identity && (!worst || s.identity.confidence < worst.confidence)) worst = s.identity
  }
  return worst
}

/** "Identity: low confidence (generated name): the device names the service with a word and a number only." */
export function identityText(i: ServiceIdentityInfo): string {
  const basis = BASIS_TEXT[i.basis] ?? i.basis
  return i.reliable ? `Identity: reliable (${basis}). ${i.reason}` : `Identity: low confidence (${basis}). ${i.reason}`
}

interface IdentityMarkProps {
  identity: ServiceIdentityInfo | undefined
  className?: string
}

/**
 * The Identity column of the service list (docs/DESIGN_PROGRAMME_LEVEL.md section 8, P5): "Reliable", or "Low confidence" with the reason in the
 * tooltip and a link to Admin > Service identity, where it says what to configure. Nothing assessed yet is a dash.
 */
export function IdentityMark({ identity, className }: IdentityMarkProps) {
  if (!identity) return <span className="text-fg-muted">–</span>
  if (identity.reliable) {
    return (
      <span className={cn('text-fg-2', className)} title={identityText(identity)}>
        Reliable
      </span>
    )
  }
  return (
    <Link
      to="/admin"
      search={{ tab: 'identity' } as never}
      onClick={(event) => {
        event.stopPropagation() // the row opens the service
      }}
      title={identityText(identity)}
      aria-label={identityText(identity)}
      data-identity="low"
      className={cn('inline-flex whitespace-nowrap rounded-chip border border-state-warning px-1.5 text-data text-state-warning underline-offset-2 hover:underline', className)}
    >
      Low confidence
    </Link>
  )
}

/**
 * The line of the service header: the identity in words, why, and where to change it (Admin > Service identity) and to say which entities are
 * one programme and which are different (Admin > Programme overrides).
 */
export function IdentityLine({ service }: { service: ServiceSummary }) {
  const i = service.identity
  if (!i) return null
  return (
    <p className="flex flex-wrap items-baseline gap-x-2 text-fg-2" data-identity-line={i.reliable ? 'reliable' : 'low'}>
      <span className={cn('font-medium', i.reliable ? 'text-fg' : 'text-state-warning')}>Identity: {i.reliable ? 'reliable' : 'low confidence'}</span>
      <span>
        {BASIS_TEXT[i.basis] ?? i.basis}, {Math.round(i.confidence * 100)} %{i.service ? ` (${i.service})` : ''}.
      </span>
      {!i.reliable && i.reason && <span>{i.reason}.</span>}
      <Link to="/admin" search={{ tab: 'identity' } as never} className="text-accent underline-offset-2 hover:underline">
        Service identity
      </Link>
      <Link to="/admin" search={{ tab: 'programmes', service: service.id } as never} className="text-accent underline-offset-2 hover:underline">
        Programme overrides
      </Link>
    </p>
  )
}
