import { TriangleAlert } from 'lucide-react'
import { cn } from '@/lib/cn'
import {
  KIND_WORD,
  chainProblem,
  isCompactSelector,
  isLive,
  laneTitle,
  laneWord,
  leaves,
  type LegKind,
  type Scene,
  type SceneLane,
  type SceneLeaf,
} from '../redundancyScene'
import { buildLanes, WhyLink } from './lanes'
import type { RedGeometry } from './geometry'
import { Chip, CompactNode, HealthDot, NumberDisc, StateTag, WireDefs, roleChipClass, type BodyCtx } from './parts'
import { RedundancyStrip } from './RedundancyStrip'

/*
 * "Signal lanes" (docs/DESIGN_REDUNDANCY_VIEW.md section 3, design C, chosen 2026-11-12). One horizontal lane for each signal source across the devices. A rail
 * at the left says what each lane is: a role chip with its state (MAIN · ON AIR, BACKUP · STANDBY), the programme it carries, which block
 * of its chain is not OK, and which selectors it feeds (the numbers). The lane that is on air is the tinted row: when the service goes on
 * its backup the tint moves down a row and the thick wire follows. Devices are columns, not boxes: the sender column holds the chain behind
 * each backup (and the device that feeds the main), then a dashed divider, then this device. The selector is a numbered bar with the
 * mode and the state. A lane is on air only when every selector on its route to the output carries it (redundancyScene.ts, the on-air rule):
 * a lane whose own selectors carry it while the output selector carries another lane is NOT ON AIR (a thin neutral wire, no tint).
 */

const bandOf = (kind: LegKind) => {
  if (isLive(kind)) return 'border-accent/60 bg-accent/10'
  if (kind === 'running') return 'border-line bg-surface/60'
  if (kind === 'lost' || kind === 'degraded') return 'border-dashed border-state-warning/70 bg-surface/60'
  return 'border-dashed border-line bg-surface/60'
}

export function RedundancyLanes({ scene, geo, ctx }: { scene: Scene; geo: RedGeometry; ctx: BodyCtx }) {
  const { L, o } = geo
  const rows = L.rowY.length
  // the same-name case has one bar with no number: the rail has nothing to point at
  const compact = scene.all.length === 1 && isCompactSelector(scene, scene.all[0] as NonNullable<Scene['input']>)
  const all: SceneLeaf[] = [...(scene.input ? leaves(scene.input) : []), ...(scene.out ? leaves(scene.out) : [])]
  const rowLeaf = new Map(all.map((x) => [x.lane.row, x]))
  const hasSender = L.sender !== undefined
  const senderNames = [...new Set(all.flatMap((x) => (x.lane.sender ? [x.lane.sender.chain?.[0]?.device ?? x.lane.sender.device] : [])))]
  const senderTitle = scene.up?.hop.vdcmName ?? (senderNames.length > 0 ? senderNames.join(' · ') : 'Senders')

  const drawn = buildLanes({
    scene,
    L,
    o,
    ctx,
    renderLeg: (lane, x, y, kind) => <LegCell key={lane.leg.pos} ctx={ctx} lane={lane} x={x} y={y} kind={kind} o={o} />,
  })

  // the bands and the rail of each row
  const bands = Array.from({ length: rows }, (_, r) => {
    const sb = scene.bands.find((b) => r >= b.row && r < b.row + b.subRows)
    if (sb) {
      const first = r === sb.row
      const place = L.bands[scene.bands.indexOf(sb)]
      const kind = sb.kind
      const to = (place?.right ?? L.width) - 30
      return (
        <div key={r} data-lane-row={r} data-lane-kind={kind} data-band={sb.id} className="contents">
          <div style={{ left: 0, top: Y(L, r) - o.row / 2 + 2, width: to, height: o.row - 4 }} className="absolute rounded-l-card border-y border-l border-dashed border-line bg-surface/60" />
          {first && (
            <div
              role="group"
              aria-label={`Another lane of this device: ${sb.label}`}
              style={{ left: 10, top: Y(L, r) - o.row / 2 + 6, width: o.rail - 14, height: o.row - 12 }}
              className="absolute z-[1] flex flex-col justify-center gap-0.5 text-data"
            >
              <Chip className="border-dashed border-fg-2 text-fg-2">OWN PATH · {KIND_WORD[kind]}</Chip>
              <span className="line-clamp-2 text-[11px] leading-[14px] font-semibold" title={sb.label}>
                {sb.label}
              </span>
              <span className="text-[10px] leading-3 text-fg-2">no selector</span>
              {sb.groups.map((g) => (
                <StateTag key={g.id} g={g} />
              ))}
            </div>
          )}
        </div>
      )
    }
    const lf = rowLeaf.get(r)
    const kind: LegKind = lf ? lf.lane.kind : (scene.out?.lanes.find((l) => l.processed)?.kind ?? 'live')
    const live = isLive(kind)
    const to = (L.rowEnd[r] ?? L.width) + 10
    const lane = lf?.lane
    const nos = r === 0 ? [...new Set([...(lf?.groups ?? []).map((g) => g.no), ...(scene.out ? [scene.out.no] : [])])].sort((a, b) => a - b) : (lf?.groups ?? []).map((g) => g.no).sort((a, b) => a - b)
    const alt = lf?.via.find((v) => v.lane.leg.role === 'alternate' || v.lane.leg.role === 'backup')
    const name = r === 0 ? (scene.blocks[0]?.param || lane?.title || '') : (alt?.name ?? lane?.sender?.programme ?? lane?.leg.programme ?? lane?.title ?? '')
    const roleText = lane ? (alt ? (lane.leg.role === 'main' ? alt.lane.leg.roleLabel : `${alt.lane.leg.roleLabel} ${lane.leg.roleLabel}`) : lane.leg.role === 'virtual' ? 'VIRTUAL' : lane.leg.roleLabel) : ''
    const bad = lane ? chainProblem(lane.sender?.chain) : undefined
    const dim = ctx.lit !== undefined && !(lane?.node && ctx.lit.nodes.has(lane.node.id)) && r !== 0
    return (
      <div key={r} data-lane-row={r} data-lane-kind={kind} data-lane-live={live || undefined} className={cn('contents', dim && 'opacity-60')}>
        <div
          style={{ left: 0, top: Y(L, r) - o.row / 2 + 2, width: to, height: o.row - 4 }}
          className={cn('absolute rounded-l-card border-y border-l', bandOf(kind))}
        />
        {live && <div style={{ left: 0, top: Y(L, r) - o.row / 2 + 2, height: o.row - 4 }} className="absolute w-1 rounded-l-card bg-accent" />}
        <div
          role="group"
          aria-label={lane ? `Lane ${roleText.toLowerCase()}, ${laneWord({ leg: lane.leg, kind }).toLowerCase()}, ${name}${bad ? `, ${bad.label} ${bad.health}` : ''}${compact ? '' : `, feeds selector ${nos.join(' and ')}`}` : `Lane ${name}`}
          style={{ left: 10, top: Y(L, r) - o.row / 2 + 6, width: o.rail - 14, height: o.row - 12 }}
          className={cn('absolute z-[1] flex flex-col justify-center gap-0.5 rounded-card text-data', lane?.cross && 'bg-surface px-1')}
        >
          {lane && (
            <span className="flex items-center gap-1">
              <Chip wrap className={roleChipClass(kind)} title={laneTitle({ leg: lane.leg, kind })}>
                {roleText.replace('ALTERNATE', 'ALT')} · {laneWord({ leg: lane.leg, kind })}
              </Chip>
            </span>
          )}
          <span className="truncate text-[11.5px] leading-4 font-semibold" title={name}>
            {name}
          </span>
          {bad && (
            <span data-lane-issue className="flex items-center gap-1 text-[10px] leading-3 font-semibold" title={`${bad.label} ${bad.sub} is ${bad.health}`}>
              <TriangleAlert className="size-3 shrink-0 text-state-warning" aria-hidden="true" />
              <span className="truncate">
                {bad.label} {bad.health}
              </span>
            </span>
          )}
          <span className="flex items-center gap-1 text-[10px] leading-3 text-fg-2">
            {!compact && 'feeds'}
            {!compact && nos.map((n) => <NumberDisc key={n} n={n} size="size-3.5" className="!text-[9px]" />)}
            {lane && <WhyLink lane={lane} />}
          </span>
        </div>
      </div>
    )
  })

  const devTitle = scene.hop.vdcmName
  const uidDefs = ctx.uid
  return (
    <div className="absolute inset-0">
      {geo.stripH > 0 && (
        <div className="absolute top-0 left-0" style={{ width: geo.w }}>
          <RedundancyStrip scene={scene} />
        </div>
      )}
      <div className="absolute left-0 overflow-visible rounded-card border-2 border-fg-2" style={{ top: geo.oy, width: L.width, height: L.height }}>
        <div className="absolute inset-0 overflow-visible">
          {bands}
          {/* the headers of the columns and the divider between the senders and this device */}
          <div style={{ left: 0, top: 0, width: o.rail, height: o.head }} className="absolute flex items-center border-b border-line px-3">
            <span className="section-label">Signal lanes</span>
          </div>
          {hasSender && (
            <>
              <div style={{ left: o.rail, top: 0, width: L.deviceX - o.rail, height: o.head }} className="absolute flex items-center gap-1.5 border-b border-line px-3">
                <span className="min-w-0 truncate font-semibold text-accent">{senderTitle}</span>
                {scene.up && (
                  <span className="ml-auto">
                    <HealthDot health={scene.up.hop.health} />
                  </span>
                )}
              </div>
              <div style={{ left: L.deviceX, top: 0, height: L.height }} className="absolute border-l-2 border-dashed border-fg-2" />
            </>
          )}
          <div style={{ left: L.deviceX + (hasSender ? 1 : 0), top: 0, width: L.width - L.deviceX - 1, height: o.head }} className="absolute flex items-center gap-1.5 border-b border-line px-3">
            <span className="min-w-0 truncate font-semibold text-accent">{devTitle}</span>
            <span className="ml-auto">
              <HealthDot health={scene.hop.health} />
            </span>
          </div>
          {drawn.dom}
          <svg width={L.width} height={L.height} className="pointer-events-none absolute top-0 left-0 z-[2] overflow-visible" aria-hidden="true" data-lanes-wires>
            <WireDefs uid={uidDefs} />
            {drawn.svg}
          </svg>
        </div>
      </div>
    </div>
  )
}

const Y = (L: { rowY: number[] }, r: number): number => L.rowY[r] ?? 0

/** The cell of a leg in design C: the input block with the outline of its kind; the rail has the role and the state. */
function LegCell({ ctx, lane, x, y, kind, o }: { ctx: BodyCtx; lane: SceneLane; x: number; y: number; kind: LegKind; o: { legW: number; tileH: number } }) {
  const box = { x, y: y - o.tileH / 2, w: o.legW, h: o.tileH }
  const outline =
    kind === 'live' ? 'border-2 border-accent'
    : kind === 'running' ? 'border-[1.5px] border-fg-2'
    : kind === 'lostlive' ? 'border-2 border-state-alarm'
    : kind === 'lost' || kind === 'degraded' ? 'border-[1.5px] border-dashed border-state-warning'
    : kind === 'off' || kind === 'virtual' ? 'border border-dotted border-fg-2 !bg-canvas opacity-75'
    : 'border-[1.5px] border-dashed border-fg-2'
  const warnHealth = kind === 'lost' || kind === 'degraded' || kind === 'lostlive' ? 'WARNING' : undefined
  const fallback = lane.leg.fallback ? <Chip className="border-state-warning text-fg">FALLBACK</Chip> : undefined
  if (lane.node) {
    return <CompactNode ctx={ctx} node={lane.node} box={box} className={outline} extra={fallback} {...(warnHealth && { health: warnHealth })} />
  }
  // a leg that is not an input of this device (a virtual alternate, a sender of the output group): a cell that is not a block of the path
  return (
    <div
      role="group"
      data-leg={lane.leg.pos}
      aria-label={lane.leg.sentence}
      title={lane.leg.sentence}
      style={{ left: box.x, top: box.y, width: box.w, height: box.h }}
      className={cn('absolute z-[2] flex flex-col justify-center rounded-card bg-surface px-2 text-data', outline)}
    >
      <span className={cn('num truncate !text-[10.5px] font-semibold', lane.leg.virtual && 'font-normal italic text-fg-2')}>{lane.title}</span>
      <span className="flex items-center gap-1 text-[10.5px] leading-3 text-fg-2">
        <span className="flex-1 truncate">{lane.leg.virtual ? 'no input' : lane.sub}</span>
        {fallback}
      </span>
    </div>
  )
}
