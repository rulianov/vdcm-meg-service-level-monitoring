import { Link } from '@tanstack/react-router'
import { ChevronDown, ChevronRight, Lock, LockOpen } from 'lucide-react'
import type { PidAlarm, PidEcm, PidExtra, PidStream, Scrambling } from '@/api/pids'
import { SeverityIcon } from '@/components/icons'
import { Skeleton } from '@/components/ui/Skeleton'
import { asSeverity, SEVERITY_META } from '@/domain/severity'
import { cn } from '@/lib/cn'
import { hexPid, mbit, OTHER_KEY, otherProgramme, rowMatches, type PidRow, type ProgrammeView, type RowFilter } from './model'

/*
 * The table of the PID window (docs/DESIGN_PID_LIST.md section 5.3): one <tbody> per programme with a header row and a
 * disclosure button, the streams below it. Bit rate cells are drawn from the second read: `rates` says whether it is on its way,
 * failed or in, so the structure is never held back by it.
 */

export type RateState = 'pending' | 'ready' | 'unavailable'

const th = 'section-label px-2 py-1.5 font-medium'
const NUM = 'num px-2 py-1 text-right whitespace-nowrap'

/** An outlined chip of the role or of a programme's PMT and PCR; the word is the information, not the colour. */
export function RoleChip({ children, title }: { children: string; title?: string }) {
  return (
    <span title={title} className="num inline-flex h-[18px] items-center rounded-chip border border-line px-1.5 !text-[10.5px] leading-none font-semibold whitespace-nowrap uppercase">
      {children}
    </span>
  )
}

export function AlarmChip({ alarm, onNavigate }: { alarm: PidAlarm; onNavigate?: () => void }) {
  const meta = SEVERITY_META[asSeverity(alarm.severity)]
  const body = (
    <>
      <SeverityIcon name={meta.icon} className="tone-fg size-3.5 shrink-0" />
      <span className="font-semibold">{alarm.name}</span>
      <span className="text-label font-medium text-fg-2 uppercase">{meta.label}</span>
    </>
  )
  const cls = cn('chip-tone inline-flex items-center gap-1 rounded-chip px-1.5 py-px text-data whitespace-nowrap', meta.tone)
  // The alarm drawer of the Alarms page is addressed by `?alarm=`; an alarm the server sent without an id has nowhere to go.
  return alarm.id === '' ? (
    <span className={cls}>{body}</span>
  ) : (
    <Link to="/alarms" search={{ alarm: alarm.id }} className={cn(cls, 'hover:brightness-110')} {...(onNavigate && { onClick: onNavigate })} title={`Open the alarm: ${alarm.name}`}>
      {body}
    </Link>
  )
}

function ScrambledCell({ s }: { s: Scrambling }) {
  switch (s) {
    case 'clear':
      return <span className="text-fg-2">clear</span>
    case 'scrambled':
      return (
        <span className="inline-flex items-center gap-1">
          <Lock className="size-3.5 shrink-0 text-flow-lock" aria-hidden="true" />
          scrambled
        </span>
      )
    case 'descrambled':
      return (
        <span className="inline-flex items-center gap-1">
          <LockOpen className="size-3.5 shrink-0 text-flow-clear" aria-hidden="true" />
          descrambled
        </span>
      )
    case 'descramble_failed':
      return (
        <span className="inline-flex items-center gap-1 font-semibold">
          <Lock className="size-3.5 shrink-0 text-state-alarm" aria-hidden="true" />
          descramble failed
        </span>
      )
    default:
      return <span className="text-fg-2">unknown</span>
  }
}

/** `0x81 DolbyDigital audio`: the number and the words in one cell, as the device's own GUI writes them. */
export function typeCell(s: PidStream): string {
  if (s.typeText === '' && s.streamTypeHex === undefined) {
    if (s.roles.includes('pmt')) return 'section table'
    return s.roles.includes('pcr') ? 'PCR only' : '–'
  }
  return [s.streamTypeHex, s.typeText].filter((x) => x !== undefined && x !== '').join(' ')
}

const ecmText = (e: PidEcm) => `ECM ${String(e.pid)}${e.caSystem !== undefined ? ` · CA ${String(e.caSystem)}` : ''}`

function Notes({ row, onNavigate }: { row: PidRow; onNavigate?: () => void }) {
  const s = row.stream
  return (
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
      {s.alarms.map((a) => (
        <AlarmChip key={`${a.id}:${a.name}`} alarm={a} {...(onNavigate && { onNavigate })} />
      ))}
      {s.sourcePid !== undefined && s.sourcePid !== s.pid && <span className="num text-fg-2">from PID {s.sourcePid}</span>}
      {s.ecm.map((e) => (
        <span key={e.pid} className="num text-fg-2">{ecmText(e)}</span>
      ))}
    </div>
  )
}

/** Filled = current, shaded = minimum to peak, tick = average, all on one scale (the largest peak among the rows shown). */
function Bar({ b, scale }: { b: NonNullable<PidRow['bitrate']>; scale: number }) {
  const pct = (v: number) => `${String(Math.min(100, Math.max(0, scale > 0 ? (v / scale) * 100 : 0)))}%`
  // A figure the device did not send draws nothing; the numbers beside the bar say "–".
  const { current, avg, min, max } = b
  return (
    <span aria-hidden="true" data-pid-bar className="relative block h-1.5 w-28 rounded-full bg-line">
      {min !== undefined && max !== undefined && <span className="absolute inset-y-0 rounded-full bg-fg-2/35" style={{ left: pct(min), width: `${String(Math.max(0, scale > 0 ? ((max - min) / scale) * 100 : 0))}%` }} />}
      {current !== undefined && <span className="absolute inset-y-0 left-0 rounded-full bg-accent" style={{ width: pct(current) }} />}
      {avg !== undefined && <span className="absolute -top-px h-2 w-px bg-fg" style={{ left: pct(avg) }} />}
    </span>
  )
}

function RateCells({ row, rates, scale, dim }: { row: PidRow; rates: RateState; scale: number; dim: boolean }) {
  if (rates === 'pending') {
    return (
      <>
        {[0, 1, 2, 3].map((i) => (
          <td key={i} className={NUM} data-rate="pending">
            <Skeleton className="ml-auto h-3 w-10" />
          </td>
        ))}
        <td className="px-2 py-1"><Skeleton className="h-1.5 w-28" /></td>
      </>
    )
  }
  const b = rates === 'ready' ? row.bitrate : undefined
  if (!b) {
    return (
      <>
        {[0, 1, 2, 3].map((i) => (
          <td key={i} className={cn(NUM, 'text-fg-2')}>–</td>
        ))}
        <td className="px-2 py-1" />
      </>
    )
  }
  return (
    <>
      <td className={cn(NUM, 'font-semibold', dim && 'opacity-60')}>{mbit(b.current)}</td>
      <td className={cn(NUM, 'text-fg-2', dim && 'opacity-60')}>{mbit(b.avg)}</td>
      <td className={cn(NUM, 'text-fg-2', dim && 'opacity-60')}>{mbit(b.min)}</td>
      <td className={cn(NUM, 'text-fg-2', dim && 'opacity-60')}>{mbit(b.max)}</td>
      <td className={cn('px-2 py-1', dim && 'opacity-60')}><Bar b={b} scale={scale} /></td>
    </>
  )
}

function StreamRow({ row, rates, scale, dim, onNavigate }: { row: PidRow; rates: RateState; scale: number; dim: boolean; onNavigate?: () => void }) {
  const s = row.stream
  const flagged = s.alarms.length > 0
  return (
    <tr data-pid={s.pid} data-alarm={flagged || undefined} className={cn('border-t border-line', flagged && 'bg-state-alarm/10')}>
      <th scope="row" className="relative px-2 py-1 text-left font-normal whitespace-nowrap">
        {flagged && <span aria-hidden="true" className="absolute inset-y-0 left-0 w-[3px] bg-state-alarm" />}
        <span className="num font-semibold">{s.pid}</span> <span className="num text-fg-2">{hexPid(s.pid)}</span>
      </th>
      <td className="px-2 py-1">
        <span className="flex gap-1">
          {s.roles.map((r) => (
            <RoleChip key={r}>{r}</RoleChip>
          ))}
        </span>
      </td>
      <td className="num px-2 py-1 whitespace-nowrap">{typeCell(s)}</td>
      <td className="num px-2 py-1">{s.languages.length > 0 ? s.languages.map((l) => l.code).join(', ') : <span className="text-fg-2">–</span>}</td>
      <td className="px-2 py-1 whitespace-nowrap"><ScrambledCell s={s.scrambling} /></td>
      <RateCells row={row} rates={rates} scale={scale} dim={dim} />
      <td className="px-2 py-1"><Notes row={row} {...(onNavigate && { onNavigate })} /></td>
    </tr>
  )
}

/** A rate for a PID no programme has (PAT, CAT, SDT, ...): PID, a SYSTEM chip, the device's name, no language or scrambling, the figures. */
function OtherRow({ row, rates, scale, dim }: { row: PidRow; rates: RateState; scale: number; dim: boolean }) {
  const s = row.stream
  return (
    <tr data-pid={s.pid} data-other className="border-t border-line">
      <th scope="row" className="px-2 py-1 text-left font-normal whitespace-nowrap">
        <span className="num font-semibold">{s.pid}</span> <span className="num text-fg-2">{hexPid(s.pid)}</span>
      </th>
      <td className="px-2 py-1">
        <RoleChip>system</RoleChip>
      </td>
      <td className="num px-2 py-1 whitespace-nowrap">{s.typeText === '' ? '–' : s.typeText}</td>
      <td className="px-2 py-1 text-fg-2">–</td>
      <td className="px-2 py-1 text-fg-2">–</td>
      <RateCells row={row} rates={rates} scale={scale} dim={dim} />
      <td className="px-2 py-1" />
    </tr>
  )
}

const COLUMNS = ['PID', 'Role', 'Type', 'Lang', 'Scrambled'] as const
const RATE_COLUMNS = ['Current', 'Avg', 'Min', 'Max'] as const

export interface PidTableProps {
  views: readonly ProgrammeView[]
  filter: RowFilter
  open: ReadonlySet<string>
  onToggle: (key: string) => void
  rates: RateState
  /** An update of the bit rates is running: the figures stay, dimmed, and the table says it is busy. */
  refreshing: boolean
  scale: number
  /** Rates of PIDs no programme has, sorted by PID (model.ts otherRows); the group is folded with `onToggle(OTHER_KEY)`. */
  others?: readonly PidRow[]
  /** Closes the window when a link inside it navigates away. */
  onNavigate?: () => void
}

export function PidTable({ views, filter, open, onToggle, rates, refreshing, scale, others = [], onNavigate }: PidTableProps) {
  const total = 5 + RATE_COLUMNS.length + 2
  return (
    <div className="overflow-x-auto rounded-card border border-line bg-surface">
      <table className="w-full border-collapse text-left text-data" aria-busy={refreshing}>
        <caption className="sr-only">PIDs by programme</caption>
        <thead>
          <tr>
            {COLUMNS.map((c) => (
              <th key={c} scope="col" className={th}>{c}</th>
            ))}
            {RATE_COLUMNS.map((c) => (
              <th key={c} scope="col" className={cn(th, 'text-right')} title="Mbit/s, since device reset">{c}</th>
            ))}
            <th scope="col" className={th}><span className="sr-only">Level</span></th>
            <th scope="col" className={th}>Notes</th>
          </tr>
        </thead>
        {views.map((v) => {
          const rows = v.rows.filter((r) => rowMatches(r, v.programme, filter))
          const p = v.programme
          const expanded = open.has(p.key)
          return (
            <tbody key={p.key} data-programme={p.sid ?? p.key}>
              <tr className="border-t border-line bg-canvas">
                <th scope="colgroup" colSpan={total} className="px-2 py-1.5 text-left font-normal">
                  <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                    <button
                      type="button"
                      aria-expanded={expanded}
                      onClick={() => { onToggle(p.key) }}
                      className="inline-flex items-center gap-1.5 rounded-chip text-left"
                    >
                      {expanded ? <ChevronDown className="size-4 shrink-0" aria-hidden="true" /> : <ChevronRight className="size-4 shrink-0" aria-hidden="true" />}
                      <span className="font-semibold">{p.name}</span>
                      {p.sid !== undefined && <span className="num text-fg-2">SID {p.sid}</span>}
                    </button>
                    {p.pmt !== undefined && <RoleChip>{`PMT ${String(p.pmt)}`}</RoleChip>}
                    {p.pcr !== undefined && <RoleChip>{`PCR ${String(p.pcr)}`}</RoleChip>}
                    <span className="num text-fg-2">{v.rows.length} PIDs</span>
                    {v.alarms.length > 0 && (
                      <span className="ml-auto inline-flex items-center gap-1 rounded-chip border border-state-alarm px-1.5 text-label font-semibold">
                        <SeverityIcon name="triangle" className="size-3 shrink-0 text-state-alarm" />
                        {v.alarms.length} alarm{v.alarms.length === 1 ? '' : 's'}
                      </span>
                    )}
                    {p.ecm.length > 0 && <span className="num text-fg-2">{p.ecm.map(ecmText).join(', ')}</span>}
                  </div>
                </th>
              </tr>
              {expanded && rows.map((r) => <StreamRow key={r.key} row={r} rates={rates} scale={scale} dim={refreshing} {...(onNavigate && { onNavigate })} />)}
              {expanded && rows.length === 0 && (
                <tr className="border-t border-line">
                  <td colSpan={total} className="px-2 py-1.5 text-fg-2">No PID of this programme matches.</td>
                </tr>
              )}
            </tbody>
          )
        })}
        {others.length > 0 && <OtherGroup rows={others} filter={filter} expanded={open.has(OTHER_KEY)} onToggle={() => { onToggle(OTHER_KEY) }} rates={rates} refreshing={refreshing} scale={scale} total={total} />}
      </table>
    </div>
  )
}

function OtherGroup({ rows, filter, expanded, onToggle, rates, refreshing, scale, total }: { rows: readonly PidRow[]; filter: RowFilter; expanded: boolean; onToggle: () => void; rates: RateState; refreshing: boolean; scale: number; total: number }) {
  const shown = rows.filter((r) => rowMatches(r, otherProgramme(), filter))
  return (
    <tbody data-programme="other">
      <tr className="border-t border-line bg-canvas">
        <th scope="colgroup" colSpan={total} className="px-2 py-1.5 text-left font-normal">
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <button type="button" aria-expanded={expanded} onClick={onToggle} className="inline-flex items-center gap-1.5 rounded-chip text-left">
              {expanded ? <ChevronDown className="size-4 shrink-0" aria-hidden="true" /> : <ChevronRight className="size-4 shrink-0" aria-hidden="true" />}
              <span className="font-semibold">Other PIDs in the TS</span>
            </button>
            <span className="num text-fg-2">{rows.length} PIDs</span>
          </div>
        </th>
      </tr>
      {expanded && shown.map((r) => <OtherRow key={r.key} row={r} rates={rates} scale={scale} dim={refreshing} />)}
      {expanded && shown.length === 0 && (
        <tr className="border-t border-line">
          <td colSpan={total} className="px-2 py-1.5 text-fg-2">No PID of this group matches.</td>
        </tr>
      )}
    </tbody>
  )
}

/** Unreferenced, EMM and custom PIDs: "None available" or the PIDs, as the device's GUI lists them. */
export function ExtraPids({ unreferenced, emm, custom }: { unreferenced: readonly PidExtra[]; emm: readonly PidExtra[]; custom: readonly PidExtra[] }) {
  const line = (label: string, items: readonly PidExtra[]) => (
    <div key={label} className="flex gap-6">
      <dt className="w-36 shrink-0 text-fg-2">{label}</dt>
      <dd className="num flex flex-wrap gap-x-4">
        {items.length === 0 ? (
          <span className="font-sans text-data">None available</span>
        ) : (
          items.map((e) => (
            <span key={`${String(e.pid)}:${String(e.caSystem)}:${e.source ?? ''}`}>
              {e.pid} {hexPid(e.pid)}
              {e.caSystem !== undefined && <span className="text-fg-2"> CA {e.caSystem} {hexPid(e.caSystem)}</span>}
              {e.note !== undefined && <span className="text-fg-2"> {e.note}</span>}
              {e.source !== undefined && <span className="text-fg-2"> from {e.source}</span>}
            </span>
          ))
        )}
      </dd>
    </div>
  )
  return (
    <dl aria-label="Other PIDs" className="flex flex-col gap-1 rounded-card border border-line bg-surface px-3 py-2 text-data">
      {line('Unreferenced PIDs', unreferenced)}
      {line('EMM PIDs', emm)}
      {custom.length > 0 && line('Custom PIDs', custom)}
    </dl>
  )
}
