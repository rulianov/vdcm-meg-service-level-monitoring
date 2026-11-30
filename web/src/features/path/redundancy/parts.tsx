import { useNavigate } from '@tanstack/react-router'
import { Info } from 'lucide-react'
import type { CSSProperties, ReactNode } from 'react'
import { SwitchButton, useRowSwitch } from '@/features/actions/PathSwitch'
import { ownerNoun } from '@/features/actions/switchModel'
import { PidButton } from '@/features/pids/PidButton'
import { pidSide } from '@/api/pids'
import { HealthIcon } from '@/components/icons'
import type { HealthIconName } from '@/domain/health'
import { compactNet } from '@/domain/netEndpoint'
import { cn } from '@/lib/cn'
import type { Light } from '../FlowWires'
import { nodeSentence, nodeTooltip, type FlowHop, type FlowNode, type Trace } from '../flowModel'
import type { RowModel } from '../model'
import { chainSlots, isHealthy, toneOfHealth, type ChainNode, type LegKind } from '../redundancyScene'
import type { GroupTone, GroupView } from '../groups'

/*
 * The pieces the three redundancy designs share (docs/DESIGN_REDUNDANCY_VIEW.md section 2, the visual grammar): the product's tones and
 * tags, the look of a leg's wire and tile by kind (word, shape and line style, never colour alone), compact blocks that are real buttons
 * like the blocks of the classic card, and the cells of a sender chain. No design logic is in here.
 */

/** What the three bodies need to be live: the pick, the highlight and the hop the blocks belong to. */
export interface BodyCtx {
  hop: FlowHop
  selectedId: string | undefined
  selectedLinkId: string | undefined
  lit: Trace | undefined
  onSelect: (row: RowModel) => void
  onSelectLink: (id: string) => void
  onLight: Light
  /** The marker ids of the SVG layer of this body are unique to it. */
  uid: string
  /** Zoomed far out (below `COMPACT_ZOOM`): the Make active button is only on a tile while a switch is going on, as in the classic card. */
  compact: boolean
}

/** A node is dimmed while something else is lit and it is not part of the lit path. */
export const dimmed = (ctx: BodyCtx, id: string | undefined): boolean => ctx.lit !== undefined && (id === undefined || !ctx.lit.nodes.has(id))

export const TONE_CLASS: Record<GroupTone, string> = {
  ok: 'tone-ok chip-tone',
  warning: 'tone-warning chip-tone',
  alarm: 'tone-alarm chip-tone',
  neutral: 'tone-unknown chip-tone border-dashed',
  info: 'border border-accent/55 bg-accent/10 text-fg',
}

const TONE_ICON: Record<Exclude<GroupTone, 'info'>, HealthIconName> = { ok: 'circle-check', warning: 'triangle-alert', alarm: 'octagon-x', neutral: 'circle-help' }

export function ToneIcon({ tone, size = 'size-3.5' }: { tone: GroupTone; size?: string }) {
  if (tone === 'info') return <Info className={cn(size, 'shrink-0 text-accent')} aria-hidden="true" data-icon="info" />
  return <HealthIcon name={TONE_ICON[tone]} className={cn('tone-fg shrink-0', size)} />
}

/** The state of a group in words and a shape, wrapping allowed (the classic badge never wraps). `stack` is the narrow form over a selector bar. */
export function StateTag({ g, className, stack }: { g: Pick<GroupView, 'stateText' | 'stateTone' | 'stateTitle' | 'stateKind'>; className?: string; stack?: boolean }) {
  return (
    <span
      data-group-state={g.stateKind}
      data-tone={g.stateTone}
      title={g.stateTitle}
      className={cn('inline-flex gap-1 rounded-chip px-1.5 py-px text-[10.5px] leading-[13px] font-semibold', stack ? 'max-w-[84px] flex-col items-center !px-1' : 'items-start', TONE_CLASS[g.stateTone], className)}
    >
      <span className="mt-px">
        <ToneIcon tone={g.stateTone} size="size-3" />
      </span>
      <span>{g.stateText}</span>
    </span>
  )
}

/** The health of a block, as the shape the product uses everywhere (a word for assistive technology). */
export function HealthDot({ health, label }: { health: string; label?: string }) {
  const tone = toneOfHealth(health.toUpperCase())
  return (
    <span title={label ?? health} className="shrink-0">
      <ToneIcon tone={tone} size="size-4" />
      <span className="sr-only">{health}</span>
    </span>
  )
}

/** A small outlined chip; `wrap` lets a long text (a nested lane's role and state) go on a second line instead of running out of its place. */
export function Chip({ children, className, title, wrap }: { children: ReactNode; className?: string; title?: string; wrap?: boolean }) {
  return (
    <span
      title={title}
      className={cn('inline-flex items-center rounded-chip border px-1.5 text-[10.5px] font-semibold', wrap ? 'h-auto max-w-full min-h-[18px] py-0.5 leading-[12px]' : 'h-[18px] shrink-0 leading-none whitespace-nowrap', className)}
    >
      {children}
    </span>
  )
}

/** The number of a selector: the same disc on the bar, in the strip and in the rail's "feeds". */
export function NumberDisc({ n, size = 'size-4', className }: { n: number; size?: string; className?: string }) {
  return (
    <span data-selector-no={n} className={cn('grid shrink-0 place-items-center rounded-full bg-fg-2 text-[10px] leading-none font-bold text-canvas', size, className)}>
      {n}
    </span>
  )
}

export function roleChipClass(k: LegKind): string {
  switch (k) {
    case 'live': return 'border-accent bg-accent text-on-state'
    case 'running': return 'border-fg-2 text-fg'
    case 'lostlive': return 'border-state-alarm bg-state-alarm text-on-state'
    case 'lost':
    case 'degraded': return 'border-state-warning text-fg'
    default: return 'border-dashed border-fg-2 text-fg-2'
  }
}

/** What a wire looks like by the kind of leg it carries: line width, dash and colour all differ, never the colour alone. */
const WIRE: Record<LegKind, { stroke: string; w: number; dash?: string; op: number }> = {
  live: { stroke: 'var(--accent)', w: 3.2, op: 1 },
  // carried by its own selectors, not on air: solid like a signal that exists, thin and neutral like one that does not go out
  running: { stroke: 'var(--text-secondary)', w: 2.2, op: 1 },
  standby: { stroke: 'var(--text-secondary)', w: 1.8, dash: '6 5', op: 0.85 },
  idle: { stroke: 'var(--text-secondary)', w: 1.6, dash: '1.5 5', op: 0.8 },
  lost: { stroke: 'var(--state-warning)', w: 2.2, dash: '4 4', op: 1 },
  degraded: { stroke: 'var(--state-warning)', w: 1.8, dash: '8 3 1.5 3', op: 1 },
  lostlive: { stroke: 'var(--state-alarm)', w: 3, dash: '4 4', op: 1 },
  off: { stroke: 'var(--text-muted)', w: 1.4, dash: '1.5 5', op: 0.7 },
  virtual: { stroke: 'var(--text-muted)', w: 1.4, dash: '1.5 5', op: 0.7 },
}

const arrowOf = (k: LegKind) => (k === 'live' ? 'live' : k === 'lostlive' ? 'alarm' : k === 'lost' || k === 'degraded' ? 'warn' : 'dim')

export function Wire({ d, kind, arrow, uid, dim, halo = false, pulse = true, to }: { d: string; kind: LegKind; arrow?: boolean; uid: string; dim?: boolean; halo?: boolean; pulse?: boolean; to?: string }) {
  const s = WIRE[kind]
  return (
    <g data-wire-kind={kind} {...(to !== undefined && { 'data-wire-to': to })} className={cn('transition-opacity', dim && 'opacity-20')}>
      {halo && <path d={d} fill="none" strokeWidth={s.w + 4} style={{ stroke: 'var(--bg-canvas)' }} />}
      <path
        d={d}
        fill="none"
        strokeLinecap="round"
        strokeLinejoin="round"
        strokeWidth={s.w}
        {...(s.dash && { strokeDasharray: s.dash })}
        {...(arrow && { markerEnd: `url(#${uid}-arr-${arrowOf(kind)})` })}
        style={{ stroke: s.stroke, opacity: s.op }}
      />
      {pulse && kind === 'live' && (
        <path d={d} data-pulse fill="none" strokeLinecap="round" strokeWidth={2.4} strokeDasharray="0.1 12" className="animate-[flow-dash_1.1s_linear_infinite] motion-reduce:animate-none" style={{ stroke: 'var(--flow-pulse)' }} />
      )}
    </g>
  )
}

export function WireDefs({ uid }: { uid: string }) {
  const marker = (name: string, fill: string) => (
    <marker id={`${uid}-arr-${name}`} viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto">
      <path d="M0 1l9 4-9 4z" style={{ fill }} />
    </marker>
  )
  return (
    <defs>
      {marker('live', 'var(--accent)')}
      {marker('dim', 'var(--text-secondary)')}
      {marker('warn', 'var(--state-warning)')}
      {marker('alarm', 'var(--state-alarm)')}
    </defs>
  )
}

/** The path data of a straight horizontal wire. */
export const hline = (x1: number, x2: number, y: number): string => `M${String(x1)} ${String(y)}H${String(x2)}`

const KIND_VAR = { input: '--flow-input', block: '--flow-block', output: '--flow-output' } as const

interface Box {
  x: number
  y: number
  w: number
  h: number
}

/**
 * A block or a tile that is a node of the drawn path: a real button like the blocks of the classic card (pick with click or Enter, light the
 * path with the pointer or the focus, arrow keys through `data-flow-node`), with its content and an optional `aside` (a link such as Why?)
 * that sits over the corner of the tile and is not inside the button.
 */
function NodeShell({
  ctx,
  node,
  box,
  className,
  label,
  children,
  aside,
  badge,
  asideClass = 'right-1.5 bottom-0.5',
  switchRight,
  accent,
}: {
  ctx: BodyCtx
  node: FlowNode
  box: Box
  className?: string
  /** The accessible name, when the sentence of the block is not enough (a tile says its role and state). */
  label?: string
  children: ReactNode
  aside?: ReactNode
  /** A chip over the top edge of the tile (FALLBACK), outside the clipped body of the button. */
  badge?: ReactNode
  asideClass?: string
  /** Room for the Make active button to keep clear of an aside at the bottom right (px from the right edge of the tile). */
  switchRight?: number
  /** The colour strip at the left: the kind of the block. Off for a tile that has a role chip instead. */
  accent?: boolean
}) {
  const navigate = useNavigate()
  const row = node.row
  // "Make active": the same hook, button and popover as the input blocks of the classic card (features/actions/PathSwitch.tsx). Who gets it, on
  // which leg, whether it is offered or explains why not, is decided there (role, the list of actions of the service, the leg already carrying).
  // An input tile is the target of the actions of the groups it is a leg of. A processing block is the target of the action that makes the MAIN
  // lane of an output group active (the planner's leg of the output service whose upstream is the processing service: it has no tile of its own),
  // so the way back to the main is on the block the main lane passes, drawn all the time and named by the stage it is for.
  const isBlock = row?.kind === 'block'
  const rs = useRowSwitch(row?.vdcmId ?? '', row?.kind === 'input' || isBlock ? row.id : '')
  const first = rs?.candidates[0]
  const nouns = [...new Set((rs?.candidates ?? []).map((a) => ownerNoun(a)))].join(' and ')
  const switchLabel = isBlock && first ? `Make the main active at the ${ownerNoun(first)}: ${node.title}${node.param ? ` ${node.param}` : ''}` : undefined
  const wrapped = rs !== undefined && (!ctx.compact || rs.flow !== undefined)
  const selected = ctx.selectedId === node.id
  const kind = node.kind === 'fold' ? 'output' : node.kind
  const dim = dimmed(ctx, node.id)
  return (
    <div className="group/row absolute z-[2]" style={{ left: box.x, top: box.y, width: box.w, height: box.h }} data-selected={selected || undefined}>
      <button
        type="button"
        data-flow-node
        data-hop-key={ctx.hop.key}
        data-row-id={node.id}
        data-row-kind={row ? row.kind : 'collapsed'}
        data-health={node.health}
        data-standby={node.standby || undefined}
        data-dim={dim || undefined}
        aria-pressed={selected}
        aria-label={label ?? nodeSentence(ctx.hop, node)}
        title={nodeTooltip(node)}
        onClick={() => { if (row) ctx.onSelect(row) }}
        onDoubleClick={() => { if (row) void navigate({ to: '/devices/$id', params: { id: row.vdcmId } }) }}
        onMouseEnter={() => { ctx.onLight(node.id, 'hover') }}
        onMouseLeave={() => { ctx.onLight(undefined, 'hover') }}
        onFocus={() => { ctx.onLight(node.id, 'focus') }}
        onBlur={() => { ctx.onLight(undefined, 'focus') }}
        style={{ '--c': `var(${KIND_VAR[kind]})` } as CSSProperties}
        className={cn(
          'nodrag nopan relative flex h-full w-full flex-col overflow-hidden rounded-card border bg-surface text-left text-data shadow-raised transition-opacity hover:border-accent',
          node.health === 'ALARM' ? 'border-2 border-state-alarm' : node.health === 'WARNING' ? 'border-state-warning' : 'border-line',
          node.standby && 'opacity-80',
          selected && 'ring-2 ring-accent',
          dim && 'opacity-20',
          className,
        )}
      >
        {accent !== false && <span aria-hidden="true" className="absolute inset-y-0 left-0 w-1.5 bg-[var(--c)]" />}
        {children}
      </button>
      {badge && <span className="absolute -top-2.5 right-7 z-[3]">{badge}</span>}
      {wrapped && row && (
        <SwitchButton
          rs={rs}
          variant="inline"
          vdcmId={row.vdcmId}
          entityId={row.id}
          selected={selected}
          placement={isBlock ? 'below' : 'node'}
          {...(isBlock && { persist: true })}
          {...(switchLabel !== undefined ? { label: switchLabel } : nouns !== '' ? { suffix: `, for ${nouns}` } : {})}
          {...(switchRight !== undefined && { right: switchRight })}
        />
      )}
      {aside && <span className={cn('absolute z-[1] text-[10.5px] transition-opacity', asideClass, dim && 'opacity-20')}>{aside}</span>}
    </div>
  )
}

/** A block of the redundancy designs: compact (about 120 x 46): title, key parameter, health. */
export function CompactNode({
  ctx,
  node,
  box,
  className,
  extra,
  health,
}: {
  ctx: BodyCtx
  node: FlowNode
  box: Box
  className?: string
  /** A small chip next to the health shape (FALLBACK). */
  extra?: ReactNode
  /** The health to draw when it is not the node's own (a leg that is lost while its input is fine). */
  health?: string
}) {
  // The URLs of an ABR2TS source (a passive group, no selector): one neutral chip on the block, "4 URLs" or "URLs 2/4".
  const urls = node.pills.find((p) => p.id.startsWith('urls:'))
  // The PID list: an input or output TS or service of the device gets the icon in the top right corner (the health shape stays at the bottom right).
  const row = node.row
  const pids = row !== undefined && pidSide(row.entityKind) !== undefined
  return (
    <NodeShell
      ctx={ctx}
      node={node}
      box={box}
      className={cn('justify-center gap-0.5 py-1 pr-1.5 pl-[11px]', className)}
      {...(pids && { aside: <PidButton entityId={row.id} kind={row.entityKind} label={row.label} vdcmName={row.vdcmName} {...(row.protocol !== undefined && { protocol: row.protocol })} />, asideClass: 'top-0.5 right-0.5' })}
    >
      <span className={cn('num truncate !text-[10.5px] font-semibold', pids && 'pr-5')}>{node.title}</span>
      <span className="flex items-center gap-1">
        {node.net ? (
          // The endpoint is the part that tells and is cut in the middle to the tile's width (a 10.5 px mono character is 6.3 px; the
          // accent bar, the paddings and the health shape take the rest); what follows it (bit rate) is the part that is cut by the edge.
          <span className="num flex min-w-0 flex-1 items-center !text-[10.5px] text-fg-2">
            <span data-net className="shrink-0 text-fg">{compactNet(node.net.endpoint, Math.max(8, Math.floor((box.w - 11 - 6 - 22) / 6.3)))}</span>
            {node.net.rest && <span className="min-w-0 truncate">&nbsp;· {node.net.rest}</span>}
          </span>
        ) : (
          <span className="num min-w-0 flex-1 truncate !text-[10.5px] text-fg-2">{node.param || '\u00a0'}</span>
        )}
        {urls && <Chip title={urls.title} className="border-line font-normal text-fg-2">{urls.text}</Chip>}
        {extra}
        <HealthDot health={health ?? node.health} />
      </span>
    </NodeShell>
  )
}

/** A block of a chain that is not a node of the drawn path (the feed of a backup): same look, not a button. */
export function ChainBlock({ n, box, live, className, dimmedNow }: { n: ChainNode; box: { x: number; y: number; w: number; h: number }; live: boolean; className?: string; dimmedNow?: boolean }) {
  const kind = n.kind
  const bad = !isHealthy(n.health)
  return (
    <div
      role="group"
      data-chain-block={n.kind}
      data-health={n.health}
      aria-label={`${n.label}${n.sub ? ` ${n.sub}` : ''}, ${kind === 'block' ? 'processing block' : kind}, status ${n.health}, on ${n.device}`}
      title={`${n.label}${n.sub ? ` · ${n.sub}` : ''} · ${n.health} · ${n.device}`}
      style={{ left: box.x, top: box.y, width: box.w, height: box.h, ['--c' as string]: `var(${KIND_VAR[kind]})` }}
      className={cn(
        'absolute z-[2] flex flex-col justify-center gap-0.5 overflow-hidden rounded-card border bg-surface py-1 pr-1.5 pl-[11px] text-data transition-opacity',
        live ? 'border-2 border-accent shadow-raised' : 'border-[1.5px] border-dashed border-fg-2 opacity-90',
        bad && !live && 'border-state-warning',
        bad && n.health === 'ALARM' && 'border-state-alarm',
        dimmedNow && 'opacity-20',
        className,
      )}
    >
      <span aria-hidden="true" className="absolute inset-y-0 left-0 w-1.5 bg-[var(--c)]" />
      <span className="num truncate !text-[10.5px] font-semibold">{n.label}</span>
      <span className="flex items-center gap-1">
        <span className="num min-w-0 flex-1 truncate !text-[10.5px] text-fg-2">{n.sub || ' '}</span>
        <HealthDot health={n.health} />
      </span>
    </div>
  )
}

/** The `+n blocks` pill that stands for the blocks of a long chain left out; a hidden block that is not OK puts a warning icon on it. */
export function HiddenBlocks({ hidden, box, live, dimmedNow }: { hidden: ChainNode[]; box: { x: number; y: number; w: number; h: number }; live: boolean; dimmedNow?: boolean }) {
  const bad = hidden.find((h) => !isHealthy(h.health))
  const list = hidden.map((h) => `${h.label}${h.sub ? ` ${h.sub}` : ''}${isHealthy(h.health) ? '' : ` ${h.health}`}`).join(' → ')
  return (
    <div
      role="group"
      data-chain-hidden={hidden.length}
      aria-label={`${String(hidden.length)} more blocks: ${list}`}
      title={list}
      style={{ left: box.x, top: box.y, width: box.w, height: box.h }}
      className={cn(
        'absolute z-[2] flex items-center justify-center gap-1.5 rounded-card border bg-surface text-data font-semibold transition-opacity',
        live ? 'border-2 border-accent' : 'border-[1.5px] border-dashed border-fg-2',
        bad && 'border-state-warning',
        dimmedNow && 'opacity-20',
      )}
    >
      +{hidden.length} blocks
      {bad && <HealthDot health={bad.health} label={`${bad.label} ${bad.health}`} />}
    </div>
  )
}

/** Where the cells of a chain go in the sender column, with the elision rule (first, a pill, last; right-aligned). */
export function chainCells(chain: readonly ChainNode[], slots: number, slotX: readonly number[]): ({ x: number; node: ChainNode } | { x: number; hidden: ChainNode[] })[] {
  const shown = chainSlots(chain, slots)
  const off = slots - shown.length
  return shown.map((s, i) => ({ x: slotX[off + i] ?? 0, ...s }))
}
