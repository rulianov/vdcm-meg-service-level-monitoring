// Small hand-composed illustrations of catalogue cases that have no fixture with a hop of their own: a device HA pair stage, loop-through
// and a splice pill. They use the same grammar as design C (lane rows, a selector bar with a blade, tint on the lane that is on air).
import { ArrowRightLeft } from 'lucide-react'
import { cn } from '@/lib/cn'
import { Chip, Defs, HealthDot, StateTag, Wire, type LegKind } from './parts'

const ROW = 72, NH = 56

interface MiniLane { name: string; sub: string; chip: string; kind: LegKind }

function bar(x: number, y0: number, ys: number[], kinds: LegKind[]) {
  const bus = x + 13
  const live = kinds.findIndex((k) => k === 'live')
  return (
    <>
      <rect x={x} y={y0 - 22} width={36} height={ys[ys.length - 1]! - y0 + 44} rx={6} strokeWidth={2} style={{ fill: 'var(--bg-surface)', stroke: 'var(--text-secondary)' }} />
      {ys.map((y, i) => (
        <g key={i}>
          <Wire d={`M${String(x - 20)} ${String(y)}H${String(x)}`} kind={kinds[i] as LegKind} halo={false} />
          {i > 0 && <path d={`M${String(x)} ${String(y)}H${String(bus)}V${String(y0)}H${String(x + 26)}`} fill="none" strokeWidth={kinds[i] === 'live' ? 3.2 : 1.2} {...(kinds[i] !== 'live' && { strokeDasharray: '3 3' })} style={{ stroke: kinds[i] === 'live' ? 'var(--accent)' : 'var(--text-muted)', opacity: kinds[i] === 'live' ? 1 : 0.7 }} />}
          <circle cx={x} cy={y} r={4.2} strokeWidth={2} style={{ fill: kinds[i] === 'live' ? 'var(--accent)' : 'var(--bg-surface)', stroke: kinds[i] === 'live' ? 'var(--accent)' : 'var(--text-secondary)' }} />
        </g>
      ))}
      <circle cx={x + 26} cy={y0} r={4.2} style={{ fill: live >= 0 ? 'var(--accent)' : 'var(--text-secondary)' }} />
      <Wire d={`M${String(x + 26)} ${String(y0)}H${String(x + 60)}`} kind={live >= 0 ? 'live' : 'standby'} arrow halo={false} />
    </>
  )
}

function LaneNode({ y, l, w = 190, x = 12 }: { y: number; l: MiniLane; w?: number; x?: number }) {
  return (
    <div style={{ left: x, top: y - NH / 2, width: w, height: NH }} className={cn('absolute flex flex-col justify-center rounded-card px-2 text-data', l.kind === 'live' ? 'border-2 border-accent bg-surface' : 'border-[1.5px] border-dashed border-fg-2 bg-surface')}>
      <span className="flex items-center gap-1"><Chip className={l.kind === 'live' ? 'border-accent bg-accent text-on-state' : 'border-dashed border-fg-2 text-fg-2'}>{l.chip}</Chip><span className="ml-auto"><HealthDot health="OK" /></span></span>
      <span className="num truncate !text-[10.5px] font-semibold">{l.name}</span>
      <span className="truncate text-[10px] leading-3 text-fg-2">{l.sub}</span>
    </div>
  )
}

export function HaPair() {
  const y0 = 86, y1 = y0 + ROW
  return (
    <figure className="m-0">
      <figcaption className="mb-1 text-data font-semibold">Device HA pair (stage with two devices, level DEVICE)</figcaption>
      <div className="relative rounded-card border border-line bg-surface" style={{ width: 560, height: 230 }}>
        <LaneNode y={y0} l={{ name: 'MUX 01', sub: 'Transcode · The Gold Plaza', chip: 'MAIN DEVICE · ON AIR', kind: 'live' }} />
        <LaneNode y={y1} l={{ name: 'MUX 02', sub: 'Transcode · The Gold Plaza', chip: 'BACKUP DEVICE · STANDBY', kind: 'standby' }} />
        <div className="absolute flex flex-col items-center gap-0.5 text-center" style={{ left: 232, top: 8, width: 100 }}>
          <span className="section-label flex items-center gap-1 !text-[10px]"><span className="grid size-4 place-items-center rounded-full bg-fg-2 text-[10px] font-bold text-canvas">1</span>DEVICE HA</span>
          <StateTag g={{ stateText: 'OK', stateTone: 'ok', stateTitle: '' }} />
          <span className="text-[10.5px] font-bold">PAIR</span>
        </div>
        <ArrowRightLeft className="absolute size-3.5 text-fg-2" style={{ left: 262 + 18 - 7, top: y1 + 22 - 20 }} aria-hidden="true" />
        <svg width={560} height={230} className="pointer-events-none absolute top-0 left-0 overflow-visible" aria-hidden="true"><Defs />{bar(262, y0, [y0, y1], ['live', 'standby'])}<Wire d={`M202 ${String(y0)}H242`} kind="live" halo={false} /><Wire d={`M202 ${String(y1)}H242`} kind="standby" halo={false} /></svg>
        <div className="absolute rounded-card border border-line bg-canvas px-2 py-1 text-data" style={{ left: 370, top: y0 - 22, width: 170, height: 44 }}><span className="num block truncate !text-[10.5px] font-semibold">OUT SRT :26007</span><span className="text-[10px] text-fg-2">next stage (single input)</span></div>
        <p className="absolute right-3 bottom-2 left-3 m-0 text-[10.5px] leading-[14px] text-fg-2">Pair, pool and N:1 use the same selector. Active/active draws both legs thick (like a merge). A pool shows the spares as extra STANDBY rows and the counter “2 of 3 spares ready”.</p>
      </div>
    </figure>
  )
}

export function LoopThrough() {
  const y0 = 40
  return (
    <figure className="m-0">
      <figcaption className="mb-1 text-data font-semibold">Loop-through (not redundancy: a tap, no selector)</figcaption>
      <div className="relative rounded-card border border-line bg-surface" style={{ width: 560, height: 190 }}>
        <LaneNode y={y0} l={{ name: 'IN SRT :9000', sub: 'loop-through enabled', chip: 'INPUT · ON AIR', kind: 'live' }} w={170} />
        <div className="absolute rounded-card border border-line bg-canvas px-2 py-1 text-data" style={{ left: 250, top: y0 - 22, width: 140, height: 44 }}><span className="num block truncate !text-[10.5px] font-semibold">Transcode</span><span className="text-[10px] text-fg-2">Evening News</span></div>
        <div className="absolute rounded-card border border-dotted border-fg-2 bg-canvas px-2 py-1 text-data" style={{ left: 250, top: y0 + 62 - 22, width: 200, height: 44 }}><span className="num block truncate !text-[10.5px] font-semibold">OUT SRT :9000 · loop</span><span className="text-[10px] text-fg-2">passes the input on unchanged</span></div>
        <svg width={560} height={190} className="pointer-events-none absolute top-0 left-0 overflow-visible" aria-hidden="true"><Defs /><Wire d={`M182 ${String(y0)}H250`} kind="live" arrow halo={false} /><path d={`M200 ${String(y0)}V${String(y0 + 62)}H250`} fill="none" strokeWidth={1.6} strokeDasharray="1.5 5" strokeLinecap="round" style={{ stroke: 'var(--text-secondary)' }} /></svg>
        <span className="absolute" style={{ left: 120, top: y0 + 32 }}><Chip className="border-dotted border-fg-2 bg-surface text-fg-2" title="loop-through">LOOP-THROUGH</Chip></span>
        <p className="absolute right-3 bottom-2 left-3 m-0 text-[10.5px] leading-[14px] text-fg-2">A dotted tap with the word LOOP-THROUGH. It never gets a selector, a number or a state: its health is the health of the input it copies.</p>
      </div>
    </figure>
  )
}

export function SplicePill() {
  const y0 = 62
  return (
    <figure className="m-0">
      <figcaption className="mb-1 text-data font-semibold">Splice (ad insertion) while a group is on its backup</figcaption>
      <div className="relative rounded-card border border-line bg-surface" style={{ width: 560, height: 160 }}>
        <div className="absolute flex flex-col items-center gap-0.5 text-center" style={{ left: 40, top: 6, width: 160 }}>
          <span className="section-label flex items-center gap-1 !text-[10px]"><span className="grid size-4 place-items-center rounded-full bg-fg-2 text-[10px] font-bold text-canvas">1</span>INPUT TS</span>
          <StateTag g={{ stateText: 'ON BACKUP', stateTone: 'info', stateTitle: '' }} />
          <Chip className="border-accent/55 bg-accent/10 text-accent" title="A backup transition during a splice can interrupt the splice. A splice is not a failover">MAY INTERRUPT SPLICE</Chip>
        </div>
        <div className="absolute rounded-card border border-line bg-canvas px-2 py-1 text-data" style={{ left: 230, top: y0 + 8 - 22, width: 150, height: 44 }}><span className="num block truncate !text-[10.5px] font-semibold">Transcode</span><span className="text-[10px] text-fg-2">Evening News</span></div>
        <div className="absolute flex flex-col justify-center rounded-card border border-line bg-surface px-2 py-1 text-data" style={{ left: 410, top: y0 + 8 - 22, width: 140, height: 44 }}><span className="num block truncate !text-[10.5px] font-semibold">OUT UDP 239.10.1.5</span><span className="flex items-center gap-1"><Chip className="border-accent/55 bg-accent/10 text-accent">SPLICE · INSERTION</Chip></span></div>
        <svg width={560} height={160} className="pointer-events-none absolute top-0 left-0 overflow-visible" aria-hidden="true"><Defs /><Wire d={`M20 ${String(y0 + 8)}H230`} kind="live" arrow halo={false} /><Wire d={`M380 ${String(y0 + 8)}H410`} kind="live" arrow halo={false} /></svg>
        <p className="absolute right-3 bottom-2 left-3 m-0 text-[10.5px] leading-[14px] text-fg-2">The splice is a pill on the output block (an info tone, never a warning). The flag sits on the selector only while the group is away from its main.</p>
      </div>
    </figure>
  )
}
