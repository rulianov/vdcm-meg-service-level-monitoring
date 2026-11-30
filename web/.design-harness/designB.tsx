// Design B: "stacked redundancy slots". A protected element is ONE slot: the main as the primary tile, every backup as a compact tile stacked
// directly under it, all inside one bracket whose header says level, mode and state in words, and whose one-line summary says what is on air
// and what is ready. A nested group is a slot inside the slot of the leg it protects. A slot has one exit wire into the next block.
import { ArrowLeft } from 'lucide-react'
import { cn } from '@/lib/cn'
import { Block, Chip, HealthDot, KIND_WORD, StateTag, legKind, modeWord, roleChipClass, roleShort, ruleLines, tileBorder, type LegKind } from './parts'
import { SHORT_LEVEL, type LaneVM, type PVM, type Scene } from './scene'
import { Strip } from './designA'

const TILE_W = 172, PRI_H = 58, SEC_H = 56, HDR = 46, SLOT_PAD = 8, UP_W = 120, NODE_W = 110, OUT_W = 130, NH = 50

function summaryLine(p: PVM): string {
  const g = p.g
  const standby = p.lanes.filter((l) => !l.leg.carrying && !l.processed || (l.processed && !l.leg.carrying))
  const ready = p.lanes.filter((l) => !l.leg.carrying && l.leg.role === 'backup' && l.leg.health !== 'lost' && !l.leg.notInUse).length
  const alts = p.lanes.filter((l) => l.leg.role === 'alternate' || l.leg.role === 'virtual').length
  const on = p.lanes.filter((l) => l.leg.carrying)
  if (g.selection === 'merge') return `All ${String(p.lanes.length)} legs carry${p.lanes.some((l) => l.leg.health === 'lost') ? ' · one lost' : ''}`
  if (g.stateKind === 'both_lost') return 'No healthy leg'
  if (g.stateKind === 'switched') return `Alternate on air: ${on[0]?.leg.roleLabel.toLowerCase() ?? ''}`
  if (p.lanes.every((l) => l.leg.notInUse)) return 'Not in use: this alternate is not on air'
  void standby
  const who = on.map((l) => l.leg.roleLabel.toLowerCase()).join(' + ') || 'nothing'
  const w = `${who[0]?.toUpperCase() ?? ''}${who.slice(1)} on air`
  const n = p.lanes.filter((l) => l.leg.role === 'backup').length
  if (n === 0 && alts > 0) return `${w} · ${String(alts)} alternate${alts === 1 ? '' : 's'} (program switch)`
  return `${w} · ${ready === 0 ? 'NO backup ready' : `${String(ready)} of ${String(n)} ${n === 1 ? 'backup' : 'backups'} ready`}`
}

/** Distance of the exit wire of a slot from its top: the centre of the primary tile. */
function exitY(p: PVM): number {
  const first = p.lanes[0]
  return 2 + SLOT_PAD + HDR + 6 + (first?.nested ? exitY(first.nested) : PRI_H / 2)
}

function Tile({ l, primary, from }: { l: LaneVM; primary: boolean; from?: string }) {
  const kd = legKind(l.leg)
  const external = l.sender !== undefined
  return (
    <div style={{ width: TILE_W, height: primary ? PRI_H : SEC_H }} className={cn('relative flex shrink-0 flex-col justify-between rounded-card px-2 py-1 text-data', tileBorder(kd))}>
      <span className="flex items-center gap-1">
        <Chip className={roleChipClass(kd)}>{roleShort(l.leg)} · {KIND_WORD[kd]}</Chip>
        <span className="ml-auto"><HealthDot health={kd === 'lost' || kd === 'lostlive' ? 'WARNING' : l.health} /></span>
      </span>
      <span className="num truncate !text-[10.5px] font-semibold" title={l.title}>{l.processed ? 'processed output of the block' : l.title}</span>
      {(external || from) && (
        <span className="flex items-center gap-1 text-[10.5px] leading-3 text-fg-2" title={external ? `${l.sender?.device ?? ''} · ${l.sender?.output ?? ''}` : from}>
          <ArrowLeft className="size-3 shrink-0" aria-hidden="true" />
          <span className="min-w-0 flex-1 truncate">{external ? <><b className="font-semibold text-fg">{l.sender?.device}</b> · {l.sender?.programme}</> : from}</span>
          {l.leg.fallback && <Chip className="border-state-warning text-fg">FALLBACK</Chip>}
        </span>
      )}
      {!external && !from && !l.processed && <span className="truncate text-[10.5px] leading-3 text-fg-2">{l.sub}</span>}
    </div>
  )
}

function Slot({ p, scene, from }: { p: PVM; scene: Scene; from?: string }) {
  const g = p.g
  const border = g.tone === 'alarm' ? 'border-state-alarm' : g.tone === 'warning' ? 'border-state-warning' : g.tone === 'info' ? 'border-accent' : 'border-fg-2'
  const compact = scene.all.length === 1 && g.simple && p.lanes.length <= 2
  const rules = ruleLines(g, p.stored.policy).join(' · ')
  return (
    <div role="group" aria-label={g.sentence} style={{ padding: SLOT_PAD }} className={cn('flex shrink-0 flex-col gap-1.5 rounded-card border-2 bg-raised', border, g.tone === 'neutral' && 'border-dashed')}>
      <div style={{ height: HDR }} className="flex flex-col justify-center gap-1">
        <span className="flex items-center gap-1.5">
          {!compact && <span className="grid size-4 shrink-0 place-items-center rounded-full bg-fg-2 text-[10px] font-bold text-canvas">{p.no}</span>}
          <span className="section-label !text-[10px]">{SHORT_LEVEL[g.level]}</span>
          <span className="text-[10.5px] font-bold tracking-wide">{modeWord(g)}</span>
          <span className="ml-auto"><StateTag g={g} /></span>
        </span>
        <span className="truncate text-[11px] leading-[14px] font-semibold" title={summaryLine(p)}>{summaryLine(p)}</span>
      </div>
      {p.lanes.map((l, i) =>
        l.nested ? (
          <div key={l.leg.pos}>
            {i > 0 && <div className="section-label mb-1 !text-[10px]">{l.leg.roleLabel} · {p.stored.legs[l.leg.pos]?.name ?? l.leg.label}</div>}
            <Slot p={l.nested} scene={scene} {...(i === 0 && from ? { from } : {})} />
          </div>
        ) : (
          <Tile key={l.leg.pos} l={l} primary={i === 0} {...(i === 0 && from ? { from } : {})} />
        ),
      )}
      <div className="px-0.5 pt-0.5 text-[10px] leading-3 text-fg-2">{rules}</div>
    </div>
  )
}

function Conn({ kind, y, w = 26 }: { kind: LegKind; y: number; w?: number }) {
  const live = kind === 'live' || kind === 'lostlive'
  return (
    <svg width={w} height={10} style={{ marginTop: y - 5 }} className="shrink-0 overflow-visible" aria-hidden="true">
      <path d={`M0 5H${String(w - 6)}`} fill="none" strokeWidth={live ? 3.2 : 1.8} {...(!live && { strokeDasharray: '6 5' })} style={{ stroke: live ? 'var(--accent)' : 'var(--text-secondary)' }} />
      <path d={`M${String(w - 9)} 1l8 4-8 4z`} style={{ fill: live ? 'var(--accent)' : 'var(--text-secondary)' }} />
    </svg>
  )
}

export function DesignB({ scene }: { scene: Scene }) {
  const inEx = scene.input ? exitY(scene.input) : NH / 2
  const outEx = scene.out ? exitY(scene.out) : NH / 2
  const Y = Math.max(inEx, outEx, 30)
  const live = (p?: PVM): LegKind => (p ? (p.lanes.map((l) => legKind(l.leg)).find((k) => k === 'live' || k === 'lostlive') ?? 'standby') : 'live')
  const inKind = live(scene.input)
  const outKind = scene.out ? live(scene.out) : inKind
  const mainFrom = scene.up ? `${scene.up.device} · ${scene.up.nodes[scene.up.nodes.length - 1]?.title ?? ''}` : undefined
  const upN = scene.up?.nodes ?? []
  return (
    <div className="flex flex-col gap-3">
      <Strip scene={scene} />
      <div className="flex items-start gap-0">
        {scene.up && (
          <>
            <section className="shrink-0 rounded-card border-2 border-fg-2 bg-surface" style={{ marginTop: 0 }}>
              <header className="flex h-[34px] items-center gap-1.5 px-3">
                <span className="font-semibold text-accent">{scene.up.device}</span>
                <span className="ml-auto"><HealthDot health={scene.up.health} /></span>
              </header>
              <div className="flex items-start gap-0 border-t border-line bg-canvas px-3 pb-3" style={{ paddingTop: Y + 8 - 34 - NH / 2 }}>
                {upN.map((n, i) => (
                  <div key={n.title} className="flex items-start">
                    <div className="relative shrink-0" style={{ width: UP_W, height: NH }}><Block n={n} style={{ left: 0, top: 0, width: UP_W, height: NH }} /></div>
                    {i < upN.length - 1 && <Conn kind="live" y={NH / 2} w={14} />}
                  </div>
                ))}
              </div>
            </section>
            <div className="relative shrink-0" style={{ width: 58 }}>
              <svg width={58} height={10} style={{ marginTop: Y + 8 + 1 - 5 }} className="overflow-visible" aria-hidden="true"><path d="M0 5H52" fill="none" strokeWidth={3.2} style={{ stroke: 'var(--accent)' }} /><path d="M49 1l8 4-8 4z" style={{ fill: 'var(--accent)' }} /></svg>
              <span className="num absolute left-1/2 z-[3] inline-flex h-[20px] -translate-x-1/2 items-center rounded-chip border border-line bg-surface px-1 !text-[10px] font-semibold whitespace-nowrap" style={{ top: Y + 8 - 9 }}>{scene.up.wire}</span>
            </div>
          </>
        )}
        <section className="flex shrink-0 flex-col rounded-card border-2 border-fg-2 bg-surface">
          <header className="flex h-[34px] items-center gap-1.5 px-3">
            <span className="font-semibold text-accent">{scene.device}</span>
            <span className="ml-auto"><HealthDot health={scene.deviceHealth} /></span>
          </header>
          <div className="flex items-start gap-0 border-t border-line bg-canvas p-2.5" style={{ backgroundImage: 'radial-gradient(circle at 1px 1px, color-mix(in srgb, var(--text-muted) 30%, transparent) 1px, transparent 1.4px)', backgroundSize: '22px 22px' }}>
            <div style={{ marginTop: Y - inEx }} className="shrink-0">
              {scene.input ? <Slot p={scene.input} scene={scene} {...(mainFrom ? { from: mainFrom } : {})} /> : scene.plainInput && <div className="relative" style={{ width: 160, height: NH }}><Block n={scene.plainInput} style={{ left: 0, top: 0, width: 160, height: NH }} /></div>}
            </div>
            <Conn kind={inKind} y={Y} />
            {scene.blocks.map((b) => (
              <div key={b.title} className="flex items-start">
                <div className="relative shrink-0" style={{ width: NODE_W, height: NH, marginTop: Y - NH / 2 }}><Block n={b} style={{ left: 0, top: 0, width: NODE_W, height: NH }} /></div>
                <Conn kind={inKind} y={Y} />
              </div>
            ))}
            {scene.out && (
              <div className="flex items-start">
                <div style={{ marginTop: Y - outEx }}><Slot p={scene.out} scene={scene} from={`${scene.blocks[0]?.title ?? 'block'} · ${scene.blocks[0]?.sub ?? ''}`} /></div>
                <Conn kind={outKind} y={Y} />
              </div>
            )}
            {scene.outputs[0] && <div className="relative shrink-0" style={{ width: OUT_W, height: NH, marginTop: Y - NH / 2 }}><Block n={scene.outputs[0]} style={{ left: 0, top: 0, width: OUT_W, height: NH }} /></div>}
          </div>
        </section>
      </div>
    </div>
  )
}
