import { Check, CircleHelp, KeyRound, ShieldAlert, X, type LucideIcon } from 'lucide-react'
import {
  REACHABILITY_CHANNELS,
  REACHABILITY_META,
  type ReachabilityChannel,
  type ReachabilityIconName,
  type ReachabilityState,
} from '@/domain/vdcm'
import type { Vdcm } from '@/api/vdcms'
import { cn } from '@/lib/cn'

const ICONS: Record<ReachabilityIconName, LucideIcon> = {
  check: Check,
  x: X,
  key: KeyRound,
  shield: ShieldAlert,
  help: CircleHelp,
}

interface ReachabilityChipProps {
  channel: ReachabilityChannel
  state: ReachabilityState
  className?: string
}

/** One interface of a vDCM: icon + name + state word, never colour alone (§1.5). */
export function ReachabilityChip({ channel, state, className }: ReachabilityChipProps) {
  const meta = REACHABILITY_META[state]
  const info = REACHABILITY_CHANNELS.find((c) => c.key === channel)
  const Icon = ICONS[meta.icon]
  return (
    <span
      data-channel={channel}
      data-state={state}
      title={`${info?.name ?? channel}: ${meta.meaning}`}
      className={cn(
        'chip-tone inline-flex items-center gap-1 rounded-chip px-1.5 py-px text-data whitespace-nowrap',
        meta.tone,
        className,
      )}
    >
      <Icon className="tone-fg size-3.5 shrink-0" aria-hidden="true" strokeWidth={2.6} data-icon={meta.icon} />
      <span className="font-semibold">{info?.short}</span>{' '}
      <span>{meta.label}</span>
    </span>
  )
}

/** The three interfaces side by side (UI_DESIGN §4.5: REST, :9123 and :9103 shown separately). */
export function ReachabilityChips({ vdcm }: { vdcm: Pick<Vdcm, 'reachability'> }) {
  return (
    <span className="inline-flex items-center gap-1">
      {REACHABILITY_CHANNELS.map((c) => (
        <ReachabilityChip key={c.key} channel={c.key} state={vdcm.reachability[c.key]} />
      ))}
    </span>
  )
}
