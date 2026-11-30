import { ArrowRightLeft, Merge } from 'lucide-react'
import type { ReactNode } from 'react'
import { cn } from '@/lib/cn'
import { WirePill } from '../FlowWires'
import { pillWidth, type LanesLayout, type LanesOptions } from '../flowLayout'
import { WhyButton } from '../ExplainDrawer'
import {
  SHORT_LEVEL,
  activationNote,
  allLanes,
  isCompactSelector,
  isCarried,
  isLive,
  spineLane,
  modeWord,
  outKindOf,
  type LegKind,
  type Scene,
  type SceneGroup,
  type SceneLane,
} from '../redundancyScene'
import { ChainBlock, CompactNode, HiddenBlocks, NumberDisc, StateTag, Wire, chainCells, dimmed, hline, type BodyCtx } from './parts'

/*
 * The lanes of a hop drawn from the scene and a `layoutLanes` layout: the selector bars (pins on the left, a
 * bus, a blade on the live lane, numbered, with state and mode), the wires of every lane by kind, the blocks of the processing chain,
 * and the sender column (the chain behind each backup, right-aligned, and the device that feeds the main). The designs differ in what
 * is around it (device frames in A, a rail and tinted rows in C) and in the tile of a leg, which each passes in.
 *
 * Everything is placed in the coordinates of `layoutLanes`; the caller puts the result in a box at the right offset.
 */

export interface LanesDrawn {
  dom: ReactNode[]
  svg: ReactNode[]
  /** The kind of wire that enters the first block of the device (what the main lane is doing). */
}

export interface LanesProps {
  scene: Scene
  L: LanesLayout
  o: LanesOptions
  ctx: BodyCtx
  /** The tile of a leg that has one, at the given left edge and centre line. */
  renderLeg: (lane: SceneLane, x: number, y: number, kind: LegKind) => ReactNode
}

/** The side of the selector in the layout: one caption, one bar, one number. */
export function buildLanes({ scene, L, o, ctx, renderLeg }: LanesProps): LanesDrawn {
  const dom: ReactNode[] = []
  const svg: ReactNode[] = []
  let key = 0
  const k = () => String(key++)
  const uid = ctx.uid
  const Y = (r: number) => L.rowY[r] ?? 0
  const halfN = o.nodeH / 2
  const slots = L.slotX.length
  const outSel = scene.out ? (L.groups.get(scene.out.g.id)?.x ?? 0) : 0
  const outLegX = L.outLegX

  const litLane = (l: SceneLane): boolean => l.node !== undefined && ctx.lit?.nodes.has(l.node.id) === true
  const dimLane = (l: SceneLane): boolean => ctx.lit !== undefined && !litLane(l)

  // ---- the selector of a group
  const selector = (p: SceneGroup, kinds: LegKind[], fromX: (i: number) => number, dimGroup: boolean): LegKind => {
    const place = L.groups.get(p.g.id)
    if (!place) return 'standby'
    const x = place.x
    const ys = place.rows.map(Y)
    const y0 = ys[0] ?? Y(0)
    const yl = Math.max(...ys)
    const g = p.g
    const compact = isCompactSelector(scene, p)
    const top = y0 - 22
    const h = yl - y0 + 44
    const outKind = outKindOf(g, kinds)
    const merge = g.selection === 'merge'
    const border = g.tone === 'alarm' ? 'border-state-alarm' : g.tone === 'warning' ? 'border-state-warning' : g.tone === 'info' ? 'border-accent' : 'border-fg-2'
    const first = p.lanes.find((l) => l.node)
    dom.push(
      <div
        key={k()}
        role="group"
        // A focusable region with a name: the keyboard reaches the sentence of the selector and lights the lane it feeds.
        // eslint-disable-next-line jsx-a11y/no-noninteractive-tabindex
        tabIndex={0}
        aria-label={g.sentence}
        data-selector={g.id}
        data-selector-no={p.no}
        data-group={g.id}
        data-group-level={g.level}
        data-group-tone={g.tone}
        onFocus={() => { if (first?.node) ctx.onLight(first.node.id, 'focus') }}
        onBlur={() => { ctx.onLight(undefined, 'focus') }}
        onMouseEnter={() => { if (first?.node) ctx.onLight(first.node.id, 'hover') }}
        onMouseLeave={() => { ctx.onLight(undefined, 'hover') }}
        style={{ left: x, top, width: o.barW, height: h }}
        className={cn('absolute z-[3] rounded-card border-2 bg-surface shadow-raised transition-opacity focus-visible:ring-2 focus-visible:ring-accent', border, g.tone === 'neutral' && 'border-dashed', dimGroup && 'opacity-20')}
      />,
    )
    const Glyph = merge ? Merge : ArrowRightLeft
    dom.push(<Glyph key={k()} aria-hidden="true" style={{ left: x + o.barW / 2 - 7, top: top + h - 20 }} className="pointer-events-none absolute z-[3] size-3.5 text-fg-2" />)
    const cap = (
      <>
        {!compact && (
          <span className="section-label flex items-center gap-1 !text-[10px] text-fg-2">
            <NumberDisc n={p.no} />
            {SHORT_LEVEL[g.level] ?? g.level}
          </span>
        )}
        <StateTag g={g} stack className="text-center" />
        <span className="text-[10.5px] leading-[13px] font-bold tracking-wide">{modeWord(g)}</span>
        {activationNote(g) !== '' && <span className="text-[10px] leading-3 text-fg-2">{activationNote(g)}</span>}
        {g.flags.map((f) => (
          <span key={f.id} data-group-flag={f.id} title={f.title} className="rounded-chip border border-line px-1 text-[9.5px] leading-[13px] font-semibold text-fg-2">
            {f.text}
          </span>
        ))}
      </>
    )
    const capCls = cn('pointer-events-none absolute z-[3] flex flex-col items-center gap-0.5 text-center transition-opacity', dimGroup && 'opacity-20')
    const capW = o.barW + 44
    dom.push(
      place.onSpine ? (
        <div key={k()} style={{ left: x - 22, bottom: `calc(100% - ${String(top - 4)}px)`, width: capW }} className={capCls}>
          {cap}
        </div>
      ) : (
        <div key={k()} style={{ left: x - 22, top: top + h + 4, width: capW }} className={capCls}>
          {cap}
        </div>
      ),
    )
    const bus = x + 14
    const blade = x + o.barW - 11
    ys.forEach((y, i) => {
      const kd = kinds[i] ?? 'standby'
      const live = isLive(kd)
      const carried = isCarried(kd)
      const lane = p.lanes[i]
      const dim = dimGroup || (lane !== undefined && !lane.processed && dimLane(lane) && !lane.nested)
      svg.push(<Wire key={k()} pulse={scene.animate} d={hline(fromX(i), x, y)} kind={kd} uid={uid} dim={dim} />)
      if (i > 0) {
        svg.push(
          <path
            key={k()}
            d={`M${String(x)} ${String(y)}H${String(bus)}V${String(y0)}H${String(blade)}`}
            fill="none"
            strokeWidth={live ? 3.2 : carried ? 2.2 : 1.2}
            strokeLinejoin="round"
            {...(!carried && { strokeDasharray: '3 3' })}
            className={cn('transition-opacity', dim && 'opacity-20')}
            style={{ stroke: live ? (kd === 'lostlive' ? 'var(--state-alarm)' : 'var(--accent)') : carried ? 'var(--text-secondary)' : 'var(--text-muted)', opacity: carried ? 1 : 0.7 }}
          />,
        )
      }
      svg.push(
        <circle key={k()} cx={x} cy={y} r={4.2} strokeWidth={2} data-pin={live ? 'live' : carried ? 'running' : 'standby'} className={cn('transition-opacity', dim && 'opacity-20')} style={{ fill: live ? 'var(--accent)' : carried ? 'var(--text-secondary)' : 'var(--bg-surface)', stroke: live ? (kd === 'lostlive' ? 'var(--state-alarm)' : 'var(--accent)') : 'var(--text-secondary)' }} />,
      )
    })
    svg.push(<circle key={k()} cx={blade} cy={y0} r={4.2} data-blade={outKind === 'live' ? 'live' : outKind === 'running' ? 'running' : 'idle'} className={cn('transition-opacity', dimGroup && 'opacity-20')} style={{ fill: outKind === 'live' ? 'var(--accent)' : 'var(--text-secondary)' }} />)
    svg.push(<Wire key={k()} pulse={scene.animate} d={hline(blade, x + o.barW, y0)} kind={outKind} uid={uid} dim={dimGroup} />)
    return outKind
  }

  // ---- the sender cell(s) of a lane: the chain behind a backup, or its sender (device and output); and the wire to the leg
  const sendCells = (l: SceneLane, toX: number) => {
    const s = l.sender
    if (!s || l.cross) return
    const y = Y(l.row)
    const kd = l.kind
    const live = isLive(kd)
    const dim = dimLane(l)
    if (s.chain && s.chain.length > 0) {
      const cells = chainCells(s.chain, slots, L.slotX)
      cells.forEach((c, i) => {
        const box = { x: c.x, y: y - halfN, w: o.nodeW, h: o.nodeH }
        if ('hidden' in c) dom.push(<HiddenBlocks key={k()} hidden={c.hidden} box={box} live={live} dimmedNow={dim} />)
        else dom.push(<ChainBlock key={k()} n={c.node} box={box} live={live} dimmedNow={dim} />)
        const prev = cells[i - 1]
        if (prev) svg.push(<Wire key={k()} pulse={scene.animate} d={hline(prev.x + o.nodeW, c.x, y)} kind={kd} arrow uid={uid} dim={dim} />)
      })
      svg.push(<Wire key={k()} pulse={scene.animate} d={hline((L.slotX[slots - 1] ?? 0) + o.nodeW, toX, y)} kind={kd} arrow uid={uid} dim={dim} />)
      return
    }
    // an older server: the sender only, device and output
    const sx = L.slotX[slots - 1] ?? 0
    dom.push(
      <div
        key={k()}
        role="group"
        data-sender={s.device}
        aria-label={`Sender ${s.device} ${s.output}`}
        title={`${s.device} · ${s.output}`}
        style={{ left: sx, top: y - halfN, width: o.nodeW, height: o.nodeH }}
        className={cn('absolute z-[2] flex flex-col justify-center rounded-card border bg-surface px-2 text-data transition-opacity', live ? 'border-2 border-accent' : 'border-[1.5px] border-dashed border-fg-2', dim && 'opacity-20')}
      >
        <span className="truncate text-[10.5px] leading-3 font-semibold">{s.device}</span>
        <span className="num truncate !text-[10px] text-fg-2">{s.output}</span>
      </div>,
    )
    svg.push(<Wire key={k()} pulse={scene.animate} d={hline(sx + o.nodeW, toX, y)} kind={kd} arrow uid={uid} dim={dim} />)
  }

  // ---- the groups of the input side, depth first, so that no wire crosses
  const drawIn = (p: SceneGroup, dimGroup: boolean): LegKind => {
    p.lanes.forEach((l) => {
      if (l.nested) drawIn(l.nested, false)
      else {
        dom.push(<div key={k()} className="contents">{renderLeg(l, L.legX, Y(l.row), l.kind)}</div>)
        sendCells(l, L.legX)
      }
    })
    return selector(p, p.lanes.map((l) => l.kind), (i) => {
      const l = p.lanes[i]
      const n = l?.nested
      return n ? (L.groups.get(n.g.id)?.x ?? 0) + o.barW : L.legX + o.legW
    }, dimGroup)
  }

  // what the chain after the input groups is doing: on air, or running while the output selector carries another lane
  let selKind: LegKind = scene.out?.lanes.find((l) => l.processed)?.kind ?? 'live'
  let selEnd = L.legX + o.legW
  if (scene.input) {
    selKind = drawIn(scene.input, false)
    selEnd = (L.groups.get(scene.input.g.id)?.x ?? 0) + o.barW
    // names of the lanes that hold a nested group, over their first row
    scene.input.lanes.forEach((l, i) => {
      if (l.nested && i > 0) {
        const nm = l.leg.programme ?? l.leg.label
        dom.push(
          <span key={k()} style={{ left: L.legX, top: Y(l.row) - o.tileH / 2 - 15 }} className="section-label pointer-events-none absolute !text-[10px] text-fg-2">
            {l.leg.roleLabel} lane · {nm}
          </span>,
        )
      }
    })
  } else if (scene.plainInput) {
    dom.push(<CompactNode key={k()} ctx={ctx} node={scene.plainInput} box={{ x: L.legX, y: Y(0) - halfN, w: o.legW, h: o.nodeH }} />)
  }

  // ---- the processing blocks on the spine
  const spine = Y(0)
  const spineDim = (id: string | undefined) => dimmed(ctx, id)
  scene.blocks.forEach((b, i) => {
    const x = L.blockX[i] ?? 0
    dom.push(<CompactNode key={k()} ctx={ctx} node={b} box={{ x, y: spine - halfN, w: o.nodeW, h: o.nodeH }} />)
    svg.push(<Wire key={k()} pulse={scene.animate} d={hline(i === 0 ? selEnd : (L.blockX[i - 1] ?? 0) + o.nodeW, x, spine)} kind={selKind} arrow uid={uid} to={b.id} dim={spineDim(b.id)} />)
  })
  const lastBlock = scene.blocks.length > 0 ? L.blocksEnd : selEnd
  let after = lastBlock
  if (scene.out) {
    const p = scene.out
    const kinds = p.lanes.map((l) => l.kind)
    p.lanes.forEach((l) => {
      if (l.processed) return
      dom.push(<div key={k()} className="contents">{renderLeg(l, outLegX, Y(l.row), l.kind)}</div>)
      sendCells(l, outLegX)
    })
    selKind = selector(p, kinds, (i) => (p.lanes[i]?.processed ? lastBlock : outLegX + o.legW), false)
    after = outSel + o.barW
  }
  dom.push(<CompactNode key={k()} ctx={ctx} node={scene.output} box={{ x: L.outputX, y: spine - halfN, w: o.outW, h: o.nodeH }} />)
  svg.push(<Wire key={k()} pulse={scene.animate} d={hline(after, L.outputX, spine)} kind={selKind} arrow uid={uid} to={scene.output.id} dim={spineDim(scene.output.id)} />)

  // ---- the other outputs of the lane of the groups hang off the spine after the last selector, one row each
  scene.extraOutputs.forEach((n, i) => {
    const y = Y(1 + i)
    dom.push(<CompactNode key={k()} ctx={ctx} node={n} box={{ x: L.outputX, y: y - halfN, w: o.outW, h: o.nodeH }} />)
    svg.push(<Wire key={k()} pulse={scene.animate} d={`M${String(after)} ${String(spine)}H${String(L.outputX - 12)}V${String(y)}H${String(L.outputX)}`} kind={selKind} arrow uid={uid} to={n.id} dim={spineDim(n.id)} />)
  })

  // ---- the other lanes of the device: a band each, input > blocks > output, no selector. An input that is also the tile of a leg is drawn once, at
  // the leg, and the wire continues from the foot of that tile into the band
  scene.bands.forEach((b, bi) => {
    const p = L.bands[bi]
    if (!p) return
    const y0 = Y(b.row)
    const nodes = [...b.inputs.map((i) => i.node), ...b.blocks, ...b.outputs]
    const lit = ctx.lit !== undefined && nodes.some((n) => ctx.lit?.nodes.has(n.id))
    const dim = ctx.lit !== undefined && !lit
    const first = b.blocks.length > 0 ? p.blockX[0] ?? 0 : p.outputX
    const bus = first - 16
    let ownIndex = 0
    for (const i of b.inputs) {
      if (i.shared) {
        const tileX = scene.out && allLanes(scene.out).includes(i.shared) ? L.outLegX : L.legX
        const x = tileX + o.legW / 2
        svg.push(<Wire key={k()} pulse={scene.animate} d={`M${String(x)} ${String(Y(i.shared.row) + o.tileH / 2)}V${String(y0)}H${String(first)}`} kind={b.kind} arrow uid={uid} dim={dim} />)
        continue
      }
      const y = Y(b.row + ownIndex)
      dom.push(<CompactNode key={k()} ctx={ctx} node={i.node} box={{ x: p.inputX, y: y - halfN, w: o.legW, h: o.nodeH }} />)
      svg.push(<Wire key={k()} pulse={scene.animate} d={ownIndex === 0 ? hline(p.inputX + o.legW, first, y0) : `M${String(p.inputX + o.legW)} ${String(y)}H${String(bus)}V${String(y0)}H${String(first)}`} kind={b.kind} arrow uid={uid} dim={dim} />)
      ownIndex++
    }
    b.blocks.forEach((n, i) => {
      const x = p.blockX[i] ?? 0
      dom.push(<CompactNode key={k()} ctx={ctx} node={n} box={{ x, y: y0 - halfN, w: o.nodeW, h: o.nodeH }} />)
      if (i > 0) svg.push(<Wire key={k()} pulse={scene.animate} d={hline((p.blockX[i - 1] ?? 0) + o.nodeW, x, y0)} kind={b.kind} arrow uid={uid} dim={dim} />)
    })
    const end = b.blocks.length > 0 ? (p.blockX[b.blocks.length - 1] ?? 0) + o.nodeW : first
    b.outputs.forEach((n, i) => {
      const y = Y(b.row + i)
      dom.push(<CompactNode key={k()} ctx={ctx} node={n} box={{ x: p.outputX, y: y - halfN, w: o.outW, h: o.nodeH }} />)
      svg.push(<Wire key={k()} pulse={scene.animate} d={i === 0 && b.blocks.length > 0 ? hline(end, p.outputX, y0) : b.blocks.length === 0 ? '' : `M${String(end)} ${String(y0)}H${String(p.outputX - 14)}V${String(y)}H${String(p.outputX)}`} kind={b.kind} arrow uid={uid} dim={dim} />)
    })
  })

  // ---- the device that feeds the main (inside the sender column), and the link between it and the main leg
  const spineL = scene.input ? spineLane(scene.input) : undefined
  if (scene.up && spineL) {
    const up = scene.up
    // the device upstream keeps sending whatever the selectors do: its wires are on air only while the main lane is, else they run
    const upKind: LegKind = spineL.kind === 'live' ? 'live' : 'running'
    const cells = chainCells(up.nodes, slots, L.slotX)
    cells.forEach((c, i) => {
      const box = { x: c.x, y: spine - halfN, w: o.nodeW, h: o.nodeH }
      if ('hidden' in c) dom.push(<HiddenBlocks key={k()} hidden={c.hidden} box={box} live={upKind === 'live'} dimmedNow={ctx.lit !== undefined && !c.hidden.some((h) => h.flow && ctx.lit?.nodes.has(h.flow.id))} />)
      else if (c.node.flow) dom.push(<CompactNode key={k()} ctx={ctx} node={c.node.flow} box={box} />)
      else dom.push(<ChainBlock key={k()} n={c.node} box={box} live={upKind === 'live'} />)
      const prev = cells[i - 1]
      if (prev) svg.push(<Wire key={k()} pulse={scene.animate} d={hline(prev.x + o.nodeW, c.x, spine)} kind={upKind} arrow uid={uid} dim={ctx.lit !== undefined && !('node' in c && c.node.flow !== undefined && ctx.lit.nodes.has(c.node.flow.id))} />)
    })
    const lastCell = cells[cells.length - 1]
    const mk = spineL.kind
    const dimMain = spineDim(spineL.node?.id)
    svg.push(<Wire key={k()} pulse={scene.animate} d={hline((lastCell?.x ?? 0) + o.nodeW, L.legX, spine)} kind={mk} arrow uid={uid} dim={dimMain} />)
    const w = up.wire
    const pw = Math.min(pillWidth(w.text), Math.max(60, L.legX - ((lastCell?.x ?? 0) + o.nodeW) - 8))
    dom.push(
      <WirePill
        key={k()}
        wire={w}
        x={L.gapMid}
        y={spine}
        width={pw}
        lit={ctx.lit?.edges.has(w.id) === true}
        dim={ctx.lit !== undefined && !ctx.lit.edges.has(w.id)}
        selected={ctx.selectedLinkId === w.id}
        onSelect={ctx.onSelectLink}
        onLight={ctx.onLight}
      />,
    )
  }

  return { dom, svg }
}

/** Why? on a backup lane: how the correlation matched its input (the explain drawer). */
export function WhyLink({ lane }: { lane: SceneLane }) {
  if (!lane.node || lane.leg.role === 'main') return null
  return <WhyButton entityId={lane.node.id} label="Why?" />
}
