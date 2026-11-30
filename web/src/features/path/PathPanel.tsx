import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { FileText, List, Rows3, Workflow } from 'lucide-react'
import { Suspense, lazy, useCallback, useEffect, useId, useMemo, useState, type ReactNode } from 'react'
import { ApiError } from '@/api/client'
import { servicePathQuery, sharedPathQuery, type PathLoopback, type ServicePath, type SharedPath } from '@/api/path'
import type { ServiceRelation } from '@/api/relations'
import { serviceQuery } from '@/api/services'
import { Button } from '@/components/ui/Button'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { RelativeTime } from '@/components/ui/RelativeTime'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { StateBadge } from '@/components/ui/StateBadge'
import { asHealth } from '@/domain/health'
import { netRowText, netTitle } from '@/domain/netEndpoint'
import { functionShort } from '@/features/services/parts'
import { usePreferences } from '@/preferences/PreferencesProvider'
import type { PathView } from '@/preferences/preferences'
import { cn } from '@/lib/cn'
import { useNow } from '@/lib/useNow'
import { PathSwitchProvider, SwitchButton, useRowSwitch } from '@/features/actions/PathSwitch'
import { PidButton, PidSummary } from '@/features/pids/PidButton'
import { PidServiceContext } from '@/features/pids/usePids'
import { hasBackup, ownServices, pathContext, relationsOf } from './backup'
import DeviceFlow from './DeviceFlow'
import { LinksTable } from './LinksTable'
import { withLiveCarry } from './liveCarry'
import { LOOPBACK_MARK, loopbackNoteText } from './loopback'
import { PathText } from './PathText'
import { FLOW_MAX_NODES, buildFlow, flowNodeOf, hasDeadEndProcessing, type FlowNode, type FlowWire } from './flowModel'
import { ORIGIN_NAME, buildModel, formatBitrate, hopActiveActive, linkRows, receiveOnlySummary, type RowModel, type SharedContext } from './model'
import { MANY_BUSES, TABLE_AT, maxBuses } from './routing'

// React Flow and ELK are large and only the Path tab needs them.
const PathDiagram = lazy(() => import('./PathDiagram'))

interface PathPanelProps {
  serviceId: string
  /** The block or endpoint picked in the diagram (an entity ID, or a block ID). The page keeps it for its other tabs. */
  selectedId: string | undefined
  onSelect: (id: string | undefined) => void
  /**
   * The service is a merged service (several services read its input): its path is the union of theirs
   * (`GET /services/{id}/shared-path`). A service of one is drawn from its own stored path, which is the same picture.
   */
  merged?: boolean
}

function Legend({ shared, backup, view, groups, splice, loopback, deadEnd }: { shared?: boolean; backup?: boolean; view: PathView; groups?: boolean; splice?: boolean; loopback?: boolean; deadEnd?: boolean }) {
  return (
    <details className="relative">
      <summary className="inline-flex min-h-7 cursor-pointer items-center rounded-chip border border-line px-3 font-medium">Legend</summary>
      <dl className="absolute right-0 z-10 mt-1 grid max-h-[70vh] w-80 max-w-[calc(100vw-2rem)] grid-cols-[auto_1fr] gap-x-3 gap-y-1 overflow-y-auto rounded-card border border-line bg-surface p-3 text-data shadow-raised">
        {view === 'flow' ? (
          <>
            <dt className="font-semibold">Device card, block</dt>
            <dd>
              One card for each device and, inside it, one block for each input, processing block and output, left to right in the order the
              signal takes. A pass-through is a wire, not a block. Health is in words and a shape, never colour alone
            </dd>
            <dt className="font-semibold">Curve between cards, pill</dt>
            <dd>
              A link between two devices, from the output block of one card to the input block of the next: the stages run left to right, a
              main and its backup or pool legs stacked in one column. The pill on it has the health shape, the protocol and port, and the bit
              rate when it is stored. A narrow view stacks the cards top to bottom with a short connector, and its pill, between them
            </dd>
            <dt className="font-semibold">Pulse on a wire</dt>
            <dd>The wire carries the service. It is still dots, not moving, when the system asks for reduced motion</dd>
            <dt className="font-semibold">Dashed, dimmed</dt>
            <dd>Standby: an input or device that does not carry the service, and the wire or link from it; it also says STANDBY</dd>
            <dt className="font-semibold">Red dashed wire, ✕</dt>
            <dd>No signal leaves the block because it is in ALARM</dd>
            <dt className="font-semibold">AFFECTED, amber dotted wire</dt>
            <dd>Downstream of a block with a loss alarm and fed by nothing else that works. A presentation: its own health word is unchanged, and it never crosses a dotted grey wire or a service that does not share the wire</dd>
            <dt className="font-semibold">Dashed tag (inferred)</dt>
            <dd>
              Worked out here, not stored in the path: ABR2TS (an HTTP, HLS or DASH input transport), AFFECTED. The block's details say so.
              MUX is not one of them: it is drawn only where the path stores an output TS made of services of several inputs
            </dd>
            <dt className="font-semibold">Dotted grey wire, PAIRING NOT STORED</dt>
            <dd>
              A lane that joins several inputs to several outputs with one shared chain, and the path does not say which input feeds
              which output. The wires only show what is joined; nothing is carried along them and no failure is drawn across them
            </dd>
            <dt className="font-semibold">Lock, open lock</dt>
            <dd>Inferred: the wire into a descrambler is expected to carry a scrambled stream (the path stores no scrambling state), the wire out of it a clear one. No lock means not known</dd>
            <dt className="font-semibold">PASS-THROUGH, DESCRAMBLED, DECODED</dt>
            <dd>Where an output comes from; a processed output shows its rung (⚙ 1080p29.97 @ 6 Mb/s)</dd>
            <dt className="font-semibold">net :34004, net → host:port, net ← host:port</dt>
            <dd>
              The real network port of an SRT or RIST stream: the port a listener waits on, or the host and port a caller sends to (→) or pulls from (←).
              The label keeps the device's internal port, which is the stream's name in charts and alarms
            </dd>
            <dt className="font-semibold">Point at or focus a block or a pill</dt>
            <dd>
              Its whole path, from the first input to the last output and across the cards, stays lit and the rest dims. Arrow keys follow the
              signal, over the links too; Enter picks the block or the link
            </dd>
            <dt className="font-semibold">N outputs, worst X</dt>
            <dd>A lane with more than 6 outputs, folded; click or Enter opens it</dd>
          </>
        ) : (
          <>
            <dt className="font-semibold">Lane</dt>
            <dd>Outputs of a card grouped by where they come from</dd>
          </>
        )}
        {shared && (
          <>
            <dt className="font-semibold">Name (GW PC)</dt>
            <dd>
              The service that owns the {view === 'flow' ? 'block' : 'lane'}: this entry is several services that read one input, and each
              keeps its own health. {view === 'flow' ? 'A block of several services says how many' : 'The card header is the worst on the card'}
            </dd>
          </>
        )}
        {groups && view === 'flow' && (
          <>
            <dt className="font-semibold">Group box</dt>
            <dd>
              A redundancy group of a device that is drawn as a classic card: its level (input TS backup, service alternate, output alternate), the mode the device is configured
              with, the state in words and a shape, the note of the rules, and one row for each leg. A plain main and backup of the same programme
              draws no box: its inputs only get a letter and the tags MAIN · ACTIVE and BACKUP · STANDBY
            </dd>
            <dt className="font-semibold">OK, ON BACKUP, REDUNDANCY LOST, BOTH LOST</dt>
            <dd>
              The state of a group. ON BACKUP with an INFO note is how Floating, NonRevertive and Mixed work: the monitor never changes how a
              backup is configured. REDUNDANCY LOST is a standby that is lost (the leg says so; the main is not coloured by it). No state, or
              a mode the device does not report, is drawn neutral, never OK
            </dd>
            <dt className="font-semibold">BACKUP LOST, BACKUP DEGRADED</dt>
            <dd>
              A standby leg is not healthy while the leg that carries is: lost (no signal, or the chain that feeds it is in ALARM) or degraded (that
              chain is in WARNING). A warning, never an alarm on its own. The block of the chain that is not OK is named (Transcode WARNING)
            </dd>
            <dt className="font-semibold">Signal lanes, selector bar, tinted row</dt>
            <dd>
              A device with redundancy groups is drawn as lanes: one row for each source, a rail at the left that names it (role, state,
              programme, the selectors it feeds), and a numbered bar for each group: one pin for each leg, a blade on the leg it carries. The
              chain behind a backup is drawn on its lane (dashed while standby; a long chain shows its first block, +n blocks, and its last)
            </dd>
            <dt className="font-semibold">ON AIR, NOT ON AIR</dt>
            <dd>
              Only one source feeds the output. A lane is ON AIR (tinted row, thick accent wire) only when every selector on its way to the output
              carries it. A lane that its own selectors carry while the output selector carries another lane is NOT ON AIR: it runs inside the
              device, drawn with a thin neutral wire and no tint
            </dd>
            <dt className="font-semibold">ALTERNATE ON AIR</dt>
            <dd>Program switching, not a failover: an alternate is on air. Information only, never a warning. A virtual alternate has no input</dd>
            <dt className="font-semibold">STANDBY · IDLE, NOT IN USE, FALLBACK</dt>
            <dd>
              IDLE: the device reports the standby as not receiving until needed (receive state Inactive): normal. NOT IN USE: a leg that is not
              evaluated (an alternate not on air). IN USE (STANDBY DEVICE) and STANDBY (STANDBY DEVICE): the device is the inactive node of an HA
              pair; its own selector uses, or does not use, the leg, nothing from it is on air and nothing is judged. FALLBACK: the last-priority
              backup of a Mixed group, the only leg that warns while it carries
            </dd>
            <dt className="font-semibold">Backup service: Jackpot</dt>
            <dd>The sender of this leg is another service (a different programme). Its chain is drawn dashed from its own source; the chip opens it</dd>
          </>
        )}
        {splice && view === 'flow' && (
          <>
            <dt className="font-semibold">SPLICE: insertion</dt>
            <dd>An output with ad insertion is inserting now. A splice is not a failover and never changes a health; a red mark is the splicer&apos;s last error</dd>
          </>
        )}
        {backup && (
          <>
            <dt className="font-semibold">BACKUP SERVICE · Jackpot</dt>
            <dd>
              A different programme that is the TS backup of this service: its own chain, from its own source, is drawn here with a ribbon and an Open
              link to it. While it is on standby it is dashed and dimmed, but its health marks (OK, WARNING, ALARM) stay and never change the health of
              this service. When it is on air the ribbon reads ACTIVE and the chain is drawn solid
            </dd>
            <dt className="font-semibold">Backup: Jackpot</dt>
            <dd>The backup service that owns a block or shares the card of a device</dd>
            <dt className="font-semibold">Dashed small box, BACKUP SERVICE</dt>
            <dd>The backup service feeds this input but its chain could not be drawn: its name, where the stream comes from, its health, and Open and Why? links</dd>
          </>
        )}
        <dt className="font-semibold">A/A</dt>
        <dd>
          Active / Active pair: both devices carry the service all the time. MAIN and BACKUP are only names, both cards are solid, and
          nothing says standby. A device of the pair that is down is marked not carrying
        </dd>
        <dt className="font-semibold">PASS-THROUGH</dt>
        <dd>Output passed on from the input, not processed</dd>
        <dt className="font-semibold">⚙ 1080p29.97 @ 6 Mb/s</dt>
        <dd>Output made by processing: the profile (rung) of the ladder it comes from</dd>
        <dt className="font-semibold">Unrouted rung</dt>
        <dd>A profile that is configured but feeds no output (not an error)</dd>
        {view === 'table' && (
          <>
            <dt className="font-semibold">Dimmed rows</dt>
            <dd>Not part of the chain of the output you point at, focus or select</dd>
            <dt className="font-semibold">Solid line</dt>
            <dd>The leg that carries the service</dd>
            <dt className="font-semibold">Dashed, dimmed</dt>
            <dd>Standby leg or connection; its tag has a dashed border</dd>
          </>
        )}
        <dt className="font-semibold">Dotted</dt>
        <dd>Ambiguous: several devices could feed this input; the link drawn is the best match, the others are named in the Unresolved box</dd>
        <dt className="font-semibold">✓ UDP, ⚠ SRT WARNING</dt>
        <dd>
          {view === 'flow'
            ? 'Pill on a link between devices: health icon, protocol, port, bit rate when stored, and the health word when it is not OK. Press Enter to open the link in the panel below. A link that cannot be drawn between blocks is a chip above the card it ends in'
            : 'Tag on a line, just before the input it feeds: health icon, protocol, and the health word when it is not OK. Address and bitrate are on the rows; point at or focus the tag for the full card, press Enter to pick the input'}
        </dd>
        {view === 'table' && (
          <>
            <dt className="font-semibold">One trunk</dt>
            <dd>Lines from one output share a vertical trunk; other outputs run beside it. A line that crosses another passes over it with a gap</dd>
          </>
        )}
        <dt className="font-semibold">Links (N)</dt>
        <dd>The same links as a table, worst first; it opens by itself for a dense service</dd>
        <dt className="font-semibold">ROOT CAUSE</dt>
        <dd>Furthest upstream point with a loss alarm (provisional)</dd>
        {view === 'table' && (
          <>
            <dt className="font-semibold">Red outline, hatched</dt>
            <dd>Failing because of an upstream cause</dd>
          </>
        )}
        <dt className="font-semibold">✕</dt>
        <dd>The connection is broken at the receiving end</dd>
        <dt className="font-semibold">Dashed box</dt>
        <dd>Unresolved: part of the path could not be correlated</dd>
        {deadEnd && view === 'flow' && (
          <>
            <dt className="font-semibold">FEEDS NO OUTPUT</dt>
            <dd>
              A processing block (a transcode, for example) that the device runs but routes to no output: nothing it makes leaves the device. The table
              view says &quot;no outputs routed&quot; on its branch
            </dd>
          </>
        )}
        {loopback && (
          <>
            <dt className="font-semibold">{LOOPBACK_MARK}</dt>
            <dd>
              The device takes one of its own outputs back in on one of its inputs (over UDP, SRT or RIST, or through the HTTP server it
              publishes to), for example to watch or re-process what it sends. Normal.
              Both ends carry the mark (↩ alone in the table view); it is not a link between devices, adds no stage and raises no alarm
            </dd>
          </>
        )}
        <dt className="font-semibold">Receive only</dt>
        <dd>
          End stage: a device that gets the service's stream and passes none of it on. It shows inputs only, its alarms warn the service at
          most (never ALARM), and it is not counted as an outage or a failover
        </dd>
      </dl>
    </details>
  )
}

/** Phone width, where the links table comes first. A browser without matchMedia (tests) counts as wide. */
function useNarrow(): boolean {
  const query = '(max-width: 767px)'
  const [narrow, setNarrow] = useState(() => typeof window.matchMedia === 'function' && window.matchMedia(query).matches)
  useEffect(() => {
    if (typeof window.matchMedia !== 'function') return
    const mq = window.matchMedia(query)
    const on = () => { setNarrow(mq.matches) }
    mq.addEventListener('change', on)
    return () => { mq.removeEventListener('change', on) }
  }, [])
  return narrow
}

function Detail({ value }: { value: unknown }) {
  if (Array.isArray(value)) return <>{value.map(String).join(', ')}</>
  if (typeof value === 'object' && value !== null) return <>{JSON.stringify(value)}</>
  return <>{String(value)}</>
}

/** "stored", "inferred" or "not stored": where a fact of the flow view comes from. */
function Basis({ basis }: { basis: 'stored' | 'inferred' | 'unknown' }) {
  return (
    <span
      className={cn(
        'ml-1.5 inline-block rounded-chip border px-1 text-label font-semibold',
        basis === 'inferred' ? 'border-dashed border-state-warning text-state-warning' : basis === 'unknown' ? 'border-dashed border-fg-2 text-fg-2' : 'border-line text-fg-2',
      )}
    >
      {basis === 'unknown' ? 'unknown' : basis}
    </span>
  )
}

/** Side panel of the selected block: what the path knows about it. */
function Selected({ row, onClear, flow, flowTitles }: { row: RowModel; onClear: () => void; flow?: FlowNode; flowTitles: ReadonlyMap<string, string> }) {
  const rs = useRowSwitch(row.vdcmId, row.kind === 'input' ? row.id : '')
  const detail = Object.entries(row.detail ?? {}).filter(([, v]) => v !== '' && v !== null && !(Array.isArray(v) && v.length === 0))
  // The internal port the label ends with (`OUT RIST listener :26000`): the key of this stream in charts and alarms.
  const metricsLabel = row.endpoint ? /:\d+$/.exec(row.label)?.[0] : undefined
  return (
    <aside aria-label="Selected block" className="flex flex-col gap-2 rounded-card border border-line bg-surface p-3">
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="num font-semibold">{row.label}</h3>
        <StateBadge state={row.health} />
        {row.rootCause && <span className="rounded-chip border border-state-alarm px-1 font-semibold">ROOT CAUSE</span>}
        <span className="ml-auto flex items-center gap-2">
          {rs && <SwitchButton rs={rs} variant="panel" vdcmId={row.vdcmId} entityId={row.id} />}
          <PidButton variant="panel" entityId={row.id} kind={row.entityKind} label={row.label} vdcmName={row.vdcmName} {...(row.protocol !== undefined && { protocol: row.protocol })} />
          <Button variant="ghost" onClick={onClear}>
            Clear selection
          </Button>
        </span>
      </div>
      <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-0.5 text-data">
        <dt className="text-fg-2">On</dt>
        <dd>
          <Link to="/devices/$id" params={{ id: row.vdcmId }} className="text-accent underline-offset-2 hover:underline">
            {row.vdcmName}
          </Link>
        </dd>
        {(row.entityKind ?? row.blockType) && (
          <>
            <dt className="text-fg-2">Kind</dt>
            <dd>{(row.entityKind ?? row.blockType ?? '').replaceAll('_', ' ')}</dd>
          </>
        )}
        {row.protocol && (
          <>
            <dt className="text-fg-2">Protocol</dt>
            <dd>{row.protocol}</dd>
          </>
        )}
        {row.endpoint && (
          <>
            <dt className="text-fg-2">Network</dt>
            <dd data-row="network" className="min-w-0 [overflow-wrap:anywhere]">
              <span className="num">{netRowText(row.endpoint)}</span>
              <span className="block text-fg-2">{netTitle(row.endpoint)}</span>
            </dd>
            {metricsLabel && (
              <>
                <dt className="text-fg-2">Metrics label</dt>
                <dd data-row="metrics-label" className="min-w-0 [overflow-wrap:anywhere]">
                  <span className="num">{metricsLabel}</span>
                  <span className="block text-fg-2">The device&apos;s internal handover port. The charts and alarms of this stream carry it; no one on the network sees it.</span>
                </dd>
              </>
            )}
          </>
        )}
        <PidSummary entityId={row.id} kind={row.entityKind} />
        {row.origin && (
          <>
            <dt className="text-fg-2">Origin</dt>
            <dd className="num">
              <span className="font-semibold">{ORIGIN_NAME[row.origin.kind]}</span>: {row.origin.chain}
              {row.origin.converted && <span className="text-fg-2"> (protocol conversion)</span>}
            </dd>
            {row.origin.alternates > 0 && (
              <>
                <dt className="text-fg-2">Other routes</dt>
                <dd>
                  {row.origin.alternates} alternate, backup or merge route{row.origin.alternates === 1 ? '' : 's'} (the origin above is the main one)
                </dd>
              </>
            )}
          </>
        )}
        {flow && flow.fedBy.length > 0 && (
          <>
            <dt className="text-fg-2">Fed by</dt>
            <dd className="num">{flow.fedBy.map((id) => flowTitles.get(id) ?? id).join(', ')}</dd>
          </>
        )}
        {flow && flow.feeds.length > 0 && (
          <>
            <dt className="text-fg-2">Feeds</dt>
            <dd className="num">{flow.feeds.map((id) => flowTitles.get(id) ?? id).join(', ')}</dd>
          </>
        )}
        {flow?.facts.map((f) => (
          <div key={`${f.label}:${f.value}`} className="contents">
            <dt className="text-fg-2">{f.label}</dt>
            <dd {...(f.mono && { className: 'num break-all' })}>
              {f.value}
              <Basis basis={f.basis} />
            </dd>
          </div>
        ))}
        <dt className="text-fg-2">Open alarms</dt>
        <dd>{row.alarmCount}</dd>
        {row.affectedBy && (
          <>
            <dt className="text-fg-2">Affected by</dt>
            <dd>
              Affected by upstream: {row.affectedBy.label} at {row.affectedBy.vdcmName}
            </dd>
          </>
        )}
        {detail.map(([k, v]) => (
          <div key={k} className="contents">
            <dt className="text-fg-2">{k}</dt>
            <dd className="num">
              <Detail value={v} />
            </dd>
          </div>
        ))}
      </dl>
    </aside>
  )
}

/** Side panel of the selected link of the flow: protocol, address, bit rate, health, and the two ends it joins. */
function SelectedLink({ wire, onClear, onPick }: { wire: FlowWire; onClear: () => void; onPick: (row: RowModel) => void }) {
  const { edge, ends } = wire
  const state = !edge.active ? 'Standby: it does not carry the service' : wire.state === 'broken' ? 'Broken: no signal reaches the input' : 'Carries the service'
  return (
    <aside aria-label="Selected link" className="flex flex-col gap-2 rounded-card border border-line bg-surface p-3">
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="num font-semibold">{edge.protocol || 'Link'} link</h3>
        <StateBadge state={edge.health} />
        {edge.ambiguous && <span className="rounded-chip border border-dashed border-state-warning px-1 font-semibold text-state-warning">ambiguous</span>}
        <span className="ml-auto">
          <Button variant="ghost" onClick={onClear}>
            Clear selection
          </Button>
        </span>
      </div>
      <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-0.5 text-data">
        <dt className="text-fg-2">Protocol</dt>
        <dd>{edge.protocol || 'not stored'}</dd>
        {edge.address && (
          <>
            <dt className="text-fg-2">Address</dt>
            <dd className="num">{edge.address}</dd>
          </>
        )}
        <dt className="text-fg-2">Bit rate</dt>
        <dd>{edge.bitrate !== undefined ? formatBitrate(edge.bitrate) : 'not stored'}</dd>
        <dt className="text-fg-2">Health</dt>
        <dd>{edge.health}</dd>
        <dt className="text-fg-2">State</dt>
        <dd>{state}</dd>
        <dt className="text-fg-2">From</dt>
        <dd className="num">
          {ends.fromDevice} · output {ends.fromLabel.replace(/^OUT\s+/, '')}
        </dd>
        <dt className="text-fg-2">To</dt>
        <dd className="num">
          {ends.toDevice} · input {ends.toLetter ? `${ends.toLetter} ` : ''}
          {ends.toLabel.replace(/^IN\s+/, '')}
          {ends.toRow && (
            <Button variant="ghost" className="ml-2" onClick={() => { if (ends.toRow) onPick(ends.toRow) }}>
              Select the input
            </Button>
          )}
        </dd>
      </dl>
    </aside>
  )
}

function PathView({
  serviceId,
  path: served,
  selectedId,
  onSelect,
  shared,
  heading,
  notes,
}: {
  /** The service the page asks for: the switch reads and refreshes its redundancy actions. */
  serviceId: string
  /** The path as served: its stored flags (which input carries) lag a switch, the live group states do not (`withLiveCarry`). */
  path: ServicePath
  selectedId: string | undefined
  onSelect: (id: string | undefined) => void
  shared?: SharedContext
  /** Replaces the "Path version" line. */
  heading?: ReactNode
  /** Under the toolbar: what is not drawn, and the backup services. */
  notes?: ReactNode
}) {
  const { preferences, update } = usePreferences()
  const now = useNow()
  // Every view draws the route that carries the service now, not the one the stored version had on air.
  const path = useMemo(() => withLiveCarry(served), [served])
  const [showStandby, setShowStandby] = useState(true)
  const [showText, setShowText] = useState(false)
  const standbyId = useId()
  // A device of an Active / Active pair that does not carry is down, not a standby: the filter does not hide it.
  const hasStandby = path.stages.some((s) => s.hops.some((h) => !h.active && !hopActiveActive(s, h)))
  const receiving = receiveOnlySummary(path)
  const selected = useMemo(
    () => (selectedId === undefined ? undefined : buildModel(path, true, { expandAll: true }).hops.flatMap((h) => h.rows).find((r) => r.id === selectedId)),
    [path, selectedId],
  )
  // A picked link is local to this tab (the other tabs filter by block); picking a block or a link drops the other.
  const [linkId, setLinkId] = useState<string | undefined>(undefined)
  const select = useCallback((row: RowModel) => { setLinkId(undefined); onSelect(row.id) }, [onSelect])
  const selectLink = useCallback((id: string) => { setLinkId(id); onSelect(undefined) }, [onSelect])
  const clear = useCallback(() => { setLinkId(undefined); onSelect(undefined) }, [onSelect])

  // The flow of functional blocks is the default; a path with too many blocks to read as a picture falls back to the table.
  const tooBig = useMemo(() => buildFlow(path, showStandby, { ...(shared && { shared }) }).nodeCount > FLOW_MAX_NODES, [path, showStandby, shared])
  const view: PathView = tooBig ? 'table' : preferences.pathView
  // What the flow knows about the picked block, for the panel: what feeds it, what follows it, what is inferred.
  const flowGraph = useMemo(
    () => (selectedId === undefined && linkId === undefined ? undefined : buildFlow(path, true, { expandAll: true, ...(shared && { shared }) })),
    [path, selectedId, linkId, shared],
  )
  const wire = flowGraph && linkId !== undefined ? flowGraph.wires.find((w) => w.id === linkId) : undefined
  const shownLink = view === 'flow' ? wire : undefined
  const flowNode = flowGraph && selectedId !== undefined ? flowNodeOf(flowGraph, selectedId) : undefined
  const flowTitles = useMemo(() => new Map((flowGraph?.hops ?? []).flatMap((h) => h.nodes.map((n): [string, string] => [n.id, n.title]))), [flowGraph])

  // The links table: shown on request, and by itself for a dense service or on a phone (the operator can close it).
  const links = useMemo(() => linkRows(path, shared), [path, shared])
  const dense = useMemo(
    () => links.length >= TABLE_AT || maxBuses(buildModel(path, showStandby)) > MANY_BUSES,
    [links, path, showStandby],
  )
  const narrow = useNarrow()
  const [linksChoice, setLinksChoice] = useState<boolean | undefined>(undefined)
  const showLinks = links.length > 0 && (linksChoice ?? (dense || narrow))
  const [highlighted, setHighlighted] = useState<string | undefined>(undefined)
  const table = showLinks ? <LinksTable rows={links} onHighlight={setHighlighted} onSelect={onSelect} /> : null

  return (
    <PathSwitchProvider serviceId={serviceId} path={path} merged={(shared?.services.size ?? 0) > 0}>
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        {heading ?? (
          <span className="text-fg-2">
            Path version {path.version}, computed <RelativeTime iso={path.computedAt} now={now} zone={preferences.timeZone} />
          </span>
        )}
        <div className="ml-auto flex flex-wrap items-center gap-3">
          <label htmlFor={standbyId} className="inline-flex items-center gap-1.5">
            <input id={standbyId} type="checkbox" checked={showStandby} disabled={!hasStandby} onChange={(e) => { setShowStandby(e.target.checked) }} />
            Show standby
          </label>
          {links.length > 0 && (
            <Button aria-pressed={showLinks} onClick={() => { setLinksChoice(!showLinks) }}>
              <List className="size-4" aria-hidden="true" />
              Links ({links.length})
            </Button>
          )}
          <div role="group" aria-label="Path view" className="inline-flex items-center gap-0.5 rounded-chip border border-line p-0.5">
            <Button
              variant={view === 'flow' ? 'primary' : 'ghost'}
              aria-pressed={view === 'flow'}
              disabled={tooBig}
              title={tooBig ? 'Too many blocks to draw as a flow: showing the table' : 'Functional blocks, left to right'}
              className="px-2"
              onClick={() => { update({ pathView: 'flow' }) }}
            >
              <Workflow className="size-4" aria-hidden="true" />
              Flow
            </Button>
            <Button
              variant={view === 'table' ? 'primary' : 'ghost'}
              aria-pressed={view === 'table'}
              title="One card per device with the rows of its inputs, blocks and outputs"
              className="px-2"
              onClick={() => { update({ pathView: 'table' }) }}
            >
              <Rows3 className="size-4" aria-hidden="true" />
              Table
            </Button>
          </div>
          <Button aria-pressed={showText} onClick={() => { setShowText((v) => !v) }}>
            <FileText className="size-4" aria-hidden="true" />
            Path as text
          </Button>
          <Legend
            view={view}
            {...(shared && shared.services.size > 0 && { shared: true })}
            {...(shared && ((shared.backups?.size ?? 0) > 0 || (shared.relations ?? []).some((r) => r.kind === 'backed_up_by')) && { backup: true })}
            {...(path.stages.some((st) => st.hops.some((h) => h.groups?.some((g) => g.level !== 'input_url') === true)) && { groups: true })}
            {...(path.stages.some((st) => st.hops.some((h) => h.outputs.some((n) => (n.splice?.length ?? 0) > 0))) && { splice: true })}
            {...((path.loopbacks?.length ?? 0) > 0 && { loopback: true })}
            {...(hasDeadEndProcessing(path) && { deadEnd: true })}
          />
        </div>
      </div>
      {notes}

      {(path.diagnostics?.length ?? 0) > 0 && (
        <section aria-label="Path check" data-testid="path-check" className="rounded-card border border-line bg-surface p-3 text-fg-2">
          <h3 className="section-label mb-1">Path check</h3>
          <ul className="list-disc pl-5">
            {path.diagnostics?.map((d) => (
              <li key={`${d.code}:${d.detail}`} data-diagnostic={d.code}>
                {d.detail}
              </li>
            ))}
          </ul>
        </section>
      )}

      {(path.loopbacks?.length ?? 0) > 0 && <LoopbackNote loopbacks={path.loopbacks ?? []} />}

      {receiving && (
        <p data-testid="receive-only-note" className="text-fg-2">
          <span className="font-medium text-fg">{receiving}.</span>
          {(path.receiversOmitted ?? 0) > 0 && (
            <>
              {' '}
              {path.receiversOmitted} more {path.receiversOmitted === 1 ? 'receiver is' : 'receivers are'} not drawn (the service lists up to 16).
            </>
          )}
        </p>
      )}
      {tooBig && (
        <p role="status" className="text-fg-2">
          This path has more than {FLOW_MAX_NODES} blocks, too many to read as a flow: it is shown as a table.
        </p>
      )}
      {narrow && table}
      {view === 'flow' ? (
        <DeviceFlow
          path={path}
          showStandby={showStandby}
          {...(selectedId !== undefined && { selectedId })}
          {...(shownLink && { selectedLinkId: shownLink.id })}
          onSelect={select}
          onSelectLink={selectLink}
          onClear={clear}
          {...(highlighted !== undefined && { highlightedLink: highlighted })}
          {...(shared && { shared })}
        />
      ) : (
        <Suspense fallback={<SkeletonRows rows={5} label="Loading the diagram" />}>
          <PathDiagram
            path={path}
            showStandby={showStandby}
            selectedId={selectedId}
            onSelect={select}
            {...(highlighted !== undefined && { highlightedLink: highlighted })}
            {...(shared && { shared })}
          />
        </Suspense>
      )}
      {!narrow && table}
      {shownLink && <SelectedLink wire={shownLink} onClear={clear} onPick={select} />}
      {selected && <Selected row={selected} onClear={clear} {...(flowNode && view === 'flow' && { flow: flowNode })} flowTitles={flowTitles} />}
      <PathText path={path} visible={showText} {...(shared && { shared })} />
    </div>
    </PathSwitchProvider>
  )
}

/**
 * The loopbacks of the devices of this path in plain words (loopback.ts), each with a link to the service that holds the other end. A
 * loopback is no wire: the picture only marks its two ends.
 */
function LoopbackNote({ loopbacks }: { loopbacks: readonly PathLoopback[] }) {
  return (
    <section aria-label="Loopback" data-testid="loopback-note" className="rounded-card border border-line bg-surface p-3 text-fg-2">
      <h3 className="section-label mb-1">Loopback</h3>
      <ul className="flex flex-col gap-1">
        {loopbacks.map((lb) => (
          <li key={lb.id} data-loopback={lb.side} className="min-w-0 [overflow-wrap:anywhere]">
            <span aria-hidden="true" className="mr-1.5 font-semibold text-accent">↩</span>
            <span className="text-fg">{loopbackNoteText(lb)}</span>
            {lb.side !== 'both' && (lb.services?.length ?? 0) > 0 && (
              <>
                {lb.side === 'output' ? ', for the service ' : ', from the service '}
                {lb.services?.map((sv, i) => (
                  <span key={sv.id}>
                    {i > 0 && ', '}
                    <Link to="/services/$id" params={{ id: sv.id }} aria-label={`Open the service ${sv.name}`} className="text-accent underline-offset-2 hover:underline">
                      {sv.name}
                    </Link>
                  </span>
                ))}
              </>
            )}
            {lb.side === 'output' && (lb.services?.length ?? 0) === 0 && ', which is part of no service'}
            .
          </li>
        ))}
      </ul>
      <p className="mt-1">
        This is normal, for example to watch or re-process what the device sends. It is marked on both ends, it is not a link between devices, and it
        changes no stage or health and raises no alarm.
      </p>
    </section>
  )
}

/** What is not drawn, and the backup services of this service, each with its own health in words. */
function SharedNotes({ data, relations }: { data: SharedPath; relations: readonly ServiceRelation[] }) {
  const backups = data.backups ?? []
  const backupIds = new Set(relations.filter((r) => r.kind === 'backed_up_by').map((r) => r.serviceId))
  return (
    <>
      {data.omitted > 0 && (
        <p role="status" className="text-fg-2">
          {data.omitted} more {data.omitted === 1 ? 'service reads' : 'services read'} this input and {data.omitted === 1 ? 'is' : 'are'} not drawn (the
          picture holds up to 8, the worst first). They are counted in the health above and listed on the Members tab.
        </p>
      )}
      {data.skipped.map((k) =>
        backupIds.has(k.id) ? (
          <p key={k.id} role="status" className="text-fg-2">
            Backup service {k.name} is not drawn here: {k.reason}. Its input is marked on the card it feeds.
          </p>
        ) : (
          <p key={k.id} role="status" className="text-fg-2">
            {k.name} is part of this service but is not drawn here: {k.reason}.
          </p>
        ),
      )}
      {(data.backupsOmitted ?? 0) > 0 && (
        <p role="status" className="text-fg-2">
          {data.backupsOmitted} more backup {data.backupsOmitted === 1 ? 'service is' : 'services are'} not drawn (the picture holds up to 5 backup chains).
        </p>
      )}
      {backups.length > 0 && (
        <ul aria-label="Backup services in this path" className="flex flex-wrap gap-x-4 gap-y-1">
          {backups.map((b) => (
            <li key={b.serviceId} className="inline-flex flex-wrap items-center gap-1.5">
              <StateBadge state={asHealth(b.health)} />
              <span className="font-semibold">{b.name}</span>
              <span className="text-fg-2">{b.active ? 'backup service, on air' : 'backup service, standby'}</span>
              <Link to="/services/$id" params={{ id: b.serviceId }} aria-label={`Open ${b.name}`} className="text-accent underline-offset-2 hover:underline">
                Open
              </Link>
            </li>
          ))}
        </ul>
      )}
    </>
  )
}

/** Who is in the picture, each with its own health in words, and what is not drawn. */
function SharedBanner({ data, relations }: { data: SharedPath; relations: readonly ServiceRelation[] }) {
  const services = ownServices(data)
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <p className="font-medium">
        {data.branches} {data.branches === 1 ? 'branch' : 'branches'} in {services.length} {services.length === 1 ? 'service' : 'services'}
        {data.label && <span className="num font-normal text-fg-2"> · fed by {data.label}</span>}
      </p>
      <ul aria-label="Services in this path" className="flex flex-wrap gap-x-4 gap-y-1">
        {services.map((s) => (
          <li key={s.id} className="inline-flex flex-wrap items-center gap-1.5">
            <StateBadge state={asHealth(s.health)} />
            <span className="font-semibold">
              {s.name} ({s.functions.map(functionShort).join(' ')})
            </span>
          </li>
        ))}
      </ul>
      <SharedNotes data={data} relations={relations} />
    </div>
  )
}

interface SharedPathPanelProps {
  serviceId: string
  selectedId: string | undefined
  onSelect: (id: string | undefined) => void
  relations: readonly ServiceRelation[]
  /** The name of the service the page is about. */
  main: string | undefined
}

function SharedPathPanel({ serviceId, onSelect, selectedId, relations, main }: SharedPathPanelProps) {
  const query = useQuery(sharedPathQuery(serviceId))
  const data = query.data
  const context = useMemo(() => pathContext(data, relations, main ?? data?.services[0]?.name), [data, relations, main])
  if (query.isPending) return <SkeletonRows rows={5} label="Loading the service path" />
  if (query.isError) {
    if (query.error instanceof ApiError && query.error.status === 404) {
      return <EmptyState tone="error" title="This service has no path" description="The service does not exist, or it was retired." />
    }
    return <QueryError what="the service path" error={query.error} onRetry={() => void query.refetch()} />
  }
  if (query.data.stages.length === 0) {
    return <EmptyState title="No path yet" description="The service has no entities attached, so there is nothing to draw. The path appears after the next discovery." />
  }
  // A service of one with a backup service keeps the "Path version" line; the backups are listed under the toolbar.
  const single = ownServices(query.data).length <= 1 && (query.data.backups?.length ?? 0) > 0
  return (
    <PathView
      serviceId={serviceId}
      path={query.data}
      selectedId={selectedId}
      onSelect={onSelect}
      {...(context && { shared: context })}
      {...(single ? { notes: <SharedNotes data={query.data} relations={relations} /> } : { heading: <SharedBanner data={query.data} relations={relations} /> })}
    />
  )
}

/**
 * The Path tab of a service: the stored path as a diagram, with a text alternative (docs/UI_DESIGN.md §4.3). A merged
 * service (several services that read one input) draws the union of their paths: the shared input once and every
 * branch as a lane that says which service owns it. A service that has a backup service (a different programme that is
 * its TS backup) draws the same whole-input path, with the chain of the backup in it.
 */
/** The Path tab of a service; the PID lists opened from it say which service they were opened from. */
export function PathPanel(props: PathPanelProps) {
  return (
    <PidServiceContext value={props.serviceId}>
      <PathPanelBody {...props} />
    </PidServiceContext>
  )
}

function PathPanelBody({ serviceId, selectedId, onSelect, merged = false }: PathPanelProps) {
  // The detail is the page's own query (same key): the relations are read from it, nothing more is fetched or polled.
  const detail = useQuery({ ...serviceQuery(serviceId), refetchInterval: false })
  const relations = useMemo(() => relationsOf(detail.data), [detail.data])
  const shared = merged || hasBackup(relations)
  const query = useQuery({ ...servicePathQuery(serviceId), enabled: !shared })
  // The end card of a backup service says which service it is the backup input of.
  const context = useMemo(() => pathContext(undefined, relations, detail.data?.service.name), [relations, detail.data?.service.name])
  if (shared) return <SharedPathPanel serviceId={serviceId} selectedId={selectedId} onSelect={onSelect} relations={relations} main={detail.data?.service.name} />
  if (query.isPending) return <SkeletonRows rows={5} label="Loading the service path" />
  if (query.isError) {
    return query.error instanceof ApiError && query.error.status === 404 ? (
      <EmptyState tone="error" title="This service has no path" description="The service does not exist, or it was retired before a path was computed." />
    ) : (
      <QueryError what="the service path" error={query.error} onRetry={() => void query.refetch()} />
    )
  }
  if (query.data.stages.length === 0) {
    return (
      <EmptyState
        title="No path yet"
        description="The service has no entities attached, so there is nothing to draw. The path appears after the next discovery."
      />
    )
  }
  return <PathView serviceId={serviceId} path={query.data} selectedId={selectedId} onSelect={onSelect} {...(context && { shared: context })} />
}
