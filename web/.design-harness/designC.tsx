// Design C: "signal lanes" (swim lanes across devices). One horizontal lane per signal source, with a rail at the left that says what the
// lane is (role, state, programme) and which selectors it feeds. The lane that is on air is the tinted one: when the service goes on its
// backup the tint moves down a row. Devices are columns, not boxes; a selector is a round junction on the spine of the main.
import { ArrowRightLeft, Merge } from 'lucide-react'
import { cn } from '@/lib/cn'
import { Block, Chip, Defs, HealthDot, KIND_WORD, StateTag, Wire, activationNote, legKind, modeWord, roleChipClass, roleShort, type LegKind } from './parts'
import { SHORT_LEVEL, assignRows, type LaneVM, type NodeVM, type PVM, type Scene } from './scene'
import { Strip } from './designA'

const RAIL = 148, ROW = 66, HEADH = 28, BAND = 104, NW = 108, LW = 146, OW = 128, JW = 76, BW = 36, NH = 44

interface Leaf { lane: LaneVM; groups: PVM[]; via: { lane: LaneVM; name: string }[] }
function leaves(p: PVM, chain: PVM[] = [], via: Leaf['via'] = []): Leaf[] {
  return p.lanes.flatMap((l, i) => (l.nested ? leaves(l.nested, [...chain, p], i > 0 ? [...via, { lane: l, name: p.stored.legs[l.leg.pos]?.name ?? l.leg.label }] : via) : l.processed ? [] : [{ lane: l, groups: [p, ...chain], via }]))
}

export function DesignC({ scene }: { scene: Scene }) {
  const parts: React.ReactNode[] = []
  const wires: React.ReactNode[] = []
  let key = 0
  const k = () => String(key++)
  let next = 0
  if (scene.input) next = assignRows(scene.input, 0)
  else next = 1
  if (scene.out) next = assignRows(scene.out, next)
  const rows = Math.max(next, 1)
  const Y = (r: number) => HEADH + BAND + r * ROW
  const H = HEADH + BAND + (rows - 1) * ROW + 44 + (scene.all.some((p) => p.lanes[0] && p.lanes[0].row !== 0 && !p.lanes[0].processed) ? 34 : 0)

  const inLeaves = scene.input ? leaves(scene.input) : []
  const outLeaves = scene.out ? leaves(scene.out).filter((x) => !x.lane.processed) : []
  const all: Leaf[] = [...inLeaves, ...outLeaves]
  const rowLeaf = new Map(all.map((x) => [x.lane.row, x]))
  const senderRows = all.filter((x) => x.lane.sender)

  // x positions
  const nUp = scene.up ? scene.up.nodes.length : 0
  const upX = RAIL + 14
  const maxChain = Math.max(0, ...senderRows.map((x) => x.lane.sender?.chain?.length ?? 0))
  const slots = Math.max(nUp, Math.min(maxChain, 3), 1)
  const slotX = (i: number) => upX + i * (NW + 12)
  const upW = slots * NW + (slots - 1) * 12 + 14
  const hasUp = scene.up !== undefined || senderRows.length > 0
  const divX = hasUp ? upX + upW + 10 : RAIL
  const legX = divX + (hasUp ? 54 : 14)
  const depthIn = scene.input ? scene.input.depth : 0
  const jx = (d: number) => legX + LW + 22 + d * JW
  const tcX = (scene.input ? jx(depthIn - 1) + BW : legX + LW) + 26
  const nB = scene.blocks.length
  const bEnd = tcX + (nB > 0 ? nB * NW + (nB - 1) * 14 : 0)
  const outJx = bEnd + 44
  const outX = (scene.out ? outJx + BW : bEnd) + 26
  const totalW = outX + OW + 14

  const lastX = (r: number) => {
    const lf = rowLeaf.get(r)
    if (r === 0) return scene.out ? outJx + BW : totalW - 24
    if (!lf) return legX
    const own = lf.groups[0]
    if (!own) return legX
    return (own.g.level === 'out_alternate' ? outJx : jx(own.depth - 1)) + BW
  }
  const kindOf = (l: LaneVM): LegKind => legKind(l.leg)

  // bands
  for (let r = 0; r < rows; r++) {
    const lf = rowLeaf.get(r)
    const kd: LegKind = lf ? kindOf(lf.lane) : 'live'
    const live = kd === 'live' || kd === 'lostlive'
    const to = lastX(r) + 10
    parts.push(
      <div
        key={k()}
        style={{ left: 0, top: Y(r) - ROW / 2 + 2, width: to, height: ROW - 4 }}
        className={cn('absolute rounded-l-card border-y border-l', live ? 'border-accent/60 bg-accent/10' : 'border-dashed border-line bg-surface/60')}
      />,
    )
    if (live) parts.push(<div key={k()} style={{ left: 0, top: Y(r) - ROW / 2 + 2, height: ROW - 4 }} className="absolute w-1 rounded-l-card bg-accent" />)
    // rail
    const lane = lf?.lane
    const groupNos = r === 0 ? [...new Set([...(lf?.groups ?? []), ...(scene.out ? [scene.out] : [])].map((g) => g.no))].sort() : (lf?.groups ?? []).map((g) => g.no).sort()
    const alt = lf?.via.find((v) => v.lane.leg.role === 'alternate' || v.lane.leg.role === 'backup')
    const name = r === 0 ? (scene.blocks[0]?.sub || lane?.title || '') : (alt?.name ?? lane?.sender?.programme ?? lane?.title ?? '')
    const chipText = lane ? (alt ? (lane.leg.role === 'main' ? alt.lane.leg.roleLabel : `${alt.lane.leg.roleLabel} ${lane.leg.roleLabel}`) : lane.leg.roleLabel) : ''
    parts.push(
      <div key={k()} style={{ left: 10, top: Y(r) - ROW / 2 + 6, width: RAIL - 14, height: ROW - 12 }} className="absolute flex flex-col justify-center gap-0.5 text-data">
        {lane && (
          <span className="flex items-center gap-1">
            <Chip className={roleChipClass(kd)}>{chipText.replace('VIRTUAL ALTERNATE','VIRTUAL')} · {KIND_WORD[kd]}</Chip>
          </span>
        )}
        <span className="truncate text-[11.5px] leading-4 font-semibold" title={name}>{name}</span>
        {(() => {
          const bad = lane?.sender?.chain?.find((c) => c.health !== 'OK')
          return bad ? <span className="flex items-center gap-1 text-[10px] leading-3 font-semibold"><HealthDot health={bad.health} />{bad.title} {bad.health}</span> : null
        })()}
        <span className="flex items-center gap-1 text-[10px] leading-3 text-fg-2">
          feeds
          {groupNos.map((n) => <span key={n} className="grid size-3.5 place-items-center rounded-full bg-fg-2 text-[9px] font-bold text-canvas">{n}</span>)}
        </span>
      </div>,
    )
  }
  // device column headers and divider
  if (hasUp) {
    parts.push(<div key={k()} style={{ left: RAIL, top: 0, width: divX - RAIL, height: HEADH }} className="absolute flex items-center gap-1.5 border-b border-line px-3"><span className="font-semibold text-accent">{scene.up?.device ?? 'Senders'}</span>{scene.up && <span className="ml-auto"><HealthDot health={scene.up.health} /></span>}</div>)
    parts.push(<div key={k()} style={{ left: divX, top: 0, height: H }} className="absolute border-l-2 border-dashed border-fg-2" />)
  }
  parts.push(<div key={k()} style={{ left: divX + 1, top: 0, width: totalW - divX - 1, height: HEADH }} className="absolute flex items-center gap-1.5 border-b border-line px-3"><span className="font-semibold text-accent">{scene.device}</span><span className="ml-auto"><HealthDot health={scene.deviceHealth} /></span></div>)
  parts.push(<div key={k()} style={{ left: 0, top: 0, width: RAIL, height: HEADH }} className="absolute flex items-center border-b border-line px-3"><span className="section-label">Signal lanes</span></div>)

  // upstream cells
  if (scene.up) {
    const o0 = slots - nUp
    scene.up.nodes.forEach((n, i) => parts.push(<Block key={k()} n={n} style={{ left: slotX(o0 + i), top: Y(0) - NH / 2, width: NW, height: NH }} />))
    for (let i = 0; i < nUp - 1; i++) wires.push(<Wire key={k()} d={`M${String(slotX(o0 + i) + NW)} ${String(Y(0))}H${String(slotX(o0 + i + 1))}`} kind="live" arrow halo={false} />)
  }
  for (const x of senderRows) {
    const s = x.lane.sender
    if (!s) continue
    const kd = kindOf(x.lane)
    const y = Y(x.lane.row)
    const live = kd === 'live' || kd === 'lostlive'
    const cls = live ? 'border-accent' : 'border-dashed border-fg-2'
    const toLeg = x.lane.row > 0 && x.groups[0]?.g.level === 'out_alternate' ? outJx - 24 - LW : legX
    if (s.chain && s.chain.length > 0) {
      // the whole chain of the backup, right-aligned in the sender column; a long chain shows its ends and a "+n" pill
      let shown: (NodeVM | number)[] = s.chain
      if (s.chain.length > slots) shown = [s.chain[0] as NodeVM, s.chain.length - (slots - 1), s.chain[s.chain.length - 1] as NodeVM]
      const off = slots - shown.length
      shown.forEach((c, i) => {
        const left = slotX(off + i)
        if (typeof c === 'number') {
          const hidden = (s.chain as NodeVM[]).slice(1, 1 + c)
          const bad = hidden.find((h) => h.health !== 'OK')
          parts.push(<div key={k()} title={hidden.map((h) => `${h.title} ${h.sub}`).join(' → ')} style={{ left, top: y - NH / 2, width: NW, height: NH }} className={cn('absolute flex items-center justify-center gap-1.5 rounded-card border bg-surface text-data font-semibold', cls)}>+{c} blocks{bad && <HealthDot health={bad.health} />}</div>)
        } else parts.push(<Block key={k()} n={c} className={cn('!border-[1.5px]', cls, !live && 'opacity-90')} style={{ left, top: y - NH / 2, width: NW, height: NH }} />)
        if (i > 0) wires.push(<Wire key={k()} d={`M${String(slotX(off + i - 1) + NW)} ${String(y)}H${String(left)}`} kind={kd} arrow halo={false} />)
      })
      wires.push(<Wire key={k()} d={`M${String(slotX(slots - 1) + NW)} ${String(y)}H${String(toLeg)}`} kind={kd} arrow halo={false} />)
      continue
    }
    const sx = slotX(slots - 1)
    parts.push(
      <div key={k()} style={{ left: sx, top: y - NH / 2, width: NW, height: NH }} className={cn('absolute flex flex-col justify-center rounded-card px-2 text-data', 'border bg-surface', kd === 'live' ? 'border-2 border-accent' : 'border-dashed border-fg-2')}>
        <span className="truncate text-[10.5px] leading-3 font-semibold" title={s.device}>{s.device}</span>
        <span className="num truncate !text-[10px] text-fg-2" title={s.output}>{s.output}</span>
      </div>,
    )
    wires.push(<Wire key={k()} d={`M${String(sx + NW)} ${String(y)}H${String(toLeg)}`} kind={kd} arrow halo={false} />)
  }

  // leg cells
  const leg = (lane: LaneVM, x: number) => {
    const kd = kindOf(lane)
    parts.push(
      <div key={k()} style={{ left: x, top: Y(lane.row) - NH / 2, width: LW, height: NH }} className={cn('absolute flex flex-col justify-center rounded-card px-2 text-data', lane.leg.notInUse ? 'border border-dotted border-fg-2 bg-canvas opacity-75' : kd === 'live' ? 'border-2 border-accent bg-surface' : 'border-[1.5px] border-dashed border-fg-2 bg-surface')}>
        <span className="num truncate !text-[10.5px] font-semibold" title={lane.title}>{lane.title}</span>
        <span className="flex items-center gap-1 text-[10.5px] leading-3 text-fg-2"><span className="flex-1 truncate">{lane.sub}</span>{lane.leg.fallback && <Chip className="border-state-warning text-fg">FALLBACK</Chip>}<HealthDot health={kd === 'lost' || kd === 'lostlive' ? 'WARNING' : lane.health} /></span>
      </div>,
    )
  }

  // selectors: the switch of design A (pins, bus, blade on the live lane), numbered
  const selector = (p: PVM, x: number, ys: number[], kinds: LegKind[], fromX: (i: number) => number): LegKind => {
    const g = p.g
    const y0 = ys[0] ?? Y(0)
    const yl = Math.max(...ys)
    const live = kinds.findIndex((kd) => kd === 'live' || kd === 'lostlive')
    const outKind: LegKind = live >= 0 ? (kinds[live] as LegKind) : g.stateKind === 'both_lost' ? 'lostlive' : 'standby'
    const border = g.tone === 'alarm' ? 'border-state-alarm' : g.tone === 'warning' ? 'border-state-warning' : g.tone === 'info' ? 'border-accent' : 'border-fg-2'
    const top = y0 - 22
    const h = yl - y0 + 44
    parts.push(<div key={k()} role="group" aria-label={g.sentence} style={{ left: x, top, width: BW, height: h }} className={cn('absolute rounded-card border-2 bg-surface shadow-raised', border, g.tone === 'neutral' && 'border-dashed')} />)
    const Glyph = g.selection === 'merge' ? Merge : ArrowRightLeft
    parts.push(<Glyph key={k()} aria-hidden="true" style={{ left: x + BW / 2 - 7, top: top + h - 20 }} className="absolute size-3.5 text-fg-2" />)
    const onSpine = Math.abs(y0 - Y(0)) < 1
    const cap = (
      <>
        <span className="section-label flex items-center gap-1 !text-[10px] text-fg-2"><span className="grid size-4 place-items-center rounded-full bg-fg-2 text-[10px] font-bold text-canvas">{p.no}</span>{SHORT_LEVEL[g.level]}</span>
        <StateTag g={g} stack className="text-center" />
        <span className="text-[10.5px] leading-[13px] font-bold tracking-wide">{modeWord(g)}</span>
        {activationNote(g) !== '' && <span className="text-[10px] leading-3 text-fg-2">{activationNote(g)}</span>}
      </>
    )
    parts.push(
      onSpine ? (
        <div key={k()} style={{ left: x - 20, bottom: `calc(100% - ${String(top - 4)}px)`, width: BW + 40 }} className="absolute flex flex-col items-center gap-0.5 text-center">{cap}</div>
      ) : (
        <div key={k()} style={{ left: x - 20, top: top + h + 4, width: BW + 40 }} className="absolute flex flex-col items-center gap-0.5 text-center">{cap}</div>
      ),
    )
    const bus = x + 13
    ys.forEach((y, i) => {
      const kd = kinds[i] as LegKind
      const isLive = kd === 'live' || kd === 'lostlive'
      wires.push(<Wire key={k()} d={`M${String(fromX(i))} ${String(y)}H${String(x)}`} kind={kd} halo={false} />)
      if (i > 0) wires.push(<path key={k()} d={`M${String(x)} ${String(y)}H${String(bus)}V${String(y0)}H${String(x + 26)}`} fill="none" strokeWidth={isLive ? 3.2 : 1.2} strokeLinejoin="round" {...(!isLive && { strokeDasharray: '3 3' })} style={{ stroke: isLive ? (kd === 'lostlive' ? 'var(--state-alarm)' : 'var(--accent)') : 'var(--text-muted)', opacity: isLive ? 1 : 0.7 }} />)
      wires.push(<circle key={k()} cx={x} cy={y} r={4.2} strokeWidth={2} style={{ fill: isLive ? 'var(--accent)' : 'var(--bg-surface)', stroke: isLive ? 'var(--accent)' : 'var(--text-secondary)' }} />)
    })
    wires.push(<circle key={k()} cx={x + 26} cy={y0} r={4.2} style={{ fill: outKind === 'live' ? 'var(--accent)' : 'var(--text-secondary)' }} />)
    wires.push(<Wire key={k()} d={`M${String(x + 26)} ${String(y0)}H${String(x + BW)}`} kind={outKind} halo={false} />)
    return outKind
  }

  const sel: { x: number; kind: LegKind } = { x: legX + LW, kind: 'live' }
  const drawIn = (p: PVM): LegKind => {
    const ys = p.lanes.map((l) => Y(l.row))
    p.lanes.forEach((l) => { if (l.nested) drawIn(l.nested); else leg(l, legX) })
    return selector(p, jx(p.depth - 1), ys, p.lanes.map((l) => kindOf(l)), (i) => {
      const l = p.lanes[i]
      return l?.nested ? jx(l.nested.depth - 1) + BW : legX + LW
    })
  }
  if (scene.input) { sel.kind = drawIn(scene.input); sel.x = jx(depthIn - 1) + BW }
  else if (scene.plainInput) { parts.push(<Block key={k()} n={scene.plainInput} style={{ left: legX, top: Y(0) - NH / 2, width: LW, height: NH }} />); sel.x = legX + LW }
  scene.blocks.forEach((b, i) => {
    const x = tcX + i * (NW + 14)
    parts.push(<Block key={k()} n={b} style={{ left: x, top: Y(0) - NH / 2, width: NW, height: NH }} />)
    wires.push(<Wire key={k()} d={`M${String(i === 0 ? sel.x : x - 14)} ${String(Y(0))}H${String(x)}`} kind={sel.kind} arrow halo={false} />)
  })
  const lastBlock = nB > 0 ? bEnd : sel.x
  if (scene.out) {
    const p = scene.out
    const ys = p.lanes.map((l) => Y(l.row))
    p.lanes.forEach((l) => { if (!l.processed) leg(l, outJx - 24 - LW) })
    const kinds = p.lanes.map((l) => (l.processed ? sel.kind : kindOf(l)))
    sel.kind = selector(p, outJx, ys, kinds, (i) => (p.lanes[i]?.processed ? lastBlock : outJx - 24))
    sel.x = outJx + BW
  } else sel.x = lastBlock
  const o = scene.outputs[0]
  if (o) {
    parts.push(<Block key={k()} n={o} style={{ left: outX, top: Y(0) - NH / 2, width: OW, height: NH }} />)
    wires.push(<Wire key={k()} d={`M${String(sel.x)} ${String(Y(0))}H${String(outX)}`} kind={sel.kind} arrow halo={false} />)
  }
  // cross-device wire of the main lane
  if (scene.up) {
    const mk = scene.input ? kindOf((scene.input.lanes[0]?.nested ?? scene.input).lanes[0]?.leg ? ({ leg: (scene.input.lanes[0]?.nested ?? scene.input).lanes[0]!.leg } as LaneVM) : (scene.input.lanes[0] as LaneVM)) : 'live'
    wires.push(<Wire key={k()} d={`M${String(slotX(slots - 1) + NW)} ${String(Y(0))}H${String(legX)}`} kind={mk} arrow halo={false} />)
    parts.push(<span key={k()} style={{ left: divX - 33, top: Y(0) - 11 }} className="num absolute z-[3] inline-flex h-[22px] w-[66px] items-center justify-center rounded-chip border border-line bg-surface !text-[10px] font-semibold whitespace-nowrap">{scene.up.wire}</span>)
  }
  for (const x of senderRows) {
    if (!scene.up && x.lane.row >= 0) void x
  }

  return (
    <div className="flex flex-col gap-3">
      <Strip scene={scene} />
      <div className="relative overflow-visible rounded-card border-2 border-fg-2 bg-surface" style={{ width: totalW, height: H }}>
        <div className="absolute inset-0 overflow-visible">
          {parts}
          <svg width={totalW} height={H} className="pointer-events-none absolute top-0 left-0 z-[2] overflow-visible" aria-hidden="true">
            <Defs />
            {wires}
          </svg>
        </div>
      </div>
    </div>
  )
}

const WIREKIND = {} as Record<LegKind, unknown>
