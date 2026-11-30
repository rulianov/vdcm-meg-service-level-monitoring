import { useQuery } from '@tanstack/react-query'
import { ListTree } from 'lucide-react'
import { useId, useRef, useState } from 'react'
import { pidSide, pidsQuery, type PidSide } from '@/api/pids'
import { Button } from '@/components/ui/Button'
import { cn } from '@/lib/cn'
import { formatClock } from '@/lib/format'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { summaryText } from './model'
import { PidDrawer, type PidTarget } from './PidDrawer'
import { usePidService, usePidsEnabled, usePidSupport } from './usePids'

/*
 * The icon that opens the PID window (docs/DESIGN_PID_LIST.md section 5.2). Whether an entity gets one is decided by its kind alone,
 * with no device call: source, input service, output TS and output service; processing blocks, profiles, packagers, loop-through
 * and decode outputs get none. After a read answered "no list" or "not permitted" the icon stays, dimmed and aria-disabled, and
 * says why: it never uses `disabled`, so it is still reached by keyboard and explains itself.
 */

export interface PidButtonProps {
  entityId: string | undefined
  /** The entity kind from the inventory (`source`, `output_ts`, ...). */
  kind: string | undefined
  label: string
  vdcmName?: string
  protocol?: string
  /** `icon`: the 24 px glyph for tiles and table rows. `panel`: a text button for the Selected block panel. */
  variant?: 'icon' | 'panel'
  className?: string
}

const TIP = 'PID list: programmes, PMT, PCR and streams, read from the device now'

export function PidButton({ entityId, kind, label, vdcmName, protocol, variant = 'icon', className }: PidButtonProps) {
  const side = pidSide(kind)
  const serviceId = usePidService()
  if (side === undefined || entityId === undefined || entityId === '') return null
  return <Gate target={{ entityId, side, label, ...(serviceId !== undefined && { serviceId }), ...(vdcmName !== undefined && { vdcmName }), ...(protocol !== undefined && { protocol }) }} variant={variant} {...(className !== undefined && { className })} />
}

function Gate({ target, variant, className }: { target: PidTarget; variant: 'icon' | 'panel'; className?: string }) {
  const enabled = usePidsEnabled()
  const support = usePidSupport(target.entityId)
  const [open, setOpen] = useState(false)
  const reasonId = useId()
  const ref = useRef<HTMLButtonElement>(null)
  // The kill switch hides the icon; so does a read the server answered with `disabled`.
  if (!enabled || support?.code === 'disabled') return null
  const unavailable = support !== undefined
  const name = `PID list of ${target.side} ${target.label}${unavailable ? ' (not available)' : ''}`
  const title = unavailable ? `PID list not available: ${support.message}` : TIP
  const common = {
    type: 'button' as const,
    'aria-label': name,
    'aria-haspopup': 'dialog' as const,
    'aria-disabled': unavailable || undefined,
    'aria-describedby': unavailable ? reasonId : undefined,
    'data-pid-button': target.entityId,
    ref,
    title,
    onClick: (e: React.MouseEvent) => {
      // Not the click of the tile or row it sits beside.
      e.stopPropagation()
      if (!unavailable) setOpen(true)
    },
    onDoubleClick: (e: React.MouseEvent) => { e.stopPropagation() },
  }
  return (
    <>
      {variant === 'panel' ? (
        <Button {...common} className={cn('[@media(pointer:coarse)]:min-h-11', unavailable && 'opacity-60', className)}>
          <ListTree className="size-4" aria-hidden="true" />
          PID list
        </Button>
      ) : (
        <button
          {...common}
          className={cn(
            'nodrag nopan inline-grid size-6 place-items-center rounded-chip text-fg-2 hover:bg-raised hover:text-fg [@media(pointer:coarse)]:size-8',
            unavailable && 'text-fg-muted hover:bg-transparent hover:text-fg-muted',
            className,
          )}
        >
          <ListTree className="size-3.5" aria-hidden="true" />
        </button>
      )}
      {unavailable && <span id={reasonId} className="sr-only">{support.message}</span>}
      {open && <PidDrawer target={target} returnFocusTo={ref} onClose={() => { setOpen(false) }} />}
    </>
  )
}

/** "1 programme (SID 1), 4 PIDs, none scrambled · from the last read, 11:38": what the page already knows, with no device call. */
export function PidSummary({ entityId, kind }: { entityId: string | undefined; kind: string | undefined }) {
  const side: PidSide | undefined = pidSide(kind)
  const { preferences } = usePreferences()
  const serviceId = usePidService()
  const { data } = useQuery({ ...pidsQuery(entityId ?? '', serviceId), enabled: false })
  if (side === undefined || entityId === undefined || data === undefined || data.programmes.length === 0) return null
  const at = data.observedAt !== undefined ? new Date(data.observedAt) : undefined
  return (
    <>
      <dt className="text-fg-2">PIDs</dt>
      <dd>
        {summaryText(data)}
        {at && !Number.isNaN(at.getTime()) && <span className="text-fg-2"> · from the last read, {formatClock(at, preferences.timeZone).slice(0, 5)}</span>}
      </dd>
    </>
  )
}
