// THROWAWAY mockups of the PID list (docs/DESIGN_PID_LIST.md). Static markup that copies the classes of the product's
// NodeShell / CompactNode tile, the Members table, the Selected block panel and the Drawer (the "Why?" window), on the real tokens.
//   /pid.html?view=icons|window &variant=clean|alarm|mpts|bitrate|states &theme=dark|light
import '@fontsource-variable/inter'
import '@fontsource-variable/jetbrains-mono'
import './harness.css'
import { createRoot } from 'react-dom/client'
import { ChevronDown, ChevronRight, ListTree, Lock, LockOpen, RefreshCw, Search, TriangleAlert, X } from 'lucide-react'
import type { CSSProperties, ReactNode } from 'react'
import { cn } from '@/lib/cn'
import { Button } from '@/components/ui/Button'
import { EmptyState } from '@/components/ui/EmptyState'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { StateBadge } from '@/components/ui/StateBadge'
import { Chip, HealthDot } from '@/features/path/redundancy/parts'

const q = new URLSearchParams(window.location.search)
const theme = q.get('theme') ?? 'dark'
document.documentElement.setAttribute('data-theme', theme)
const view = q.get('view') ?? 'window'
const variant = q.get('variant') ?? 'clean'

// ------------------------------------------------------------------------------------------------ data (illustrative)
type Scr = 'clear' | 'scrambled' | 'descrambled'
interface Row {
  pid: number
  roles: string[]
  type?: string
  lang?: string
  scr?: Scr
  note?: ReactNode
  alarm?: { name: string; sev: 'major' | 'minor' | 'critical'; since: string }
  br?: [number, number, number, number]
}
interface Prog {
  sid: number
  name: string
  pmt: number
  pcr: number
  rows: Row[]
  open: boolean
}
const hex = (n: number) => `0x${n.toString(16).toUpperCase().padStart(4, '0')}`

const ULTRA: Prog = {
  sid: 1,
  name: 'ULTRA Champions League',
  pmt: 480,
  pcr: 481,
  open: true,
  rows: [
    { pid: 480, roles: ['PMT'], scr: 'clear', br: [0.002, 0.002, 0.002, 0.003] },
    { pid: 201, roles: ['AUDIO'], type: '0x81 DolbyDigital audio', lang: 'eng', scr: 'clear', br: [0.192, 0.192, 0.188, 0.196] },
    { pid: 202, roles: ['AUDIO'], type: '0x81 DolbyDigital audio', lang: 'spa', scr: 'clear', br: [0.192, 0.192, 0.188, 0.196] },
    { pid: 481, roles: ['PCR', 'VIDEO'], type: '0x02 MPEG-2 video', scr: 'clear', br: [11.223, 10.644, 7.912, 12.371] },
  ],
}
const ULTRA_ALARM: Prog = {
  ...ULTRA,
  rows: ULTRA.rows.map((r) => (r.pid === 481 ? { ...r, alarm: { name: 'CC Error', sev: 'major' as const, since: '11:21' } } : r)),
}
const prog = (sid: number, name: string, pmt: number, pcr: number, rows: Row[], open = false): Prog => ({ sid, name, pmt, pcr, rows: [{ pid: pmt, roles: ['PMT'], scr: 'clear', br: [0.002, 0.002, 0.002, 0.003] }, ...rows], open })
const MPTS: Prog[] = [
  prog(1, 'ESPORT', 480, 481, [
    { pid: 201, roles: ['AUDIO'], type: '0x0F AAC audio (ADTS)', lang: 'eng', scr: 'scrambled', note: 'ECM 188 · CA 143', br: [0.128, 0.128, 0.124, 0.131] },
    { pid: 481, roles: ['PCR', 'VIDEO'], type: '0x1B H.264 video', scr: 'scrambled', note: 'ECM 178 · CA 143', br: [8.412, 8.206, 6.113, 9.871] },
  ], true),
  prog(2, 'Election', 490, 491, [
    { pid: 211, roles: ['AUDIO'], type: '0x04 MPEG-2 Layer 2 audio', lang: 'eng', scr: 'clear' },
    { pid: 491, roles: ['PCR', 'VIDEO'], type: '0x02 MPEG-2 video', scr: 'clear', alarm: { name: 'PTS Discontinuity', sev: 'minor', since: '11:34' } },
    { pid: 492, roles: ['DATA'], type: '0x86 SCTE-35', scr: 'clear' },
  ], true),
  prog(3, 'Jackpot', 500, 501, [{ pid: 501, roles: ['PCR', 'VIDEO'], type: '0x24 HEVC video', scr: 'clear' }, { pid: 221, roles: ['AUDIO'], type: '0x81 DolbyDigital audio', lang: 'eng', scr: 'clear' }]),
  prog(4, 'FIESTA', 510, 511, [{ pid: 511, roles: ['PCR', 'VIDEO'], type: '0x1B H.264 video', scr: 'clear' }, { pid: 231, roles: ['AUDIO'], type: '0x03 MPEG-1 audio', lang: 'por', scr: 'clear' }]),
  prog(5, 'NHX HD', 520, 521, [{ pid: 521, roles: ['PCR', 'VIDEO'], type: '0x1B H.264 video', scr: 'clear' }]),
  prog(6, 'Halcyon Channel', 530, 531, [{ pid: 531, roles: ['PCR', 'VIDEO'], type: '0x02 MPEG-2 video', scr: 'descrambled' }]),
]

// ------------------------------------------------------------------------------------------------ pieces
const SEV_TONE = { critical: 'tone-critical', major: 'tone-major', minor: 'tone-minor' } as const

function AlarmChip({ a }: { a: NonNullable<Row['alarm']> }) {
  return (
    <span
      title={`${a.name} is open on this input and names this PID (since ${a.since})`}
      className={cn('chip-tone inline-flex items-center gap-1 rounded-chip px-1.5 py-px text-data font-semibold whitespace-nowrap', SEV_TONE[a.sev])}
    >
      <TriangleAlert className="tone-fg size-3.5 shrink-0" aria-hidden="true" />
      {a.name}
      <span className="font-normal text-fg-2">{a.sev.toUpperCase()}</span>
    </span>
  )
}

function Scrambled({ s }: { s: Scr | undefined }) {
  if (s === 'scrambled')
    return (
      <span className="inline-flex items-center gap-1">
        <Lock className="size-3.5 text-flow-lock" aria-hidden="true" /> scrambled
      </span>
    )
  if (s === 'descrambled')
    return (
      <span className="inline-flex items-center gap-1">
        <LockOpen className="size-3.5 text-flow-clear" aria-hidden="true" /> descrambled
      </span>
    )
  return <span className="text-fg-2">clear</span>
}

const Mbps = (n: number) => n.toFixed(3)
function Bar({ r, max }: { r: [number, number, number, number]; max: number }) {
  const w = (x: number) => `${String(Math.min(100, (x / max) * 100))}%`
  return (
    <span aria-hidden="true" className="relative block h-2 w-full rounded-chip bg-line">
      <span className="absolute inset-y-0 rounded-chip bg-fg-2/40" style={{ left: w(r[2]), width: `calc(${w(r[3])} - ${w(r[2])})` }} />
      <span className="absolute inset-y-0 left-0 rounded-chip bg-accent" style={{ width: w(r[0]) }} />
      <span className="absolute -inset-y-px w-px bg-fg" style={{ left: w(r[1]) }} />
    </span>
  )
}

function PidTable({ progs, bitrate = false, many = false }: { progs: Prog[]; bitrate?: boolean; many?: boolean }) {
  const max = Math.max(...progs.flatMap((p) => p.rows.map((r) => r.br?.[3] ?? 0)), 0.001)
  const head = ['PID', 'Role', 'Type', 'Lang', 'Scrambled', ...(bitrate ? ['Current', 'Avg', 'Min', 'Max', ''] : []), 'Notes']
  const cols = head.length
  return (
    <div className="overflow-hidden rounded-card border border-line bg-surface">
      <table className="w-full border-collapse text-left text-data">
        <caption className="sr-only">PIDs of the input, by programme</caption>
        <thead>
          <tr className="border-b border-line">
            {head.map((h, i) => (
              <th key={`${h}${String(i)}`} scope="col" className={cn('section-label px-2.5 py-1.5 font-medium', bitrate && i >= 5 && i <= 8 && 'text-right', bitrate && i === 9 && 'min-w-[120px]')}>
                {h}
                {bitrate && i >= 5 && i <= 8 && <span className="sr-only"> in megabits per second</span>}
              </th>
            ))}
          </tr>
        </thead>
        {progs.map((p) => {
          const problems = p.rows.filter((r) => r.alarm).length
          return (
            <tbody key={p.sid} className="border-t border-line first:border-t-0">
              <tr className="bg-canvas">
                <th scope="rowgroup" colSpan={cols} className="px-2.5 py-1 text-left font-normal">
                  <button type="button" aria-expanded={p.open} className="flex w-full items-center gap-2 rounded-chip py-0.5 text-left hover:text-fg">
                    {p.open ? <ChevronDown className="size-4 shrink-0 text-fg-2" aria-hidden="true" /> : <ChevronRight className="size-4 shrink-0 text-fg-2" aria-hidden="true" />}
                    <span className="font-semibold">{p.name}</span>
                    <span className="num text-fg-2">SID {p.sid}</span>
                    <Chip className="num border-line font-normal text-fg-2">PMT {p.pmt}</Chip>
                    <Chip className="num border-line font-normal text-fg-2">PCR {p.pcr}</Chip>
                    <span className="text-fg-2">{p.rows.length} PIDs</span>
                    {problems > 0 && (
                      <span className="chip-tone tone-major ml-auto inline-flex items-center gap-1 rounded-chip px-1.5 py-px font-semibold">
                        <TriangleAlert className="tone-fg size-3.5" aria-hidden="true" />
                        {problems} alarm
                      </span>
                    )}
                  </button>
                </th>
              </tr>
              {p.open &&
                p.rows.map((r) => (
                  <tr
                    key={r.pid + r.roles.join()}
                    data-flagged={r.alarm ? 'true' : undefined}
                    className={cn('border-t border-line', r.alarm && 'bg-[color-mix(in_srgb,var(--sev-major)_9%,transparent)] shadow-[inset_3px_0_0_var(--sev-major)]')}
                  >
                    <th scope="row" className="num px-2.5 py-1 text-left font-semibold whitespace-nowrap">
                      {r.pid} <span className="font-normal text-fg-2">{hex(r.pid)}</span>
                    </th>
                    <td className="px-2.5 py-1">
                      <span className="flex gap-1">
                        {r.roles.map((x) => (
                          <span key={x} className="section-label rounded-chip border border-line px-1 !text-[10px] !text-fg">
                            {x}
                          </span>
                        ))}
                      </span>
                    </td>
                    <td className="num px-2.5 py-1 whitespace-nowrap">{r.type ?? <span className="text-fg-2">section table</span>}</td>
                    <td className="num px-2.5 py-1">{r.lang ?? <span className="text-fg-2">–</span>}</td>
                    <td className="px-2.5 py-1 whitespace-nowrap">
                      <Scrambled s={r.scr} />
                    </td>
                    {bitrate && (
                      <>
                        {[0, 1, 2, 3].map((i) => (
                          <td key={i} className={cn('num px-2.5 py-1 text-right', i === 0 ? 'font-semibold' : 'text-fg-2')}>
                            {r.br ? Mbps(r.br[i as 0]) : '–'}
                          </td>
                        ))}
                        <td style={{ minWidth: 120, width: 120 }} className="px-2.5 py-1">{r.br && <Bar r={r.br} max={max} />}</td>
                      </>
                    )}
                    <td className="px-2.5 py-1 text-fg-2">
                      {r.alarm ? <AlarmChip a={r.alarm} /> : r.note}
                    </td>
                  </tr>
                ))}
            </tbody>
          )
        })}
      </table>
      {many && null}
    </div>
  )
}

function TsLevel({ unref, emm }: { unref: number[]; emm: { pid: number; ca: number }[] }) {
  return (
    <section aria-label="Transport stream level PIDs" className="flex flex-col gap-1 text-data">
      <dl className="grid grid-cols-[10rem_1fr] gap-x-4 gap-y-1 rounded-card border border-line bg-surface px-3 py-2">
        <dt className="text-fg-2">Unreferenced PIDs</dt>
        <dd className="num">{unref.length === 0 ? <span className="font-sans text-fg-2">None available</span> : unref.map((p) => `${String(p)} ${hex(p)}`).join('   ')}</dd>
        <dt className="text-fg-2">EMM PIDs</dt>
        <dd className="num">{emm.length === 0 ? <span className="font-sans text-fg-2">None available</span> : emm.map((e) => `${String(e.pid)} ${hex(e.pid)}  CA ${String(e.ca)} ${hex(e.ca)}`).join('   ')}</dd>
      </dl>
    </section>
  )
}

function Toolbar({ ago = '4 s ago', filter = false, bitrate = false, dev = 'xCoder 03' }: { ago?: string; filter?: boolean; bitrate?: boolean; dev?: string }) {
  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-2 text-data">
      <span className="text-fg-2">
        Read from <span className="font-semibold text-fg">{dev}</span> at <span className="num">11:38:12</span> ({ago}). Live from the device, not stored.
      </span>
      {filter && (
        <span className="flex min-h-7 items-center gap-1.5 rounded-chip border border-line bg-surface px-2 text-fg-2">
          <Search className="size-3.5" aria-hidden="true" /> Filter PID, type, language
        </span>
      )}
      {filter && <span className="rounded-chip border border-line px-2 py-0.5 font-medium">Problems only</span>}
      {filter && <span className="rounded-chip border border-line px-2 py-0.5 font-medium">Scrambled</span>}
      <span className="ml-auto flex items-center gap-2">
        {bitrate && <span className="text-fg-2">Mbps since the device's last bit rate reset</span>}
        {filter && <Button variant="ghost" className="min-h-7">Expand all</Button>}
        <Button variant="secondary" className="min-h-7 px-2"><RefreshCw className="size-3.5" aria-hidden="true" /> Refresh</Button>
      </span>
    </div>
  )
}

function AlarmBanner({ children }: { children: ReactNode }) {
  return (
    <p role="status" className="chip-tone tone-major flex items-start gap-2 rounded-card px-3 py-2 text-data">
      <TriangleAlert className="tone-fg mt-px size-4 shrink-0" aria-hidden="true" />
      <span>{children}</span>
    </p>
  )
}

// ------------------------------------------------------------------------------------------------ the shell of the Drawer ("Why?")
function Shell({ title, description, titleExtra, children, footer, width = '44rem', className }: { title: string; description?: string; titleExtra?: ReactNode; children: ReactNode; footer?: ReactNode; width?: string; className?: string }) {
  return (
    <div className={cn('flex min-h-0 flex-col border-l border-line bg-raised text-fg shadow-raised', className)} style={{ width }}>
      <header className="flex items-start gap-3 border-b border-line px-4 py-3">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <h2 className="text-title font-semibold">{title}</h2>
            {titleExtra}
          </div>
          {description && <p className="num mt-0.5 !text-[12px] text-fg-2">{description}</p>}
        </div>
        <span aria-label="Close" className="rounded-chip p-1 text-fg-2">
          <X className="size-4" aria-hidden="true" />
        </span>
      </header>
      <div className="min-h-0 flex-1 overflow-y-auto px-4 py-3">{children}</div>
      <footer className="flex items-center justify-between gap-2 border-t border-line px-4 py-3 text-data text-fg-2">
        <span>{footer}</span>
        <Button>Close</Button>
      </footer>
    </div>
  )
}
const LIVE = <Chip className="border-state-ok font-semibold text-fg">LIVE</Chip>
const DESC = 'xCoder 03 · ULTRA Champions League (1) · ON ID 1, TS ID 1 · RTP 233.31.1.11:50000'

// ------------------------------------------------------------------------------------------------ the tile (copy of NodeShell / CompactNode)
type TileState = 'default' | 'hover' | 'focus' | 'disabled' | 'alarm' | 'none'
function Tile({ kind, title, param, health = 'OK', state, tip, width = 176 }: { kind: 'input' | 'output'; title: string; param: string; health?: string; state: TileState; tip?: ReactNode; width?: number }) {
  const label = kind === 'input' ? 'PID list of input' : 'PID list of output'
  return (
    <div className="relative" style={{ width, height: 46 }}>
      <button
        type="button"
        style={{ '--c': kind === 'input' ? 'var(--flow-input)' : 'var(--flow-output)' } as CSSProperties}
        className="relative flex h-full w-full flex-col justify-center gap-0.5 overflow-hidden rounded-card border border-line bg-surface py-1 pr-1.5 pl-[11px] text-left text-data shadow-raised"
      >
        <span aria-hidden="true" className="absolute inset-y-0 left-0 w-1.5 bg-[var(--c)]" />
        <span className={cn('num truncate !text-[10.5px] font-semibold', state !== 'none' && 'pr-6')}>{title}</span>
        <span className="flex items-center gap-1">
          <span className="num min-w-0 flex-1 truncate !text-[10.5px] text-fg-2">{param}</span>
          <HealthDot health={health} />
        </span>
      </button>
      {state !== 'none' && (
        <span className="absolute top-[3px] right-[3px] z-[2]">
          <span
            role="button"
            aria-label={`${label} ${title}`}
            aria-disabled={state === 'disabled' || undefined}
            className={cn(
              'relative grid size-6 place-items-center rounded-chip border border-transparent',
              state === 'disabled' ? 'text-fg-muted' : 'text-fg-2',
              state === 'hover' && 'border-line bg-raised text-fg',
              state === 'focus' && 'bg-raised text-fg ring-2 ring-accent',
            )}
          >
            <ListTree className="size-3.5" aria-hidden="true" strokeWidth={state === 'disabled' ? 1.5 : 2} />
            {state === 'alarm' && <span className="absolute -top-px -right-px size-2 rounded-full border border-surface bg-state-alarm" />}
          </span>
          {tip && (
            <span role="tooltip" className="absolute top-[47px] right-0 z-10 w-60 rounded-card border border-line bg-raised px-2.5 py-1.5 text-data text-fg shadow-raised">
              {tip}
            </span>
          )}
        </span>
      )}
    </div>
  )
}

function Cell({ caption, children, h = 'h-[92px]' }: { caption: string; children: ReactNode; h?: string }) {
  return (
    <div className="flex flex-col gap-1.5">
      <p className="section-label">{caption}</p>
      <div className={cn('relative flex items-start', h)}>{children}</div>
    </div>
  )
}

function IconsSheet() {
  const btn = (disabled = false, label = 'PID list') => (
    <button type="button" aria-disabled={disabled || undefined} className={cn('inline-flex min-h-7 items-center gap-1.5 rounded-chip border border-line px-2 font-medium', disabled ? 'text-fg-muted' : 'bg-surface text-fg hover:bg-raised')}>
      <ListTree className="size-3.5" aria-hidden="true" /> {label}
    </button>
  )
  const rows = [
    { role: 'input', kind: 'source', label: 'IN RTP 233.31.1.11:50000', dev: 'xCoder 03', proto: 'UDP', ico: 'default' as const },
    { role: 'output', kind: 'output ts', label: 'OUT SRT :26007', dev: 'xCoder 03', proto: 'SRT', ico: 'default' as const },
    { role: 'output', kind: 'output ltts', label: 'OUT loop-through :27001', dev: 'xCoder 03', proto: 'UDP', ico: 'none' as const },
    { role: 'input', kind: 'source', label: 'IN SRT caller :55012', dev: 'MUX 02', proto: 'SRT', ico: 'disabled' as const },
  ]
  return (
    <div className="flex w-[1240px] flex-col gap-6 bg-canvas p-5 text-body text-fg">
      <section className="flex flex-col gap-3">
        <h2 className="section-label">1 · Path tab, lanes view: the tile (the icon sits in the top right corner, the health shape stays bottom right)</h2>
        <div className="grid grid-cols-5 gap-5 rounded-card border border-line p-4">
          <Cell caption="Input, default"><Tile kind="input" title="IN RTP 233.31.1.11" param="UDP" state="default" /></Cell>
          <Cell caption="Hover or focus: tooltip" h="h-[150px]">
            <Tile
              kind="input"
              title="IN RTP 233.31.1.11"
              param="UDP"
              state="hover"
              tip={
                <>
                  <b>PID list</b>
                  <br />
                  <span className="text-fg-2">Programmes, PMT, PCR and streams of 233.31.1.11:50000, read from the device now</span>
                </>
              }
            />
          </Cell>
          <Cell caption="Keyboard focus (Tab, then Enter)"><Tile kind="input" title="IN RTP 233.31.1.11" param="UDP" state="focus" /></Cell>
          <Cell caption="Open alarm names a PID (known without asking the device)"><Tile kind="input" title="IN RTP 233.31.1.11" param="UDP" health="WARNING" state="alarm" /></Cell>
          <Cell caption="Unavailable (device did not answer, or says it has none)" h="h-[150px]">
            <Tile
              kind="input"
              title="IN SRT caller :55012"
              param="SRT"
              health="UNKNOWN"
              state="disabled"
              tip={
                <>
                  <b>PID list not available</b>
                  <br />
                  <span className="text-fg-2">MUX 02 does not report PIDs for this input (answered 404). Checked 11:37</span>
                </>
              }
            />
          </Cell>
          <Cell caption="Output, default"><Tile kind="output" title="OUT SRT :26007" param="SRT" state="default" /></Cell>
          <Cell caption="Output, hover"><Tile kind="output" title="OUT SRT :26007" param="SRT" state="hover" /></Cell>
          <Cell caption="Output TS that cannot (loop-through): no icon"><Tile kind="output" title="OUT UDP :27001" param="loop-through" state="none" /></Cell>
          <Cell caption="Processing block: no icon"><div className="num flex h-[46px] w-[176px] flex-col justify-center rounded-card border border-line bg-surface py-1 pr-1.5 pl-[11px] !text-[10.5px]"><b>Transcode</b><span className="text-fg-2">The Gold Plaza</span></div></Cell>
        </div>
      </section>
      <section className="flex flex-col gap-3">
        <h2 className="section-label">2 · Members table of a service, and the device Services/entity lists: a trailing "PID list" column</h2>
        <div className="overflow-auto rounded-card border border-line bg-surface">
          <table className="w-full border-collapse text-left">
            <caption className="sr-only">Entities that make up the service</caption>
            <thead>
              <tr className="border-b border-line">
                {['Role', 'Kind', 'Label', 'Device', 'Protocol', 'PIDs'].map((h) => (
                  <th key={h} scope="col" className="section-label px-3 py-1.5 font-medium">{h}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.label} className="border-b border-line last:border-b-0">
                  <td className="px-3 py-1.5">{r.role}</td>
                  <td className="px-3 py-1.5">{r.kind}</td>
                  <td className="num px-3 py-1.5">{r.label}</td>
                  <td className="px-3 py-1.5 text-accent">{r.dev}</td>
                  <td className="px-3 py-1.5 text-fg-2">{r.proto}</td>
                  <td className="px-3 py-1.5">
                    {r.ico === 'none' ? (
                      <span className="text-fg-2" title="A loop-through output carries the stream untouched: the device has no PID list for it">–</span>
                    ) : (
                      <span
                        role="button"
                        aria-label={`PID list of ${r.label}`}
                        aria-disabled={r.ico === 'disabled' || undefined}
                        className={cn('inline-grid size-6 place-items-center rounded-chip border border-transparent', r.ico === 'disabled' ? 'text-fg-muted' : 'border-line text-fg-2 hover:text-fg')}
                      >
                        <ListTree className="size-3.5" aria-hidden="true" />
                      </span>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>
      <section className="flex flex-col gap-3">
        <h2 className="section-label">3 · Selected block panel (reaches the classic Flow and Table views as well, which have no room on their rows)</h2>
        <aside aria-label="Selected block" className="flex flex-col gap-2 rounded-card border border-line bg-surface p-3">
          <div className="flex flex-wrap items-center gap-2">
            <h3 className="num font-semibold">IN RTP 233.31.1.11:50000</h3>
            <StateBadge state="OK" />
            <span className="ml-auto flex items-center gap-2">
              {btn()}
              <Button variant="ghost">Clear selection</Button>
            </span>
          </div>
          <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-0.5 text-data">
            <dt className="text-fg-2">On</dt><dd className="text-accent">xCoder 03</dd>
            <dt className="text-fg-2">Kind</dt><dd>source</dd>
            <dt className="text-fg-2">Protocol</dt><dd>UDP</dd>
            <dt className="text-fg-2">PIDs</dt><dd>1 programme (SID 1), 4 PIDs, none scrambled <span className="text-fg-2">· from the last read, 11:38</span></dd>
          </dl>
        </aside>
      </section>
    </div>
  )
}

// ------------------------------------------------------------------------------------------------ the window pages
function Backdrop({ children, w = 1440, h = 800 }: { children: ReactNode; w?: number; h?: number }) {
  return (
    <div className="relative overflow-hidden bg-canvas" style={{ width: w, height: h }}>
      <div className="absolute inset-0 p-6">
        <div className="mb-3 text-title font-semibold">The Gold Plaza</div>
        <div className="flex gap-6 pt-6">
          <Tile kind="input" title="IN RTP 233.31.1.11" param="UDP" state="hover" />
          <div className="num flex h-[46px] w-[176px] flex-col justify-center rounded-card border border-line bg-surface py-1 pr-1.5 pl-[11px] !text-[10.5px]"><b>Transcode</b><span className="text-fg-2">The Gold Plaza</span></div>
          <Tile kind="output" title="OUT SRT :26007" param="SRT" state="default" />
        </div>
      </div>
      <div className="absolute inset-0 z-[5] bg-scrim" />
      <div className="absolute inset-y-0 right-0 z-10 flex">{children}</div>
    </div>
  )
}

function WindowPage() {
  if (variant === 'states') return <States />
  if (variant === 'mpts')
    return (
      <Backdrop h={980}>
        <Shell width="54rem" title="PIDs of this input" titleExtra={LIVE} description="MUX 01 · TS 233.36.1.1:50000 · ON ID 1, TS ID 7 · UDP · 6 programmes" footer="From the device's own parse of the PAT and PMTs. The monitor changes nothing.">
          <div className="flex flex-col gap-3">
            <Toolbar filter dev="MUX 01" />
            <AlarmBanner>
              <b>1 open alarm names a PID</b>: PTS Discontinuity on PID 491 (Election). 1 more on this input names none: PMT Error.{' '}
              <span className="text-accent underline underline-offset-2">Open the alarms</span>
            </AlarmBanner>
            <PidTable progs={MPTS} many />
            <TsLevel unref={[117, 4001]} emm={[{ pid: 109, ca: 168 }]} />
          </div>
        </Shell>
      </Backdrop>
    )
  const bit = variant === 'bitrate'
  const prog1 = variant === 'alarm' || bit ? ULTRA_ALARM : ULTRA
  return (
    <Backdrop w={bit ? 1760 : 1440}>
      <Shell
        title="PIDs of this input"
        titleExtra={LIVE}
        description={DESC}
        width={bit ? '72rem' : '44rem'}
        footer={bit ? 'Min, max and average are the device\'s own, since its last bit rate reset (not shown by the device). The monitor never resets them.' : 'From the device\'s own parse of the PAT and PMT. The monitor changes nothing.'}
      >
        <div className="flex flex-col gap-3">
          <Toolbar bitrate={bit} />
          {(variant === 'alarm' || bit) && (
            <AlarmBanner>
              <b>1 open alarm names a PID</b>: CC Error on PID 481 since 11:21. <span className="text-accent underline underline-offset-2">Open the alarm</span>
            </AlarmBanner>
          )}
          <PidTable progs={[prog1]} bitrate={bit} />
          <TsLevel unref={[]} emm={[]} />
          {bit && (
            <p className="text-data text-fg-2">
              Bar: filled = current, shaded = min to max, tick = average. TS total <span className="num text-fg">20.000</span> Mbps, stuffing <span className="num text-fg">8.391</span> Mbps. One row per PID: the PCR and the video share PID 481.
            </p>
          )}
        </div>
      </Shell>
    </Backdrop>
  )
}

function Frame({ caption, children }: { caption: string; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-1.5">
      <p className="section-label">{caption}</p>
      <Shell title="PIDs of this input" description={DESC} width="100%" className="h-[430px] rounded-card border" footer="From the device's own parse of the PAT and PMT.">
        {children}
      </Shell>
    </div>
  )
}
function States() {
  return (
    <div className="grid w-[1280px] grid-cols-2 gap-5 bg-canvas p-5 text-body text-fg">
      <Frame caption="Loading"><SkeletonRows rows={5} label="Reading the PIDs from xCoder 03" /></Frame>
      <Frame caption="Device did not answer (timeout or unreachable): 502 / 504">
        <EmptyState tone="error" className="py-6" title="Could not read the PIDs" description="xCoder 03 did not answer within 8 s. Nothing was changed on it. The monitor leaves the device alone for 10 s after a failure." action={<Button>Retry</Button>} />
      </Frame>
      <Frame caption="The device has no PID list for this input (403 / 404 / 410): 404 from the monitor, icon disabled">
        <EmptyState className="py-6" title="No PID list for this input" description="xCoder 03 does not report PIDs for this input (it answered 404). The device model or software version may not support it." />
      </Frame>
      <Frame caption="Input has no services right now (no signal): the list is empty, alarms still shown">
        <div className="flex flex-col gap-3">
          <AlarmBanner><b>1 open alarm on this input</b>: UDP Stream Loss. <span className="text-accent underline underline-offset-2">Open the alarm</span></AlarmBanner>
          <EmptyState className="py-4" title="No programmes found" description="The device sees no PAT on this input at the moment." />
        </div>
      </Frame>
      <Frame caption="Frozen time window in the header: the list is live only">
        <div className="flex flex-col gap-3">
          <p role="status" className="rounded-card border border-line bg-surface px-3 py-2 text-data">
            The page is frozen at <b>07 Nov 08:00 to 09:00 UTC</b>. This list is what the device reports <b>now</b> (11:38), not what it carried then. Alarms on a PID in the frozen window are on the Alarms tab.
          </p>
          <PidTable progs={[{ ...ULTRA, rows: ULTRA.rows.slice(0, 2) }]} />
        </div>
      </Frame>
      <Frame caption="Stale: the last good read is shown when a refresh fails (up to 2 minutes)">
        <div className="flex flex-col gap-3">
          <p role="status" className="chip-tone tone-warning flex items-center gap-2 rounded-card px-3 py-2 text-data">
            <TriangleAlert className="tone-fg size-4 shrink-0" aria-hidden="true" /> The refresh failed (busy). Showing the read of 11:36:40, 92 s ago.
          </p>
          <PidTable progs={[{ ...ULTRA, rows: ULTRA.rows.slice(0, 2) }]} />
        </div>
      </Frame>
    </div>
  )
}

createRoot(document.getElementById('root') as HTMLElement).render(view === 'icons' ? <IconsSheet /> : <WindowPage />)
