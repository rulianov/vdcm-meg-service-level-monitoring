import { Link } from '@tanstack/react-router'
import { RefreshCw, Search, Snowflake, TriangleAlert } from 'lucide-react'
import { useMemo, useState, type RefObject } from 'react'
import { pidFailure, type BitrateFigures, type PidAlarm, type PidFailure, type PidSide, type PidStructure } from '@/api/pids'
import { Button } from '@/components/ui/Button'
import { Drawer } from '@/components/ui/Drawer'
import { EmptyState } from '@/components/ui/EmptyState'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { netText, netTitle } from '@/domain/netEndpoint'
import { severityRank } from '@/domain/severity'
import { useTimeWindow } from '@/features/timeWindow'
import { cn } from '@/lib/cn'
import { formatClock, formatRelative, type TimeZoneMode } from '@/lib/format'
import { describeWindow } from '@/lib/timeWindow/display'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { buildProgrammes, barScale, defaultOpen, filterActive, mbit, noPerPidRates, NO_FILTER, onlyOtherRates, OTHER_KEY, OTHER_OPEN_MAX, otherProgramme, otherRows, rowMatches, type PidRow, type ProgrammeView, type RowFilter } from './model'
import { ExtraPids, PidTable, type RateState } from './PidTable'
import { usePidBitrates, usePids, usePidSupport } from './usePids'

/*
 * The PID window (docs/DESIGN_PID_LIST.md section 5.3): the product Drawer, as the "Why?" link uses it, with a table of the
 * programmes of one input or output. The structure and the bit rates are two reads: the table is drawn from the first, the bit
 * rate columns show a placeholder until the second is in, and a failure of the second leaves the table usable with a note.
 */

export interface PidTarget {
  entityId: string
  side: PidSide
  /** The label of the input or output, as the tile or the row shows it. */
  label: string
  vdcmName?: string
  protocol?: string
  /** The service the window was opened from, when there is one: the server marks its programme. */
  serviceId?: string
}

const DEVICE = 'the device'

const FAILURE_TITLE: Record<PidFailure['code'], string> = {
  not_supported: 'No PID list for this',
  not_permitted: 'The monitor may not read the PIDs',
  disabled: 'The PID list is switched off',
  device_conflict: 'Could not read the PIDs',
  device_unreachable: 'Could not read the PIDs',
  timeout: 'Could not read the PIDs',
  busy: 'Could not read the PIDs',
  other: 'Could not read the PIDs',
}

/** Our sentence for a code, used when the server sent none or only a generic one. */
function fallbackText(f: PidFailure, device: string): string {
  switch (f.code) {
    case 'not_permitted':
      return `The monitor's account on ${device} may not read PIDs. A REST user account with read access is needed.`
    case 'timeout':
      return `${device} did not answer in time. Nothing was changed on it.`
    case 'device_unreachable':
      return `${device} is not reachable.`
    case 'busy':
      return `${device} is busy; try again in a moment.`
    case 'device_conflict':
      return `${device} refused the read because it is changing its configuration; try again in a moment.`
    case 'disabled':
      return 'An administrator has switched the PID list off.'
    default:
      return f.message
  }
}

const generic = (m: string) => m === '' || /^Request failed with status \d+$/.test(m)

function Failure({ failure, side, device, onRetry }: { failure: PidFailure; side: PidSide; device: string; onRetry: () => void }) {
  if (failure.code === 'not_supported') {
    return (
      <EmptyState
        title={`${FAILURE_TITLE.not_supported} ${side}`}
        description={`${device} does not report PIDs for this ${side}${failure.status !== undefined ? ` (it answered ${String(failure.status)})` : ''}. The device model or software version may not support it.`}
      />
    )
  }
  const text = generic(failure.message) ? fallbackText(failure, device) : failure.message
  const retry = failure.code !== 'not_permitted' && failure.code !== 'disabled'
  return (
    <EmptyState
      tone={failure.code === 'disabled' ? 'neutral' : 'error'}
      title={FAILURE_TITLE[failure.code]}
      description={text}
      {...(retry && { action: <Button onClick={onRetry}>Retry</Button> })}
    />
  )
}

/** Open alarms the server joined to the entity: those that name a PID first, then those of the input as a whole. */
function AlarmBanner({ alarms, programmes, zone, onNavigate }: { alarms: readonly PidAlarm[]; programmes: readonly ProgrammeView[]; zone: TimeZoneMode; onNavigate: () => void }) {
  if (alarms.length === 0) return null
  const named = alarms.filter((a) => a.pids.length > 0)
  const others = alarms.filter((a) => a.pids.length === 0)
  const sorted = (xs: PidAlarm[]) => [...xs].sort((a, b) => severityRank(a.severity) - severityRank(b.severity))
  const programmeOf = (pid: number) => programmes.find((v) => v.rows.some((r) => r.stream.pid === pid))?.programme
  const since = (a: PidAlarm) => (a.since !== undefined && !Number.isNaN(new Date(a.since).getTime()) ? `since ${formatClock(new Date(a.since), zone).slice(0, 5)}` : undefined)
  const item = (a: PidAlarm) => {
    const first = a.pids[0]
    const prog = first !== undefined && programmes.length > 1 ? programmeOf(first) : undefined
    const when = since(a)
    return (
      <li key={`${a.id}:${a.name}`}>
        <span className="font-semibold">{a.name}</span>
        {a.pids.length > 0 && ` on PID ${a.pids.join(', ')}`}
        {prog && ` (${prog.name})`}
        {when !== undefined && ` ${when}`}.
        {a.id !== '' && (
          <>
            {' '}
            <Link to="/alarms" search={{ alarm: a.id }} onClick={onNavigate} className="text-accent underline-offset-2 hover:underline">
              Open the alarm
            </Link>
          </>
        )}
      </li>
    )
  }
  const head =
    named.length > 0
      ? `${String(named.length)} open alarm${named.length === 1 ? ' names' : 's name'} a PID`
      : `${String(others.length)} open alarm${others.length === 1 ? '' : 's'} on this input or output`
  return (
    <section aria-label="Open alarms" className="chip-tone tone-alarm flex items-start gap-2 rounded-card px-3 py-2 text-data">
      <TriangleAlert className="mt-px size-4 shrink-0 text-state-alarm" aria-hidden="true" />
      <div className="flex flex-col gap-0.5">
        <p className="font-semibold">{head}</p>
        <ul className="flex flex-col gap-0.5">{[...sorted(named), ...sorted(others)].map(item)}</ul>
      </div>
    </section>
  )
}

function FrozenStrip({ zone }: { zone: TimeZoneMode }) {
  const tw = useTimeWindow()
  if (!tw.frozen || !tw.spec) return null
  const text = describeWindow(tw.spec, zone, tw.nowMs).text
  return (
    <p data-testid="pid-frozen-strip" className="flex items-start gap-2 rounded-card border border-line bg-surface px-3 py-2 text-data">
      <Snowflake className="mt-px size-4 shrink-0 text-fg-2" aria-hidden="true" />
      <span>
        The page is frozen at <strong className="font-semibold">{text}</strong>. This list is what the device reports <strong className="font-semibold">now</strong> ({formatClock(new Date(tw.nowMs), zone)}), not what it carried then. Alarms on a PID in the frozen window are on the Alarms tab.
      </span>
    </p>
  )
}

function describe(structure: PidStructure | undefined, target: PidTarget): string {
  const programmes = structure?.programmes ?? []
  const one = programmes.length === 1 ? programmes[0] : undefined
  const ts = structure?.ts
  return [
    structure?.vdcmName ?? target.vdcmName,
    one ? `${one.name}${one.sid !== undefined ? ` (${String(one.sid)})` : ''}` : programmes.length > 1 ? `${String(programmes.length)} programmes` : (structure?.label ?? target.label),
    ts?.onId !== undefined || ts?.tsId !== undefined ? [ts.onId !== undefined && `ON ID ${String(ts.onId)}`, ts.tsId !== undefined && `TS ID ${String(ts.tsId)}`].filter(Boolean).join(', ') : undefined,
    // An SRT or RIST stream names its mode and, as its own segment, the real network endpoint: `RIST listener · net :34004`.
    [structure?.protocol ?? target.protocol, structure?.endpoint?.mode, ts?.address].filter((x) => x !== undefined && x !== '').join(' '),
    structure?.endpoint ? netText(structure.endpoint) : undefined,
  ]
    .filter((x) => x !== undefined && x !== '')
    .join(' · ')
}

const TOGGLE = 'inline-flex h-7 items-center rounded-chip border px-2.5 font-medium whitespace-nowrap'

export function PidDrawer({ target, onClose, returnFocusTo }: { target: PidTarget; onClose: () => void; returnFocusTo?: RefObject<HTMLElement | null> }) {
  const { preferences } = usePreferences()
  const zone = preferences.timeZone
  const now = useNow(5_000)
  const support = usePidSupport(target.entityId)
  const structure = usePids(target.entityId, true, target.serviceId)
  // The bit rates are asked for in parallel with the structure, but not for an entity already known to have no list.
  const rates = usePidBitrates(target.entityId, support === undefined)
  const [filter, setFilter] = useState<RowFilter>(NO_FILTER)
  const [openOverride, setOpenOverride] = useState<Record<string, boolean>>({})

  const data = structure.data
  const views = useMemo(() => (data ? buildProgrammes(data, rates.query.data) : []), [data, rates.query.data])
  const defaults = useMemo(() => defaultOpen(views), [views])
  // Rates of PIDs no programme has (PAT, CAT, SDT, ...): a group of their own after the programmes. Not counted with the programmes.
  const others = useMemo(() => otherRows(views, rates.query.data), [views, rates.query.data])
  const active = filterActive(filter)
  // A filter opens the programmes it finds something in; without one the reader's folds and the defaults apply.
  const open = useMemo(() => {
    const keys = new Set<string>()
    if (active) {
      for (const v of views) if (v.rows.some((r) => rowMatches(r, v.programme, filter))) keys.add(v.programme.key)
      if (others.some((r) => rowMatches(r, otherProgramme(), filter))) keys.add(OTHER_KEY)
      return keys
    }
    for (const v of views) if (openOverride[v.programme.key] ?? defaults.has(v.programme.key)) keys.add(v.programme.key)
    if (openOverride[OTHER_KEY] ?? others.length <= OTHER_OPEN_MAX) keys.add(OTHER_KEY)
    return keys
  }, [active, filter, views, others, openOverride, defaults])
  const scale = useMemo(
    () => barScale([...views.flatMap((v) => v.rows.filter((r) => rowMatches(r, v.programme, filter))), ...others.filter((r) => rowMatches(r, otherProgramme(), filter))]),
    [views, others, filter],
  )

  const device = data?.vdcmName ?? target.vdcmName ?? DEVICE
  const multi = views.length > 1
  const rateState: RateState = rates.query.isPending ? 'pending' : rates.query.data ? 'ready' : 'unavailable'
  const noRows = rateState === 'ready' && noPerPidRates(rates.query.data)
  const readAt = data?.observedAt !== undefined ? new Date(data.observedAt) : undefined
  const readValid = readAt !== undefined && !Number.isNaN(readAt.getTime())
  // A read that failed while an older one is at hand, or one the server marked stale: the table stays, an amber strip says so.
  const refreshFailed = data !== undefined && structure.isError
  const staleNote = data !== undefined && (data.stale || refreshFailed)
  const toggleAll = () => {
    const keys = [...views.map((v) => v.programme.key), ...(others.length > 0 ? [OTHER_KEY] : [])]
    const allOpen = keys.every((k) => open.has(k))
    setOpenOverride(Object.fromEntries(keys.map((k) => [k, !allOpen])))
    if (active) setFilter(NO_FILTER)
  }

  return (
    <Drawer
      open
      onOpenChange={(o) => {
        if (!o) onClose()
      }}
      width="72rem"
      // The opener is a button, not a Dialog.Trigger: put the focus back on it by hand.
      {...(returnFocusTo && { onCloseAutoFocus: (e: Event) => { e.preventDefault(); returnFocusTo.current?.focus() } })}
      title={`PIDs of this ${target.side}`}
      titleExtra={
        <span title="Read from the device now, not stored" className="chip-tone tone-ok rounded-chip px-1.5 text-label font-semibold uppercase">
          Live
        </span>
      }
      description={describe(data, target)}
      footer={
        <>
          <span className="mr-auto self-center text-fg-2">From the device&apos;s own parse of the PAT and PMTs. The monitor changes nothing.</span>
          <Button onClick={onClose}>Close</Button>
        </>
      }
    >
      <div className="flex flex-col gap-3 text-data">
        <FrozenStrip zone={zone} />
        {data?.endpoint && (
          <p data-testid="pid-endpoint" className="text-fg-2">
            {netTitle(data.endpoint)}
          </p>
        )}
        {structure.isPending ? (
          <SkeletonRows rows={5} label={`Reading the PIDs from ${device}`} />
        ) : data === undefined ? (
          <Failure failure={pidFailure(structure.error)} side={target.side} device={device} onRetry={() => void structure.refetch()} />
        ) : (
          <>
            {staleNote && (
              <p role="status" className="flex items-start gap-2 rounded-card border border-state-warning bg-state-warning/10 px-3 py-2">
                <TriangleAlert className="mt-px size-4 shrink-0 text-state-warning" aria-hidden="true" />
                <span>
                  The refresh failed{refreshFailed ? ` (${pidFailure(structure.error).code.replaceAll('_', ' ')})` : ''}. Showing the read of{' '}
                  {readValid ? `${formatClock(readAt, zone)}, ${formatRelative(readAt, now)}` : 'an earlier time'}.{' '}
                  {refreshFailed && <button type="button" className="text-accent underline-offset-2 hover:underline" onClick={() => void structure.refetch()}>Retry</button>}
                </span>
              </p>
            )}
            <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
              <p className="min-w-0 flex-1">
                Read from <strong className="font-semibold">{device}</strong>
                {readValid ? ` at ${formatClock(readAt, zone)} (${formatRelative(readAt, now)})` : ''}. Live from the device, not stored.
              </p>
              {multi && (
                <>
                  <label className="relative inline-flex items-center">
                    <Search className="pointer-events-none absolute left-2 size-3.5 text-fg-2" aria-hidden="true" />
                    <input
                      type="search"
                      aria-label="Filter PIDs"
                      placeholder="Filter PID, type, language"
                      value={filter.query}
                      onChange={(e) => { setFilter((f) => ({ ...f, query: e.target.value })) }}
                      className="h-7 w-56 rounded-chip border border-line bg-canvas pr-2 pl-7 text-fg placeholder:text-fg-muted"
                    />
                  </label>
                  <button type="button" aria-pressed={filter.problemsOnly} onClick={() => { setFilter((f) => ({ ...f, problemsOnly: !f.problemsOnly })) }} className={cn(TOGGLE, filter.problemsOnly ? 'border-accent bg-accent/15' : 'border-line')}>
                    Problems only
                  </button>
                  <button type="button" aria-pressed={filter.scrambledOnly} onClick={() => { setFilter((f) => ({ ...f, scrambledOnly: !f.scrambledOnly })) }} className={cn(TOGGLE, filter.scrambledOnly ? 'border-accent bg-accent/15' : 'border-line')}>
                    Scrambled
                  </button>
                  <button type="button" onClick={toggleAll} className="rounded-chip px-2 py-1 text-fg-2 hover:text-fg">
                    {views.every((v) => open.has(v.programme.key)) && (others.length === 0 || open.has(OTHER_KEY)) ? 'Collapse all' : 'Expand all'}
                  </button>
                </>
              )}
              <span className="flex items-center gap-2">
                <span className="text-fg-2">Mbit/s since device reset</span>
                <Button onClick={rates.refresh} disabled={rates.refreshing} aria-label="Refresh the bit rates" title="Read the bit rates again from the device (the PID list itself is not read again)">
                  <RefreshCw className={cn('size-4', rates.refreshing && 'animate-spin motion-reduce:animate-none')} aria-hidden="true" />
                  Refresh
                </Button>
              </span>
            </div>
            {rateState === 'pending' && (
              <p role="status" className="text-fg-2">Reading the bit rates…</p>
            )}
            {rateState === 'unavailable' && (
              <p role="status" className="flex flex-wrap items-center gap-2 rounded-card border border-line bg-surface px-3 py-1.5">
                <TriangleAlert className="size-4 shrink-0 text-state-warning" aria-hidden="true" />
                <span>Bit rates unavailable{rates.query.isError ? `: ${bitrateReason(rates.query.error, device)}` : ''}. The PID list below is unaffected.</span>
                <button type="button" onClick={() => void rates.query.refetch()} className="text-accent underline-offset-2 hover:underline">
                  Retry the bit rates
                </button>
              </p>
            )}
            {rates.refreshError !== undefined && rateState === 'ready' && (
              <p role="status" className="flex items-center gap-2 text-fg-2">
                <TriangleAlert className="size-4 shrink-0 text-state-warning" aria-hidden="true" />
                The bit rates could not be refreshed ({bitrateReason(rates.refreshError, device)}). The figures shown are from {rates.query.data?.observedAt !== undefined ? formatClock(new Date(rates.query.data.observedAt), zone) : 'the last read'}.
              </p>
            )}
            <AlarmBanner alarms={data.alarms} programmes={views} zone={zone} onNavigate={onClose} />
            {views.length === 0 ? (
              <EmptyState title="No programmes found" description={`The device sees no PAT on this ${target.side} at the moment.`} />
            ) : (
              <PidTable views={views} filter={filter} open={open} onToggle={(k) => { setOpenOverride((o) => ({ ...o, [k]: !(open.has(k)) })) }} rates={rateState} refreshing={rates.refreshing} scale={scale} others={others} onNavigate={onClose} />
            )}
            {(data.unreferenced.length > 0 || data.emm.length > 0 || data.custom.length > 0 || views.length > 0) && (
              <ExtraPids unreferenced={data.unreferenced} emm={data.emm} custom={data.custom} />
            )}
            {noRows && views.length > 0 && (
              <p role="status" data-testid="pid-no-rates" className="text-fg-2">
                {NO_PID_RATES_NOTE}
              </p>
            )}
            {rateState === 'ready' && !noRows && onlyOtherRates(views, others) && (
              <p role="status" data-testid="pid-system-rates-only" className="text-fg-2">
                The device sent per-PID bit rates only for system PIDs ({listNames(otherNames(others))}).
              </p>
            )}
            {rateState === 'ready' && !noRows && views.length > 0 && (
              <p className="text-fg-2">
                Bar: filled = current, shaded = minimum to peak, tick = average, on one scale for the PIDs shown. The device keeps these figures since its last bit rate reset; the monitor never resets them. One row per PID: a PCR and a stream that share a PID are one row.
              </p>
            )}
            {rateState === 'ready' && rates.query.data?.total !== undefined && <TotalLine label="TS total" total={rates.query.data.total} stuffing={rates.query.data.stuffing} />}
            {rateState === 'ready' && rates.query.data?.total === undefined && rates.query.data?.payload !== undefined && <TotalLine label="TS payload" total={rates.query.data.payload} stuffing={rates.query.data.stuffing} />}
            {data.warnings.map((w) => (
              <p key={w} className="text-fg-2">{WARNING_TEXT[w] ?? w}</p>
            ))}
          </>
        )}
      </div>
    </Drawer>
  )
}

const NO_PID_RATES_NOTE = 'This device sent only the TS total, no per-PID bit rates, for this input.'

/** The device's names of the rows of the "Other PIDs" group, each once, in PID order (the PID when it sent none). */
const otherNames = (others: readonly PidRow[]): string[] => [...new Set(others.map((r) => (r.stream.typeText !== '' ? r.stream.typeText : String(r.stream.pid))))]

const listNames = (names: readonly string[]): string => (names.length > 8 ? `${names.slice(0, 8).join(', ')}, …` : names.join(', '))

/** One line under the table: the whole TS (an output TS: its payload) and its stuffing, from the same bit rate read. */
function TotalLine({ label, total, stuffing }: { label: 'TS total' | 'TS payload'; total: BitrateFigures; stuffing: BitrateFigures | undefined }) {
  return (
    <p className="text-fg-2">
      {label} <span className="num text-fg">{mbit(total.current)}</span> Mbit/s
      {stuffing?.current !== undefined && (
        <>
          , stuffing <span className="num text-fg">{mbit(stuffing.current)}</span> Mbit/s
        </>
      )}
      .
    </p>
  )
}

/** The warnings the server may send, in words. An unknown one is shown as it came. */
const WARNING_TEXT: Record<string, string> = {
  ignored_entries: 'The device sent some entries the monitor could not read; they are left out.',
  alarms_unavailable: 'Open alarms could not be read, so no row is flagged and the alarm banner may be incomplete.',
  services_unavailable: 'The services of this input could not be read, so the programme of the service is not marked.',
}

function bitrateReason(error: unknown, device: string): string {
  const f = pidFailure(error)
  return f.code === 'not_supported' ? `${device} does not report bit rates for this entry` : f.code === 'other' || generic(f.message) ? fallbackText(f, device) : f.message
}
