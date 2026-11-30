// Design A: "changeover switch". Every redundancy group is drawn as parallel lanes (main on the spine, each backup directly below) that
// enter a SELECTOR (a switch with a blade on the live lane) which feeds the block. The sender of a backup continues to the left,
// on the same row, in the card of its device. Rows are shared by the cards, so a row reads as the life of one source.
import { ArrowRightLeft, Merge } from 'lucide-react'
import { cn } from '@/lib/cn'
import { Block, Chip, Defs, HealthDot, KIND_WORD, StateTag, Wire, legKind, modeWord, roleChipClass, roleShort, ruleLines, tileBorder, type LegKind } from './parts'
import { SHORT_LEVEL, assignRows, type LaneVM, type PVM, type Scene } from './scene'

const TW = 162, TH = 58, NW = 122, OW = 150, NH = 50, PW = 40, ROW = 76, PAD = 14, HEAD = 34, GAP = 74, BAND = 96

function allLanes(p: PVM): LaneVM[] {
  return p.lanes.flatMap((l) => (l.nested ? [l, ...allLanes(l.nested)] : [l]))
}

export function Strip({ scene }: { scene: Scene }) {
  return (
    <ul className="flex w-full flex-wrap items-start gap-2" aria-label="Redundancy summary">
      {scene.all.map((p) => {
        const on = p.lanes.filter((l) => l.leg.carrying)
        const word = p.g.selection === 'merge' ? 'every leg carries' : p.lanes.every((l) => l.leg.notInUse) ? 'not in use (alternate not on air)' : on.length > 0 ? `${on.map((l) => l.leg.roleLabel.toLowerCase()).join(' + ')} on air` : 'no leg on air'
        return (
          <li key={p.g.id} className="flex flex-col gap-0.5 rounded-card border border-line bg-surface px-2 py-1 text-data">
            <span className="flex items-center gap-1.5">
              <span className="grid size-4 place-items-center rounded-full bg-fg-2 text-[10px] font-bold text-canvas">{p.no}</span>
              <span className="section-label">{SHORT_LEVEL[p.g.level]}</span>
              <StateTag g={p.g} />
              <span className="font-semibold">{modeWord(p.g)}</span>
              <span className="text-fg-2">{word}</span>
            </span>
            <span className="text-[10.5px] leading-[14px] text-fg-2">{ruleLines(p.g, p.stored.policy).join(' · ')}</span>
          </li>
        )
      })}
    </ul>
  )
}

export function DesignA({ scene }: { scene: Scene }) {
  const parts: React.ReactNode[] = []
  const wires: React.ReactNode[] = []
  let key = 0
  const k = () => String(key++)

  let nextRow = 0
  if (scene.input) nextRow = assignRows(scene.input, 0)
  else nextRow = 1
  if (scene.out) nextRow = assignRows(scene.out, nextRow)
  const rows = Math.max(nextRow, 1)

  const senderLanes = [...(scene.input ? allLanes(scene.input) : []), ...(scene.out ? allLanes(scene.out) : [])].filter((l) => l.sender)
  const hasUp = scene.up !== undefined || senderLanes.length > 0
  const Y = (r: number) => HEAD + BAND + r * ROW
  const cardH = HEAD + BAND + (rows - 1) * ROW + 52 + (scene.all.some((p) => p.lanes[0]?.row !== 0 && !p.lanes[0]?.processed) ? 28 : 0)

  const senderW = 2 * NW + 12
  const nUp = scene.up ? scene.up.nodes.length : 0
  const upW = scene.up ? PAD * 2 + nUp * NW + (nUp - 1) * 12 : senderW
  const xc0 = hasUp ? upW + GAP : 0
  const frameDev = scene.up?.device
  const senderX = (l: LaneVM) => (l.sender?.device === frameDev ? upW - PAD - senderW : 0)

  if (scene.up) {
    const frameRows = [0, ...senderLanes.filter((l) => l.sender?.device === frameDev).map((l) => l.row)]
    const bottom = Y(Math.max(...frameRows)) + NH / 2 + 18
    parts.push(
      <section key={k()} className="absolute rounded-card border-2 border-fg-2 bg-surface" style={{ left: 0, top: 0, width: upW, height: bottom }}>
        <header style={{ height: HEAD }} className="flex items-center gap-1.5 px-3">
          <span className="min-w-0 truncate font-semibold text-accent">{scene.up.device}</span>
          <span className="ml-auto"><HealthDot health={scene.up.health} /></span>
        </header>
      </section>,
    )
    scene.up.nodes.forEach((n, i) => parts.push(<Block key={k()} n={n} style={{ left: PAD + i * (NW + 12), top: Y(0) - NH / 2, width: i === nUp - 1 ? NW : NW, height: NH }} />))
    for (let i = 0; i < nUp - 1; i++) {
      const x1 = PAD + i * (NW + 12) + NW
      wires.push(<Wire key={k()} d={`M${String(x1)} ${String(Y(0))}H${String(x1 + 12)}`} kind="live" arrow halo={false} />)
    }
  }
  for (const l of senderLanes) {
    const s = l.sender
    if (!s) continue
    const kind = legKind(l.leg)
    parts.push(
      <div key={k()} style={{ left: senderX(l), top: Y(l.row) - NH / 2, width: senderW, height: NH }} className={cn('absolute flex flex-col justify-center gap-0.5 rounded-card px-2 text-data', tileBorder(kind === 'live' ? 'live' : 'standby'))}>
        <span className="section-label !text-[9.5px] !leading-3 text-fg-2">{(l.leg.role === 'backup' ? 'Backup service' : l.leg.role === 'alternate' ? 'Alternate programme' : 'Sender') + (s.device === frameDev ? '' : ` · ${s.device}`)}</span>
        <span className="truncate font-semibold" title={s.programme}>{s.programme}</span>
        <span className="num truncate !text-[11px] text-fg-2" title={s.output}>{s.output}</span>
      </div>,
    )
  }

  // ---- the device card
  const tileX = xc0 + PAD
  const depthIn = scene.input ? scene.input.depth : 0
  const px = (d: number) => tileX + TW + 20 + d * (PW + 38)
  const afterIn = scene.input ? px(depthIn - 1) + PW + 24 : tileX + TW + 24
  const tcX = afterIn
  const nBlocks = scene.blocks.length
  const blocksEnd = tcX + (nBlocks > 0 ? nBlocks * NW + (nBlocks - 1) * 18 : 0)
  const outPx = blocksEnd + 22
  const outX = (scene.out ? outPx + PW : blocksEnd) + 22
  const nOut = Math.min(scene.outputs.length, 1)
  const cardW = outX + nOut * OW + PAD - xc0
  const totalW = xc0 + cardW

  parts.push(
    <section key="xc" className="absolute rounded-card border-2 border-fg-2 bg-surface" style={{ left: xc0, top: 0, width: cardW, height: cardH }}>
      <header style={{ height: HEAD }} className="flex items-center gap-1.5 px-3">
        <span className="min-w-0 truncate font-semibold text-accent">{scene.device}</span>
        <span className="ml-auto"><HealthDot health={scene.deviceHealth} /></span>
      </header>
      <div className="absolute inset-x-0 top-[34px] bottom-0 border-t border-line bg-canvas" style={{ backgroundImage: 'radial-gradient(circle at 1px 1px, color-mix(in srgb, var(--text-muted) 30%, transparent) 1px, transparent 1.4px)', backgroundSize: '22px 22px' }} />
    </section>,
  )

  const tile = (l: LaneVM, x: number, y: number) => {
    const kd = legKind(l.leg)
    const external = l.sender !== undefined
    parts.push(
      <div key={k()} style={{ left: x, top: y - TH / 2, width: TW, height: TH }} className={cn('absolute flex flex-col justify-between rounded-card px-2 py-1 text-data', tileBorder(kd))}>
        {l.leg.fallback && <Chip className="absolute -top-3.5 right-8 border-state-warning bg-canvas text-fg">FALLBACK</Chip>}
        <span className="flex items-center gap-1">
          <Chip className={roleChipClass(kd)}>{roleShort(l.leg)} · {KIND_WORD[kd]}</Chip>
          <span className="ml-auto"><HealthDot health={kd === 'lost' || kd === 'lostlive' ? 'WARNING' : l.health} /></span>
        </span>
        <span className="num truncate !text-[11px] font-semibold" title={l.title}>{l.title}</span>
        <span className={cn('truncate text-[10.5px] leading-3 text-fg-2', external && 'italic')}>{external ? `carries “${l.sender?.programme ?? ''}”` : l.sub}</span>
      </div>,
    )
  }

  const selector = (p: PVM, x: number, ys: number[], kinds: LegKind[], fromX: (i: number) => number) => {
    const g = p.g
    const y0 = ys[0] ?? Y(0)
    const yl = Math.max(...ys)
    const compact = scene.all.length === 1 && g.simple && p.lanes.length <= 2
    const top = y0 - 22
    const h = yl - y0 + 44
    const live = kinds.findIndex((kd) => kd === 'live' || kd === 'lostlive')
    const outKind: LegKind = live >= 0 ? (kinds[live] as LegKind) : g.stateKind === 'both_lost' ? 'lostlive' : 'standby'
    const merge = g.selection === 'merge'
    const border = g.tone === 'alarm' ? 'border-state-alarm' : g.tone === 'warning' ? 'border-state-warning' : g.tone === 'info' ? 'border-accent' : 'border-fg-2'
    parts.push(<div key={k()} role="group" aria-label={g.sentence} style={{ left: x, top, width: PW, height: h }} className={cn('absolute rounded-card border-2 bg-surface shadow-raised', border, g.tone === 'neutral' && 'border-dashed')} />)
    const cap = (
      <>
        {!compact && (
          <span className="section-label flex items-center gap-1 !text-[10px] text-fg-2">
            <span className="grid size-4 place-items-center rounded-full bg-fg-2 text-[10px] font-bold text-canvas">{p.no}</span>
            {SHORT_LEVEL[g.level]}
          </span>
        )}
        <StateTag g={g} stack className="text-center" />
        <span className="text-[10.5px] leading-[13px] font-bold tracking-wide">{modeWord(g)}</span>
      </>
    )
    const onSpine = Math.abs(y0 - Y(0)) < 1
    parts.push(
      onSpine ? (
        <div key={k()} style={{ left: x - 25, bottom: `calc(100% - ${String(top - 4)}px)`, width: PW + 50 }} className="absolute flex flex-col items-center gap-0.5 text-center">{cap}</div>
      ) : (
        <div key={k()} style={{ left: x - 25, top: top + h + 4, width: PW + 50 }} className="absolute flex flex-col items-center gap-0.5 text-center">{cap}</div>
      ),
    )
    const Glyph = merge ? Merge : ArrowRightLeft
    parts.push(<Glyph key={k()} aria-hidden="true" style={{ left: x + PW / 2 - 7, top: top + h - 20 }} className="absolute size-3.5 text-fg-2" />)
    const bus = x + 15
    ys.forEach((y, i) => {
      const kd = kinds[i] as LegKind
      const isLive = kd === 'live' || kd === 'lostlive'
      wires.push(<Wire key={k()} d={`M${String(fromX(i))} ${String(y)}H${String(x)}`} kind={kd} halo={false} />)
      if (i > 0) {
        wires.push(
          <path key={k()} d={`M${String(x)} ${String(y)}H${String(bus)}V${String(y0)}H${String(x + 28)}`} fill="none" strokeWidth={isLive ? 3.2 : 1.2} strokeLinejoin="round" {...(!isLive && { strokeDasharray: '3 3' })} style={{ stroke: isLive ? (kd === 'lostlive' ? 'var(--state-alarm)' : 'var(--accent)') : 'var(--text-muted)', opacity: isLive ? 1 : 0.7 }} />,
        )
      }
      wires.push(<circle key={k()} cx={x} cy={y} r={4.2} strokeWidth={2} style={{ fill: isLive ? 'var(--accent)' : 'var(--bg-surface)', stroke: isLive ? 'var(--accent)' : 'var(--text-secondary)' }} />)
    })
    wires.push(<circle key={k()} cx={x + 28} cy={y0} r={4.2} style={{ fill: outKind === 'live' ? 'var(--accent)' : 'var(--text-secondary)' }} />)
    wires.push(<Wire key={k()} d={`M${String(x + 28)} ${String(y0)}H${String(x + PW)}`} kind={outKind} halo={false} />)
    return outKind
  }

  const drawIn = (p: PVM): LegKind => {
    const ys = p.lanes.map((l) => Y(l.row))
    p.lanes.forEach((l, i) => {
      if (l.nested) {
        drawIn(l.nested)
        if (i > 0) {
          const nm = p.stored.legs[l.leg.pos]?.name ?? l.leg.label
          parts.push(<span key={k()} style={{ left: tileX, top: (ys[i] ?? 0) - TH / 2 - 15 }} className="section-label absolute !text-[10px] text-fg-2">{l.leg.roleLabel} lane · {nm}</span>)
        }
      } else tile(l, tileX, ys[i] ?? Y(0))
    })
    return selector(p, px(p.depth - 1), ys, p.lanes.map((l) => legKind(l.leg)), (i) => {
      const l = p.lanes[i]
      return l?.nested ? px(l.nested.depth - 1) + PW : tileX + TW
    })
  }

  const sel: { x: number; kind: LegKind } = { x: tileX, kind: 'live' }
  if (scene.input) {
    sel.kind = drawIn(scene.input)
    sel.x = px(depthIn - 1) + PW
  } else if (scene.plainInput) {
    parts.push(<Block key={k()} n={scene.plainInput} style={{ left: tileX, top: Y(0) - NH / 2, width: TW, height: NH }} />)
    sel.x = tileX + TW
  }
  scene.blocks.forEach((b, i) => {
    const x = tcX + i * (NW + 18)
    parts.push(<Block key={k()} n={b} style={{ left: x, top: Y(0) - NH / 2, width: NW, height: NH }} />)
    wires.push(<Wire key={k()} d={`M${String(i === 0 ? sel.x : x - 18)} ${String(Y(0))}H${String(x)}`} kind={sel.kind} arrow halo={false} />)
  })
  const lastX = scene.blocks.length > 0 ? blocksEnd : sel.x
  if (scene.out) {
    const p = scene.out
    const ys = p.lanes.map((l) => Y(l.row))
    p.lanes.forEach((l, i) => { if (!l.processed) tile(l, outPx - 20 - TW, ys[i] ?? 0) })
    const kinds = p.lanes.map((l) => (l.processed ? sel.kind : legKind(l.leg)))
    sel.kind = selector(p, outPx, ys, kinds, (i) => (p.lanes[i]?.processed ? lastX : outPx - 20))
    sel.x = outPx + PW
  } else sel.x = lastX
  const o = scene.outputs[0]
  if (o) {
    parts.push(<Block key={k()} n={o} style={{ left: outX, top: Y(0) - NH / 2, width: OW, height: NH }} />)
    wires.push(<Wire key={k()} d={`M${String(sel.x)} ${String(Y(0))}H${String(outX)}`} kind={sel.kind} arrow halo={false} />)
  }

  // the legs' wires from the upstream cards
  const mainKind = scene.input ? legKind((scene.input.lanes[0]?.nested ?? scene.input).lanes[0]?.leg ?? scene.input.lanes[0]?.leg as never) : 'live'
  if (scene.up) {
    wires.push(<Wire key={k()} d={`M${String(upW)} ${String(Y(0))}H${String(tileX)}`} kind={mainKind} arrow halo={false} />)
    parts.push(<span key={k()} style={{ left: upW + GAP / 2 - 37, top: Y(0) - 11 }} className="num absolute z-[3] inline-flex h-[22px] w-[74px] items-center justify-center rounded-chip border border-line bg-surface !text-[10.5px] font-semibold whitespace-nowrap">{scene.up.wire}</span>)
  }
  for (const l of senderLanes) {
    const toX = scene.out && allLanes(scene.out).includes(l) ? outPx - 20 - TW : tileX
    wires.push(<Wire key={k()} d={`M${String(senderX(l) + senderW)} ${String(Y(l.row))}H${String(toX)}`} kind={legKind(l.leg)} arrow halo={false} />)
  }

  return (
    <div className="flex flex-col gap-3">
      <Strip scene={scene} />
      <div className="relative" style={{ width: totalW, height: cardH + 4 }}>
        {parts}
        <svg width={totalW} height={cardH + 4} className="pointer-events-none absolute top-0 left-0 z-[2] overflow-visible" aria-hidden="true">
          <Defs />
          {wires}
        </svg>
      </div>
    </div>
  )
}
