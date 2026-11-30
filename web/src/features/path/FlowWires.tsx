import { X } from 'lucide-react'
import { useId } from 'react'
import { HealthIcon } from '@/components/icons'
import { HEALTH_META } from '@/domain/health'
import { cn } from '@/lib/cn'
import { CARDS, type PathLayout } from './flowLayout'
import type { FlowWire, Trace } from './flowModel'

/*
 * The links between devices in the flow view (docs/UI_DESIGN.md §4.3, "Flow view"): one curve per stored link, from the
 * output block of the upstream card to the input block of the downstream card, and a pill on it. The curves are
 * decoration (`aria-hidden`, they are drawn under the blocks); the pill is the real control, a button named
 * "SRT link from Source output 233.32.1.8:50000 to MUX 01 input A, OK".
 */

export type Light = (id: string | undefined, via: 'hover' | 'focus') => void

/** Arrow heads, one per colour, for the wires of an SVG layer. */
export function WireMarkers({ uid }: { uid: string }) {
  const fill: Record<string, string> = {
    ok: 'var(--flow-wire)',
    trace: 'var(--accent)',
    broken: 'var(--state-alarm)',
    dead: 'var(--flow-affected)',
    warn: 'var(--state-warning)',
  }
  return (
    <defs>
      {Object.entries(fill).map(([name, color]) => (
        <marker key={name} id={`${uid}-${name}`} viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto">
          <path d="M0 1l9 4-9 4z" style={{ fill: color }} />
        </marker>
      ))}
    </defs>
  )
}

/** The look of a link: colour by state and health, dashes by standby, broken and ambiguous. */
export function wireLook(w: FlowWire, traced: boolean) {
  const { state, edge } = w
  const warn = state === 'ok' && edge.health === 'WARNING'
  // A link of a backup service on standby is dashed, and keeps the colour of its health: a problem in the chain stays visible.
  const kept = state === 'standby' && w.backup !== undefined && (edge.health === 'ALARM' || edge.health === 'WARNING') ? edge.health : undefined
  const stroke =
    state === 'broken' ? 'var(--state-alarm)' : state === 'dead' ? 'var(--flow-affected)' : warn || kept === 'WARNING' ? 'var(--state-warning)' : kept === 'ALARM' ? 'var(--state-alarm)' : traced ? 'var(--accent)' : 'var(--flow-wire)'
  const marker = state === 'broken' ? 'broken' : state === 'dead' ? 'dead' : warn || kept === 'WARNING' ? 'warn' : kept === 'ALARM' ? 'broken' : traced ? 'trace' : 'ok'
  const dash = state === 'standby' ? '5 6' : state === 'broken' ? '3 5' : state === 'dead' ? '2 6' : edge.ambiguous ? '1 6' : undefined
  return { stroke, marker, dash, opacity: state === 'standby' || state === 'dead' ? 0.7 : 1 }
}

interface CrossWiresProps {
  layout: PathLayout
  wires: readonly FlowWire[]
  lit: Trace | undefined
  selectedLinkId: string | undefined
  onSelectLink: (id: string) => void
  onLight: Light
}

/** The curves between cards, over the cards and under their blocks. */
export function CrossWires({ layout, wires, lit, selectedLinkId, onSelectLink, onLight }: CrossWiresProps) {
  const uid = `${useId().replaceAll(':', '')}x`
  const byId = new Map(wires.map((w) => [w.id, w]))
  return (
    <svg width={layout.width} height={layout.height} aria-hidden="true" data-cross-wires className="pointer-events-none absolute top-0 left-0 z-[1] overflow-visible">
      <WireMarkers uid={uid} />
      {layout.wires.map((rw) => {
        const w = byId.get(rw.id)
        if (!w) return null
        const traced = lit?.edges.has(w.id) === true
        const dim = lit !== undefined && !traced
        const look = wireLook(w, traced)
        return (
          <g
            key={w.id}
            data-edge={w.id}
            data-link={w.linkId}
            data-state={w.state}
            data-ambiguous={w.edge.ambiguous || undefined}
            data-selected={selectedLinkId === w.id || undefined}
            data-lit={traced || undefined}
            data-dim={dim || undefined}
            className={cn('transition-opacity', dim && 'opacity-20')}
          >
            <path d={rw.d} fill="none" strokeWidth={7} strokeLinejoin="round" style={{ stroke: 'var(--bg-canvas)' }} />
            <path
              d={rw.d}
              fill="none"
              strokeLinecap="round"
              strokeLinejoin="round"
              strokeWidth={traced || selectedLinkId === w.id ? 3 : 2.2}
              markerEnd={`url(#${uid}-${look.marker})`}
              {...(look.dash && { strokeDasharray: look.dash })}
              style={{ stroke: look.stroke, opacity: look.opacity }}
            />
            {w.state === 'ok' && (
              <path
                d={rw.d}
                data-pulse
                fill="none"
                strokeLinecap="round"
                strokeWidth={2.4}
                strokeDasharray="0.1 12"
                className="animate-[flow-dash_1.1s_linear_infinite] motion-reduce:animate-none"
                style={{ stroke: 'var(--flow-pulse)' }}
              />
            )}
            {/* A wide invisible stroke to point at and click: the keyboard has the pill. */}
            <path
              d={rw.d}
              data-hit
              fill="none"
              strokeWidth={14}
              style={{ stroke: 'transparent', pointerEvents: 'stroke', cursor: 'pointer' }}
              onMouseEnter={() => { onLight(w.id, 'hover') }}
              onMouseLeave={() => { onLight(undefined, 'hover') }}
              onClick={() => { onSelectLink(w.id) }}
            />
          </g>
        )
      })}
    </svg>
  )
}

interface WirePillProps {
  wire: FlowWire
  x: number
  y: number
  width: number
  lit: boolean
  dim: boolean
  selected: boolean
  onSelect: (id: string) => void
  onLight: Light
}

/** The pill on a link: health shape, protocol, port, bit rate. A standby one is dashed, an ambiguous one dotted. */
export function WirePill({ wire, x, y, width, lit, dim, selected, onSelect, onLight }: WirePillProps) {
  const { edge } = wire
  const meta = HEALTH_META[edge.health]
  const broken = wire.state === 'broken'
  return (
    <button
      type="button"
      data-wire={wire.id}
      data-edge={wire.id}
      data-link={wire.linkId}
      data-active={edge.active}
      data-state={wire.state}
      data-ambiguous={edge.ambiguous || undefined}
      data-lit={lit || undefined}
      data-dim={dim || undefined}
      aria-label={wire.label}
      aria-pressed={selected}
      title={wire.label}
      onClick={() => { onSelect(wire.id) }}
      onMouseEnter={() => { onLight(wire.id, 'hover') }}
      onMouseLeave={() => { onLight(undefined, 'hover') }}
      onFocus={() => { onLight(wire.id, 'focus') }}
      onBlur={() => { onLight(undefined, 'focus') }}
      style={{ left: x - width / 2, top: y - CARDS.pillH / 2, width, height: CARDS.pillH }}
      className={cn(
        'nodrag nopan absolute z-[3] inline-flex items-center gap-1 rounded-chip border bg-surface px-1.5 text-data font-semibold whitespace-nowrap transition-opacity',
        edge.health === 'OK' ? 'tone-ok border-line' : cn('chip-tone', meta.tone),
        edge.active ? 'text-fg' : 'border-dashed border-fg-2 text-fg-2',
        edge.ambiguous && 'border-dotted',
        broken && 'border-state-alarm',
        selected && 'ring-2 ring-accent',
        lit && !selected && 'ring-1 ring-accent',
        dim && 'opacity-20',
      )}
    >
      <HealthIcon name={meta.icon} className="tone-fg size-3.5 shrink-0" />
      <span className="num min-w-0 truncate">{wire.text}</span>
      {broken && <X className="size-3 shrink-0 text-state-alarm" aria-hidden="true" strokeWidth={3} />}
    </button>
  )
}
