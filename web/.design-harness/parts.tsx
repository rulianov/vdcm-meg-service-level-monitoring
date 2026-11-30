// Shared pieces of the three mockups: the product's tokens and tone classes, small tags, the look of a leg, wire styles.
import { Info } from 'lucide-react'
import type { ReactNode } from 'react'
import { HealthIcon } from '@/components/icons'
import type { HealthIconName } from '@/domain/health'
import { cn } from '@/lib/cn'
import type { GroupLegView, GroupTone, GroupView } from '@/features/path/groups'
import type { NodeVM } from './scene'

export const TONE_CLASS: Record<GroupTone, string> = {
  ok: 'tone-ok chip-tone',
  warning: 'tone-warning chip-tone',
  alarm: 'tone-alarm chip-tone',
  neutral: 'tone-unknown chip-tone border-dashed',
  info: 'border border-accent/55 bg-accent/10 text-fg',
}
const TONE_ICON: Record<Exclude<GroupTone, 'info'>, HealthIconName> = { ok: 'circle-check', warning: 'triangle-alert', alarm: 'octagon-x', neutral: 'circle-help' }

export function ToneIcon({ tone, size = 'size-3.5' }: { tone: GroupTone; size?: string }) {
  if (tone === 'info') return <Info className={cn(size, 'shrink-0 text-accent')} aria-hidden="true" />
  return <HealthIcon name={TONE_ICON[tone]} className={cn('tone-fg shrink-0', size)} />
}

/** A state in words and a shape, wrapping allowed (the product's GroupStateBadge never wraps). */
export function StateTag({ g, className, stack }: { g: Pick<GroupView, 'stateText' | 'stateTone' | 'stateTitle'>; className?: string; stack?: boolean }) {
  return (
    <span title={g.stateTitle} className={cn('inline-flex gap-1 rounded-chip px-1.5 py-px text-[10.5px] leading-[13px] font-semibold', stack ? 'max-w-[84px] flex-col items-center !px-1' : 'items-start', TONE_CLASS[g.stateTone], className)}>
      <span className="mt-px"><ToneIcon tone={g.stateTone} size="size-3" /></span>
      <span>{g.stateText}</span>
    </span>
  )
}

export function HealthTag({ health }: { health: string }) {
  const tone: GroupTone = health === 'OK' ? 'ok' : health === 'WARNING' ? 'warning' : health === 'ALARM' ? 'alarm' : 'neutral'
  return (
    <span className={cn('inline-flex items-center gap-1 rounded-chip px-1.5 py-px text-[11px] leading-4 font-semibold', TONE_CLASS[tone])}>
      <ToneIcon tone={tone} />
      {health}
    </span>
  )
}

/** The look of a leg: what its wire and tile show. Never colour alone: the word and the line style say the same. */
export type LegKind = 'live' | 'standby' | 'idle' | 'lost' | 'lostlive' | 'off' | 'virtual'
export function legKind(l: GroupLegView): LegKind {
  if (l.virtual) return 'virtual'
  if (l.notInUse) return 'off'
  if (l.carrying && l.health === 'lost') return l.status.tone === 'alarm' ? 'lostlive' : 'lost'
  if (l.carrying) return 'live'
  if (l.health === 'lost') return l.status.tone === 'alarm' ? 'lostlive' : 'lost'
  if (l.idle) return 'idle'
  return 'standby'
}
export const KIND_WORD: Record<LegKind, string> = { live: 'ON AIR', standby: 'STANDBY', idle: 'IDLE', lost: 'LOST', lostlive: 'LOST', off: 'NOT IN USE', virtual: 'NO INPUT' }

export const WIRE: Record<LegKind, { stroke: string; w: number; dash?: string; op: number }> = {
  live: { stroke: 'var(--accent)', w: 3.2, op: 1 },
  standby: { stroke: 'var(--text-secondary)', w: 1.8, dash: '6 5', op: 0.85 },
  idle: { stroke: 'var(--text-secondary)', w: 1.6, dash: '1.5 5', op: 0.8 },
  lost: { stroke: 'var(--state-warning)', w: 2.2, dash: '4 4', op: 1 },
  lostlive: { stroke: 'var(--state-alarm)', w: 3, dash: '4 4', op: 1 },
  off: { stroke: 'var(--text-muted)', w: 1.4, dash: '1.5 5', op: 0.7 },
  virtual: { stroke: 'var(--text-muted)', w: 1.4, dash: '1.5 5', op: 0.7 },
}

export function Wire({ d, kind, arrow, halo = true }: { d: string; kind: LegKind; arrow?: boolean; halo?: boolean }) {
  const s = WIRE[kind]
  return (
    <g>
      {halo && <path d={d} fill="none" strokeWidth={s.w + 4} style={{ stroke: 'var(--bg-canvas)' }} />}
      <path
        d={d}
        fill="none"
        strokeLinecap="round"
        strokeLinejoin="round"
        strokeWidth={s.w}
        {...(s.dash && { strokeDasharray: s.dash })}
        {...(arrow && { markerEnd: `url(#arr-${kind === 'live' ? 'live' : 'dim'})` })}
        style={{ stroke: s.stroke, opacity: s.op }}
      />
    </g>
  )
}

export function Defs() {
  return (
    <defs>
      <marker id="arr-live" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto"><path d="M0 1l9 4-9 4z" style={{ fill: 'var(--accent)' }} /></marker>
      <marker id="arr-dim" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto"><path d="M0 1l9 4-9 4z" style={{ fill: 'var(--text-secondary)' }} /></marker>
    </defs>
  )
}

/** The words of a failover rule, from the policy the device reports (never invented). */
export function ruleLines(g: GroupView, p: { delayMainToBackupS?: number; delayBackupToMainS?: number; mode?: string }): string[] {
  if (g.selection === 'merge') return ['every leg carries', 'no switch']
  const out: string[] = []
  const d1 = p.delayMainToBackupS
  const d2 = p.delayBackupToMainS
  const m = (p.mode ?? '').toLowerCase()
  if (g.level === 'svc_alternate' || g.level === 'out_alternate') {
    if (m === '' ) return ['program switch']
  }
  out.push(d1 !== undefined ? `lost: switch after ${String(d1)} s` : 'lost: switch')
  if (m === 'revertive' || m === 'mixed') out.push(d2 !== undefined ? `back to main after ${String(d2)} s` : 'returns to main')
  else if (m === 'nonrevertive') out.push('returns by hand only')
  else if (m === 'floating') out.push('no auto return')
  return out
}

export function modeWord(g: GroupView): string {
  if (g.selection === 'merge') return 'ALL CARRY'
  const m = g.modeText.split(' · ')
  return (m[0] ?? '').toUpperCase()
}
export function activationNote(g: GroupView): string {
  return g.modeText.toLowerCase().includes('auto') ? 'activation Auto' : ''
}

export function Block({ n, className, style }: { n: NodeVM; className?: string; style?: React.CSSProperties }) {
  const cv = n.kind === 'input' ? '--flow-input' : n.kind === 'block' ? '--flow-block' : '--flow-output'
  return (
    <div
      style={{ ['--c' as string]: `var(${cv})`, ...style }}
      className={cn('absolute flex flex-col justify-center gap-0.5 overflow-hidden rounded-card border border-line bg-surface py-1 pr-1.5 pl-[11px] text-data shadow-raised', className)}
    >
      <span aria-hidden="true" className="absolute inset-y-0 left-0 w-1.5 bg-[var(--c)]" />
      <span className="num truncate !text-[10.5px] font-semibold" title={n.title}>{n.title}</span>
      <span className="flex items-center gap-1">
        <span className="num min-w-0 flex-1 truncate !text-[10.5px] text-fg-2" title={n.sub}>{n.sub || '\u00a0'}</span>
        <HealthDot health={n.health} />
      </span>
    </div>
  )
}

export function HealthDot({ health }: { health: string }) {
  const tone: GroupTone = health === 'OK' ? 'ok' : health === 'WARNING' ? 'warning' : health === 'ALARM' ? 'alarm' : 'neutral'
  return <span title={health} className="shrink-0"><ToneIcon tone={tone} size="size-4" /></span>
}

export function Chip({ children, className, title }: { children: ReactNode; className?: string; title?: string }) {
  return (
    <span title={title} className={cn('inline-flex h-[18px] shrink-0 items-center rounded-chip border px-1.5 text-[10.5px] leading-none font-semibold whitespace-nowrap', className)}>
      {children}
    </span>
  )
}

export function roleChipClass(k: LegKind): string {
  switch (k) {
    case 'live': return 'border-accent bg-accent text-on-state'
    case 'lostlive': return 'border-state-alarm bg-state-alarm text-on-state'
    case 'lost': return 'border-state-warning text-fg'
    default: return 'border-dashed border-fg-2 text-fg-2'
  }
}

export const tileBorder = (k: LegKind): string =>
  k === 'live' ? 'border-2 border-accent bg-surface'
  : k === 'lostlive' ? 'border-2 border-state-alarm bg-surface'
  : k === 'lost' ? 'border-[1.5px] border-dashed border-state-warning bg-surface'
  : k === 'off' || k === 'virtual' ? 'border border-dotted border-fg-2 bg-canvas opacity-75'
  : 'border-[1.5px] border-dashed border-fg-2 bg-surface'

export const roleShort = (l: GroupLegView): string => (l.role === 'virtual' ? 'VIRTUAL' : l.roleLabel)
