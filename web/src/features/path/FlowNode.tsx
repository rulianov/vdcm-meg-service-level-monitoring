import { useNavigate } from '@tanstack/react-router'
import { ChevronRight, Lock, LockOpen, X } from 'lucide-react'
import type { CSSProperties } from 'react'
import { StateBadge } from '@/components/ui/StateBadge'
import { compactNet } from '@/domain/netEndpoint'
import { SwitchButton, useRowSwitch } from '@/features/actions/PathSwitch'
import { cn } from '@/lib/cn'
import { BackupChips } from './BackupParts'
import type { Box } from './flowLayout'
import { FLOW_ICONS } from './flowIcons'
import { edgeSentence, nodeSentence, nodeTooltip, type FlowEdge, type FlowHop, type FlowNode, type FlowPill, type PillTone } from './flowModel'
import type { RowModel, SharedOwner } from './model'

const TONE: Record<PillTone, string> = {
  neutral: 'border-line text-fg-2',
  descrambled: 'border-flow-lock/55 bg-flow-lock/10 text-flow-lock',
  decoded: 'border-flow-block/55 bg-flow-block/10 text-flow-block',
  format: 'border-flow-input/55 bg-flow-input/10 text-flow-input',
  role: 'border-accent/55 bg-accent/10 text-accent',
  mux: 'border-flow-output/55 bg-flow-output/10 text-flow-output',
  root: 'border-state-alarm bg-state-alarm/10 text-state-alarm',
  affected: 'border-flow-affected/60 bg-flow-affected/10 text-flow-affected',
  standby: 'border-dashed border-fg-2 text-fg-2',
  unknown: 'border-dashed border-fg-2 bg-canvas text-fg-2',
  info: 'border-accent/55 bg-accent/10 text-accent',
  warning: 'border-state-warning bg-state-warning/10 text-fg',
  alarm: 'border-state-alarm bg-state-alarm/10 text-state-alarm',
  loopback: 'border-accent bg-canvas text-accent',
}

/** A small tag on a block. An inferred one, or one that says the path does not store an answer, has a dashed outline and says so to assistive technology. */
export function Pill({ pill }: { pill: FlowPill }) {
  return (
    <span
      data-pill={pill.id}
      data-inferred={pill.inferred || undefined}
      title={pill.title}
      className={cn(
        'inline-flex h-5 items-center gap-1 rounded-chip border px-1.5 text-label font-semibold whitespace-nowrap',
        pill.wide === true ? 'max-w-full min-w-0' : 'shrink-0',
        TONE[pill.tone],
        (pill.inferred || pill.unknown === true) && 'border-dashed',
      )}
    >
      {pill.origin === 'descrambled' && <LockOpen className="size-3" aria-hidden="true" />}
      {pill.wide === true ? <span className="truncate">{pill.text}</span> : pill.text}
      {pill.inferred && <span className="sr-only"> (inferred)</span>}
      {pill.unknown === true && <span className="sr-only"> (the path does not store which input feeds which output)</span>}
    </span>
  )
}

/** Who owns a block of the path of a merged service: one chip for one service, a count for several. */
export function OwnerChips({ owners }: { owners: readonly SharedOwner[] }) {
  if (owners.length === 0) return null
  const text = (o: SharedOwner) => `${o.name} (${o.functions})`
  if (owners.length === 1) {
    const o = owners[0] as SharedOwner
    return (
      <span
        data-owner={o.id}
        title={`Service: ${text(o)}`}
        className="inline-flex h-5 max-w-full min-w-0 items-center rounded-chip border border-line px-1.5 text-label font-semibold text-fg-2"
      >
        <span className="truncate">{text(o)}</span>
      </span>
    )
  }
  return (
    <span
      data-owners={owners.map((o) => o.id).join(' ')}
      title={`Services: ${owners.map(text).join(', ')}`}
      className="inline-flex h-5 shrink-0 items-center rounded-chip border border-line px-1.5 text-label font-semibold text-fg-2"
    >
      {owners.length} services
      <span className="sr-only">: {owners.map(text).join(', ')}</span>
    </span>
  )
}

const KIND_VAR = { input: '--flow-input', block: '--flow-block', output: '--flow-output', fold: '--flow-output' } as const

/** Behind the text of a block downstream of a failure: the same hatching as the table's affected rows. */
const HATCH =
  'repeating-linear-gradient(135deg, transparent 0 6px, color-mix(in srgb, var(--flow-affected) 12%, transparent) 6px 12px)'

export interface NodeViewProps {
  hop: FlowHop
  node: FlowNode
  box: Box
  selected: boolean
  dim: boolean
  /** Zoomed far out: the Make active button is only on the card while a switch is going on. */
  compact: boolean
  onSelect: (row: RowModel) => void
  onToggleFold: (key: string) => void
  onLight: (id: string | undefined, via: 'hover' | 'focus') => void
}

/** One block of the flow: icon, name, key parameter, health in words, and tags. Click or Enter selects; double-click opens the vDCM. */
export function NodeView({ hop, node, box, selected, dim, compact, onSelect, onToggleFold, onLight }: NodeViewProps) {
  const navigate = useNavigate()
  const row = node.row
  const rs = useRowSwitch(row?.vdcmId ?? '', row?.kind === 'input' ? row.id : '')
  const wrapped = rs !== undefined && (!compact || rs.flow !== undefined)
  const Icon = FLOW_ICONS[node.icon]
  const fold = node.fold
  const label = fold ? `${String(fold.count)} outputs, worst ${node.health}. Show them` : nodeSentence(hop, node)
  const hatched = node.affected !== undefined
  return (
    <div
      data-selected={selected || undefined}
      className="group/row absolute z-[2]"
      style={{ left: box.x, top: box.y, width: box.w, height: box.h }}
    >
      <button
        type="button"
        data-flow-node
        data-hop-key={hop.key}
        data-row-id={node.id}
        data-row-kind={row ? row.kind : 'collapsed'}
        data-health={node.health}
        data-standby={node.standby || undefined}
        data-backup={node.backups.length > 0 ? node.backups.map((b) => b.serviceId).join(' ') : undefined}
        data-affected={node.affected?.basis}
        data-dim={dim || undefined}
        aria-pressed={fold ? undefined : selected}
        aria-expanded={fold ? false : undefined}
        aria-label={label}
        title={nodeTooltip(node)}
        onClick={() => {
          if (fold) onToggleFold(fold.key)
          else if (row) onSelect(row)
        }}
        onDoubleClick={() => {
          if (row) void navigate({ to: '/devices/$id', params: { id: row.vdcmId } })
        }}
        onMouseEnter={() => { onLight(node.id, 'hover') }}
        onMouseLeave={() => { onLight(undefined, 'hover') }}
        onFocus={() => { onLight(node.id, 'focus') }}
        onBlur={() => { onLight(undefined, 'focus') }}
        style={{ '--c': `var(${KIND_VAR[node.kind]})`, ...(hatched && { backgroundImage: HATCH }) } as CSSProperties}
        className={cn(
          'nodrag nopan flex h-full w-full flex-col justify-between gap-1 rounded-card border bg-surface px-2.5 py-2 text-left text-data shadow-raised transition-opacity',
          'hover:border-accent',
          node.health === 'ALARM' ? 'border-2 border-state-alarm' : node.health === 'WARNING' ? 'border-state-warning' : 'border-line',
          (node.standby || hatched) && 'border-dashed',
          node.standby && 'opacity-80',
          hatched && node.health !== 'ALARM' && 'border-flow-affected/70',
          selected && 'ring-2 ring-accent ring-offset-0',
          dim && 'opacity-20',
        )}
      >
        <span className="flex min-w-0 items-center gap-2.5">
          <span
            aria-hidden="true"
            className="grid size-8 shrink-0 place-items-center rounded-card border border-[color-mix(in_srgb,var(--c)_35%,transparent)] bg-[color-mix(in_srgb,var(--c)_14%,transparent)] text-[var(--c)]"
          >
            {fold ? <ChevronRight className="size-4" aria-hidden="true" /> : <Icon className="size-4" aria-hidden="true" />}
          </span>
          <span className="flex min-w-0 flex-col">
            <span className="num truncate font-semibold">{node.title}</span>
            {node.net ? (
              // The endpoint is cut in the middle to the room the text has (a 12 px mono character is 7.2 px; the icon and the paddings take the rest) and keeps its
              // port; the bit rate after it is what the edge cuts.
              <span className="num flex min-w-0 text-fg-2">
                <span data-net className="shrink-0">{compactNet(node.net.endpoint, Math.max(8, Math.floor((box.w - 62) / 7.2)))}</span>
                {node.net.rest && <span className="min-w-0 truncate">&nbsp;· {node.net.rest}</span>}
              </span>
            ) : (
              node.param !== '' && <span className="num truncate text-fg-2">{node.param}</span>
            )}
          </span>
        </span>
        <span className="flex max-h-[46px] flex-wrap items-center gap-1 overflow-hidden">
          <StateBadge state={node.health} />
          {node.pills.map((p) => (
            <Pill key={p.id} pill={p} />
          ))}
          <OwnerChips owners={node.owners} />
          <BackupChips backups={node.backups} />
        </span>
      </button>
      {wrapped && row && <SwitchButton rs={rs} variant="inline" vdcmId={row.vdcmId} entityId={row.id} selected={selected} placement="node" />}
    </div>
  )
}

/** A mark on a wire: the lock of a scrambled or clear stream (inferred), or the cross of a broken one. */
export function WireMark({ hop, edge, x, y, dim }: { hop: FlowHop; edge: FlowEdge; x: number; y: number; dim: boolean }) {
  const broken = edge.state === 'broken'
  if (!broken && edge.lock === undefined) return null
  const label = broken ? 'Broken: no signal leaves this block' : edge.lock === 'scrambled' ? 'Expected scrambled stream (inferred)' : 'Clear stream (inferred)'
  const Glyph = broken ? X : edge.lock === 'scrambled' ? Lock : LockOpen
  return (
    <span
      role="img"
      aria-label={label}
      title={`${label}. ${edgeSentence(hop, edge)}`}
      data-edge={edge.id}
      data-mark={broken ? 'broken' : edge.lock}
      data-dim={dim || undefined}
      className={cn(
        'absolute z-[1] grid size-[22px] -translate-x-1/2 -translate-y-1/2 place-items-center rounded-full border-[1.5px] shadow-[0_0_0_3px_var(--bg-canvas)] transition-opacity',
        broken
          ? 'border-state-alarm bg-state-alarm text-on-state'
          : cn('bg-canvas', edge.lock === 'scrambled' ? 'border-flow-lock text-flow-lock' : 'border-flow-clear text-flow-clear'),
        dim && 'opacity-20',
      )}
      style={{ left: x, top: y }}
    >
      <Glyph className="size-3" aria-hidden="true" strokeWidth={2.4} />
    </span>
  )
}
