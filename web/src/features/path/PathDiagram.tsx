import '@xyflow/react/dist/style.css'
import {
  BaseEdge,
  EdgeLabelRenderer,
  Handle,
  Panel,
  Position,
  ReactFlow,
  ReactFlowProvider,
  getSmoothStepPath,
  useReactFlow,
  useStore,
  type Edge,
  type EdgeProps,
  type Node,
  type NodeHandle,
  type NodeProps,
} from '@xyflow/react'
import { Link, useNavigate } from '@tanstack/react-router'
import { ArrowDownToLine, ArrowRight, ArrowUpFromLine, Boxes, ChevronRight, CircleHelp, Cog, LockOpen, Maximize, Package, Shuffle } from 'lucide-react'
import { Fragment, createContext, useCallback, useContext, useEffect, useId, useMemo, useRef, useState } from 'react'
import type { PathOriginKind, ServicePath } from '@/api/path'
import { Button } from '@/components/ui/Button'
import { HealthIcon } from '@/components/icons'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { StateBadge } from '@/components/ui/StateBadge'
import { HEALTH_META } from '@/domain/health'
import { netText, netTitle } from '@/domain/netEndpoint'
import { SwitchSlot, useDismissSwitch, useRowSwitch } from '@/features/actions/PathSwitch'
import { cn } from '@/lib/cn'
import { BackupBox, BackupChips, BackupRibbonStrip } from './BackupParts'
import { WhyButton } from './ExplainDrawer'
import { layoutFlow, stubKey, type Layout } from './layout'
import { LOOPBACK_MARK } from './loopback'
import {
  ACTIVE_ACTIVE_MARK,
  ACTIVE_ACTIVE_TITLE,
  CARD_PAD_B,
  HEADER_H,
  LANE_H,
  LEG_LABEL,
  RECEIVE_ONLY_CHIP,
  NOTE_H,
  ORIGIN_NAME,
  PROFILE_H,
  REASON_TEXT,
  RIBBON_H,
  STUB_H,
  STUB_W,
  buildModel,
  edgeEnds,
  formatBitrate,
  hopKey,
  laneKey,
  rowCenter,
  severityRank,
  tagLabel,
  type EdgeEnds,
  type EdgeModel,
  type FlowModel,
  type HopModel,
  type OriginInfo,
  type RowModel,
  type SharedContext,
  type SharedOwner,
  type StubModel,
} from './model'
import {
  COMPACT_W,
  COMPACT_ZOOM,
  HANDLE,
  TAG_H,
  routeLinks,
  tagWords,
  type LinkRoute,
  type Routing,
  type StubRoute,
} from './routing'

/** Identifies the block or endpoint the operator picked in the diagram. */
export interface Selection {
  /** Entity ID of an input or output, ID of a block. */
  id: string
  row: RowModel
}

interface HopData extends Record<string, unknown> {
  hop: HopModel
  selectedId?: string
  onSelect: (row: RowModel) => void
  /** Opens or closes a lane with many outputs (by laneKey). */
  onToggleLane: (key: string) => void
}
type HopNode = Node<HopData, 'hop'>

interface StubData extends Record<string, unknown> {
  stub: StubModel
}
type StubNode = Node<StubData, 'stub'>

interface LinkData extends Record<string, unknown> {
  edge: EdgeModel
  route?: LinkRoute
  ends: EdgeEnds
  onSelect: (row: RowModel) => void
}
type LinkEdge = Edge<LinkData, 'link'>

interface StubEdgeData extends Record<string, unknown> {
  route?: StubRoute
}

/** What every tag needs to know about the rest of the diagram (kept out of the edge data, so a hover redraws no layout). */
interface LinkUi {
  /** Edges lit by the row, tag or table row under the pointer or focus; every other edge dims. */
  lit: ReadonlySet<string> | undefined
  /** Zoomed far out: tags show their icon only. */
  compact: boolean
  /** The edge whose card is open, and the DOM id of the card (for aria-describedby). */
  cardId: string | undefined
  cardDomId: string
  openCard: (id: string, el: HTMLElement) => void
  closeCard: (id: string) => void
  pinCard: (id: string, el: HTMLElement) => void
}

const LinkUiContext = createContext<LinkUi>({
  lit: undefined,
  compact: false,
  cardId: undefined,
  cardDomId: '',
  openCard: () => undefined,
  closeCard: () => undefined,
  pinCard: () => undefined,
})

/** A hop card reports the links of the row under its pointer or focus here (by row ID), and clears them. */
const LinkLightContext = createContext<(hop: string, rows: ReadonlySet<string> | undefined) => void>(() => undefined)

const HEALTH_STROKE: Record<string, string> = {
  ALARM: 'var(--state-alarm)',
  WARNING: 'var(--state-warning)',
  UNKNOWN: 'var(--state-unknown)',
  MAINTENANCE: 'var(--state-maintenance)',
  OK: 'var(--text-secondary)',
}

const HATCH =
  'repeating-linear-gradient(135deg, transparent 0 5px, color-mix(in srgb, var(--state-alarm) 28%, transparent) 5px 7px)'

function RowIcon({ row }: { row: RowModel }) {
  const cls = 'size-4 shrink-0 text-fg-2'
  switch (row.kind) {
    case 'input':
      return <ArrowDownToLine className={cls} aria-hidden="true" />
    case 'output':
      return <ArrowUpFromLine className={cls} aria-hidden="true" />
    case 'packager':
      return <Package className={cls} aria-hidden="true" />
    default:
      return row.blockType === 'abr' ? <Boxes className={cls} aria-hidden="true" /> : <Shuffle className={cls} aria-hidden="true" />
  }
}

function rowTitle(row: RowModel): string {
  const origin = row.origin ? ` · ${originTitle(row.origin)}` : ''
  const net = row.endpoint ? `\n${netTitle(row.endpoint)}` : ''
  const loop = (row.loopback ?? []).map((l) => `\n${l}`).join('')
  if (row.affectedBy) return `Affected by upstream: ${row.affectedBy.label} at ${row.affectedBy.vdcmName}${origin}${net}${loop}`
  if (row.rootCause) return `Root cause (provisional): the furthest upstream point with a loss alarm${origin}${net}${loop}`
  return `${row.label}${origin}${net}${loop}`
}

function originTitle(o: OriginInfo): string {
  const extra = [o.converted ? 'protocol conversion' : '', o.alternates > 0 ? `${String(o.alternates)} alternate route${o.alternates === 1 ? '' : 's'}` : '']
  return [`${ORIGIN_NAME[o.kind]}: ${o.chain}`, ...extra].filter(Boolean).join(', ')
}

/** Glyph of an origin or a lane: shape says it as well as the text next to it. */
export function OriginGlyph({ kind, className }: { kind: PathOriginKind; className?: string }) {
  const cls = cn('size-3.5 shrink-0', className)
  switch (kind) {
    case 'passthrough':
      return <ArrowRight className={cls} aria-hidden="true" />
    case 'processed':
    case 'decoded':
      return <Cog className={cls} aria-hidden="true" />
    case 'descrambled':
      return <LockOpen className={cls} aria-hidden="true" />
    case 'mixed':
      return <Shuffle className={cls} aria-hidden="true" />
    default:
      return <CircleHelp className={cls} aria-hidden="true" />
  }
}

/** "PASS-THROUGH" or "⚙ 1080p29.97 @ 6 Mb/s": where the output comes from, in text and glyph. */
function OriginChip({ origin }: { origin: OriginInfo }) {
  return (
    <span
      data-origin={origin.kind}
      className="num inline-flex shrink-0 items-center gap-1 rounded-chip border border-line bg-raised px-1 font-semibold whitespace-nowrap"
    >
      <OriginGlyph kind={origin.kind} />
      <span className="sr-only">Origin: </span>
      {origin.chip}
    </span>
  )
}

interface RowEvents {
  dim: boolean
  onHover: (row: RowModel | undefined) => void
  onFocusRow: (row: RowModel | undefined) => void
}

/** One row of a hop card: an input, a block, an output or a packager. Click selects, double-click opens the vDCM. */
function Row({ row, selected, onSelect, dim, onHover, onFocusRow }: { row: RowModel; selected: boolean; onSelect: (row: RowModel) => void } & RowEvents) {
  const navigate = useNavigate()
  const standbyInput = row.kind === 'input' && !row.active
  // Engineers and admins get "Make active" on a standby input; below the compact zoom it would be too small to hit,
  // so the row shows it only while a switch is going on (the selection panel always has the button).
  const rs = useRowSwitch(row.vdcmId, row.kind === 'input' ? row.id : '')
  const compact = useStore((st) => st.transform[2] < COMPACT_ZOOM)
  const wrapped = rs !== undefined && (!compact || rs.flow !== undefined)
  const hideMeta = wrapped && 'group-hover/row:invisible group-focus-within/row:invisible group-data-[selected]/row:invisible'
  const button = (
    <button
      type="button"
      data-row-id={row.id}
      data-row-kind={row.kind}
      data-health={row.health}
      data-dim={dim || undefined}
      data-backup={row.backups && row.backups.length > 0 ? row.backups.map((b) => b.serviceId).join(' ') : undefined}
      aria-pressed={selected}
      title={rowTitle(row)}
      onClick={() => { onSelect(row) }}
      onDoubleClick={() => { void navigate({ to: '/devices/$id', params: { id: row.vdcmId } }) }}
      onMouseEnter={() => { onHover(row) }}
      onMouseLeave={() => { onHover(undefined) }}
      onFocus={() => { onFocusRow(row) }}
      onBlur={() => { onFocusRow(undefined) }}
      style={{
        ...(wrapped ? { height: '100%' } : { height: row.h }),
        ...(row.rootCause
          ? { background: 'var(--state-alarm)', color: 'var(--on-state)' }
          : row.affectedBy
            ? { backgroundImage: HATCH, outline: '2px solid var(--state-alarm)', outlineOffset: -2 }
            : {}),
        // A row of a backup service on standby is dashed; its health word and shape stay.
        ...(row.backups && row.backups.length > 0 && !row.active && !row.rootCause && !row.affectedBy ? { outline: '1.5px dashed var(--text-muted)', outlineOffset: -3 } : {}),
      }}
      className={cn(
        'nodrag nopan flex w-full items-center gap-1.5 px-2 text-left text-data transition-opacity',
        wrapped ? '' : 'border-t border-line first:border-t-0',
        (standbyInput || dim) && 'opacity-60',
        dim && 'opacity-40',
        selected && 'ring-2 ring-accent ring-inset',
      )}
    >
      <RowIcon row={row} />
      {row.letter && <span className="font-semibold">{row.letter}</span>}
      <span className="num min-w-0 flex-1 truncate">
        {row.label}
        {row.endpoint && <span className="opacity-70"> {netText(row.endpoint)}</span>}
      </span>
      {row.origin && <OriginChip origin={row.origin} />}
      {row.loopback && row.loopback.length > 0 && (
        // The cards have a fixed width: the glyph alone keeps the address readable; the row's tooltip and the screen reader say the rest.
        <span data-loopback="" className="shrink-0 rounded-chip border border-accent px-1 font-semibold text-accent">
          <span aria-hidden="true">↩</span>
          <span className="sr-only">{LOOPBACK_MARK}: {row.loopback.join(' ')}</span>
        </span>
      )}
      {row.kind === 'input' && row.letter && row.active && <span className="text-state-ok">● active</span>}
      {row.kind === 'input' && row.role && row.role !== 'main' && <span className={cn('text-fg-2', hideMeta)}>{row.role}</span>}
      {row.bitrate !== undefined && <span className={cn('num text-fg-2', hideMeta)}>{formatBitrate(row.bitrate)}</span>}
      {row.rootCause && <span className="rounded-chip border border-current px-1 font-semibold">ROOT CAUSE</span>}
      {row.affectedBy && (
        <span className="sr-only">
          Affected by upstream: {row.affectedBy.label} at {row.affectedBy.vdcmName}
        </span>
      )}
      {row.owners && row.owners.length > 0 && <span className="sr-only">Service: {ownersText(row.owners)}</span>}
      {row.backups && row.backups.length > 0 && (
        <>
          <span className="sr-only">Backup service: {row.backups.map((b) => `${b.name} (${b.active ? 'on air' : 'standby'})`).join(', ')}</span>
          <span aria-hidden="true" className="flex min-w-0 shrink items-center">
            <BackupChips backups={row.backups} />
          </span>
        </>
      )}
      <StateBadge state={row.health} />
    </button>
  )
  if (!wrapped) return button
  return (
    <SwitchSlot rs={rs} selected={selected} vdcmId={row.vdcmId} entityId={row.id} height={row.h} health={row.health}>
      {button}
    </SwitchSlot>
  )
}

/** "Halcyon Channel (DEC PC), Halcyon Channel (GW PC)". */
function ownersText(owners: readonly SharedOwner[]): string {
  return owners.map((o) => `${o.name} (${o.functions})`).join(', ')
}

/** Who owns a lane of the path of a merged service. */
function OwnerChips({ owners }: { owners: readonly SharedOwner[] }) {
  return (
    <span className="flex min-w-0 shrink-0 items-center gap-1">
      {owners.map((o) => (
        <span
          key={o.id}
          data-owner={o.id}
          className="max-w-[11rem] truncate rounded-chip border border-line px-1 font-semibold text-fg-2"
        >
          {o.name} ({o.functions})
        </span>
      ))}
    </span>
  )
}

/** Header of a lane: where its outputs come from. A lane with many outputs opens and closes from here. */
function LaneHeader({ row, dim, onToggle }: { row: RowModel; dim: boolean; onToggle: (key: string) => void }) {
  const lane = row.lane
  if (!lane) return null
  const body = (
    <>
      <span className="flex min-w-0 items-center gap-1.5 font-semibold">
        {lane.collapsible && (
          <ChevronRight className={cn('size-4 shrink-0 transition-transform', lane.expanded && 'rotate-90')} aria-hidden="true" />
        )}
        <OriginGlyph kind={lane.kind} className="size-4" />
        <span className="min-w-0 truncate">{lane.label}</span>
        {lane.from && <span className="section-label rounded-chip border border-line px-1">{lane.from}</span>}
      </span>
      <span className="flex min-w-0 items-center gap-1.5 pl-5 text-fg-2">
        <span className="min-w-0 flex-1 truncate">{lane.summary}</span>
        {lane.owners && lane.owners.length > 0 && <OwnerChips owners={lane.owners} />}
        {lane.backups && lane.backups.length > 0 && <BackupChips backups={lane.backups} />}
      </span>
    </>
  )
  const cls = cn(
    'nodrag nopan flex w-full flex-col justify-center gap-0.5 border-t border-line bg-raised px-2 text-left text-data transition-opacity',
    dim && 'opacity-40',
  )
  const ownerTitle = [
    ...(lane.owners && lane.owners.length > 0 ? [ownersText(lane.owners)] : []),
    ...(lane.backups ?? []).map((b) => `backup service ${b.name}`),
  ]
  const ownerTitleText = ownerTitle.length > 0 ? ` (${ownerTitle.join(', ')})` : ''
  if (!lane.collapsible) {
    return (
      <div data-lane-header={lane.id} data-dim={dim || undefined} title={`${lane.label}: ${lane.summary}${ownerTitleText}`} className={cls} style={{ height: LANE_H }}>
        {body}
      </div>
    )
  }
  return (
    <button
      type="button"
      data-lane-header={lane.id}
      data-dim={dim || undefined}
      aria-expanded={lane.expanded}
      aria-label={`${lane.label}, ${lane.summary}${ownerTitleText}. ${lane.expanded ? 'Collapse' : 'Show'} the ${String(lane.outputCount)} outputs`}
      onClick={() => { onToggle(lane.key) }}
      className={cls}
      style={{ height: LANE_H }}
    >
      {body}
    </button>
  )
}

/** Sub-header of one rung of a ladder inside a processing lane. */
function ProfileHeader({ row, dim }: { row: RowModel; dim: boolean }) {
  return (
    <div
      data-profile-header={row.id}
      data-dim={dim || undefined}
      className={cn('flex items-center gap-1.5 border-t border-line bg-canvas px-3 text-data text-fg-2 transition-opacity', dim && 'opacity-40')}
      style={{ height: PROFILE_H }}
    >
      <Cog className="size-3.5 shrink-0" aria-hidden="true" />
      <span className="num min-w-0 truncate">{row.label}</span>
    </div>
  )
}

/** The outputs of a lane with many outputs, folded into one row. */
function CollapsedRow({ row, onToggle }: { row: RowModel; onToggle: (key: string) => void }) {
  const lane = row.lane
  if (!lane) return null
  return (
    <button
      type="button"
      data-row-id={row.id}
      data-row-kind="collapsed"
      data-health={row.health}
      aria-expanded={false}
      aria-label={`${String(lane.outputCount)} outputs, worst ${row.health}. Show them`}
      onClick={() => { onToggle(lane.key) }}
      className="nodrag nopan flex w-full items-center gap-1.5 border-t border-line px-2 text-left text-data"
      style={{ height: row.h }}
    >
      <ChevronRight className="size-4 shrink-0" aria-hidden="true" />
      <ArrowUpFromLine className="size-4 shrink-0 text-fg-2" aria-hidden="true" />
      <span className="num min-w-0 flex-1 truncate">{String(lane.outputCount)} outputs, worst health</span>
      <StateBadge state={row.health} />
    </button>
  )
}

const RAIL: Record<string, string> = {
  passthrough: 'border-l-fg-2',
  unknown: 'border-l-state-unknown border-dashed',
}

function HopCard({ data }: NodeProps<HopNode>) {
  const { hop, selectedId, onSelect, onToggleLane } = data
  const [hover, setHover] = useState<string | undefined>(undefined)
  const [focus, setFocus] = useState<string | undefined>(undefined)
  const byId = useMemo(() => new Map(hop.rows.map((r) => [r.id, r])), [hop])
  // Hover, keyboard focus or the selection of an output lights its chain and dims the rest.
  const lit = useMemo(() => {
    for (const id of [hover, focus, selectedId]) {
      const chain = id === undefined ? undefined : byId.get(id)?.chain
      if (chain) return new Set(chain)
    }
    return undefined
  }, [hover, focus, selectedId, byId])
  const onHover = useCallback((row: RowModel | undefined) => { setHover(row?.id) }, [])
  const onFocusRow = useCallback((row: RowModel | undefined) => { setFocus(row?.id) }, [])

  // The links of the row under the pointer or focus (or of its whole chain) light up in the diagram.
  const lightRows = useContext(LinkLightContext)
  const pointed = useMemo(() => {
    for (const id of [hover, focus]) {
      const row = id === undefined ? undefined : byId.get(id)
      if (row) return new Set(row.chain ?? [row.id])
    }
    return undefined
  }, [hover, focus, byId])
  useEffect(() => {
    lightRows(hop.key, pointed)
    return () => { lightRows(hop.key, undefined) }
  }, [lightRows, hop.key, pointed])

  const segments = useMemo(() => {
    const out: { laneId?: string; label: string; rows: { row: RowModel; index: number }[] }[] = []
    hop.rows.forEach((row, index) => {
      const last = out[out.length - 1]
      if (last && last.laneId === row.laneId) last.rows.push({ row, index })
      else out.push({ ...(row.laneId !== undefined && { laneId: row.laneId }), label: row.lane ? `${row.lane.label}, ${row.lane.summary}` : '', rows: [{ row, index }] })
    })
    return out
  }, [hop.rows])

  const renderRow = (row: RowModel) => {
    const dim = lit !== undefined && !lit.has(row.id)
    switch (row.kind) {
      case 'lane':
        return <LaneHeader key={row.id} row={row} dim={dim} onToggle={onToggleLane} />
      case 'profile':
        return <ProfileHeader key={row.id} row={row} dim={dim} />
      case 'collapsed':
        return <CollapsedRow key={row.id} row={row} onToggle={onToggleLane} />
      default:
        return <Row key={row.id} row={row} selected={selectedId === row.id} onSelect={onSelect} dim={dim} onHover={onHover} onFocusRow={onFocusRow} />
    }
  }

  return (
    <div
      data-hop={hop.key}
      data-active={hop.active}
      data-receive-only={hop.receiveOnly || undefined}
      data-backup={hop.ribbons.length > 0 ? hop.ribbons.map((r) => r.serviceId).join(' ') : undefined}
      role="group"
      aria-label={`${hop.vdcmName}${hop.redundant ? ` ${LEG_LABEL[hop.leg]}` : ''}`}
      className={cn(
        'overflow-hidden rounded-card bg-surface shadow-raised',
        hop.active ? 'border-2 border-fg-2' : 'border-2 border-dashed border-line opacity-70',
      )}
      style={{ width: hop.width, height: hop.height, paddingBottom: CARD_PAD_B }}
    >
      <div className="flex items-center gap-1.5 px-2" style={{ height: HEADER_H }}>
        <Link
          to="/devices/$id"
          params={{ id: hop.vdcmId }}
          className="nodrag nopan min-w-0 flex-1 truncate font-semibold text-accent underline-offset-2 hover:underline"
        >
          {hop.vdcmName}
        </Link>
        {hop.receiveOnly && <span className="section-label rounded-chip border border-line bg-canvas px-1">{RECEIVE_ONLY_CHIP}</span>}
        {hop.redundant && <span className="section-label rounded-chip border border-line px-1">{LEG_LABEL[hop.leg]}</span>}
        {hop.activeActive && (
          <span className="section-label rounded-chip border border-line px-1" title={ACTIVE_ACTIVE_TITLE} aria-label="Active / Active">
            {ACTIVE_ACTIVE_MARK}
          </span>
        )}
        {!hop.active && (
          <span className="section-label rounded-chip border border-dashed border-line px-1">{hop.activeActive ? 'not carrying' : 'standby'}</span>
        )}
        {!hop.reachable && <span className="section-label rounded-chip border border-line px-1">unreachable</span>}
        {hop.backupShared && <BackupChips backups={hop.ribbons} />}
        <StateBadge state={hop.health} />
      </div>
      {hop.ribbons.map((r) => (
        <BackupRibbonStrip key={r.serviceId} ribbon={r} height={RIBBON_H} />
      ))}
      {hop.note && (
        <div className="px-2 text-data text-fg-2" style={{ height: NOTE_H }}>
          {hop.note}
        </div>
      )}
      {segments.map((seg, i) =>
        seg.laneId === undefined ? (
          <Fragment key={`s${String(i)}`}>{seg.rows.map(({ row }) => renderRow(row))}</Fragment>
        ) : (
          <div
            key={`s${String(i)}`}
            role="group"
            aria-label={seg.label}
            data-lane={seg.laneId}
            className={cn('border-l-[3px]', RAIL[seg.rows[0]?.row.lane?.kind ?? ''] ?? 'border-l-accent')}
          >
            {seg.rows.map(({ row }) => renderRow(row))}
          </div>
        ),
      )}
      {hop.rows.map((row, i) =>
        row.kind === 'input' ? (
          <Handle key={`in-${row.id}`} type="target" id={row.id} position={Position.Left} isConnectable={false}
            style={{ top: rowCenter(hop, i), opacity: 0, pointerEvents: 'none' }} />
        ) : row.kind === 'output' || row.kind === 'packager' || row.kind === 'collapsed' ? (
          <Handle key={`out-${row.id}`} type="source" id={row.id} position={Position.Right} isConnectable={false}
            style={{ top: rowCenter(hop, i), opacity: 0, pointerEvents: 'none' }} />
        ) : null,
      )}
    </div>
  )
}

function StubCard({ data }: NodeProps<StubNode>) {
  const { stub } = data
  if (stub.backup) {
    return (
      <div style={{ width: STUB_W, height: STUB_H }}>
        <BackupBox backup={stub.backup} entityId={stub.targetHandle} id={stub.id} height={STUB_H} />
        <Handle type="source" position={Position.Right} id="out" isConnectable={false} style={{ opacity: 0, pointerEvents: 'none' }} />
      </div>
    )
  }
  return (
    <div
      role="note"
      data-stub={stub.id}
      className="flex flex-col justify-center gap-0.5 rounded-card border-2 border-dashed border-line bg-canvas px-3 text-data text-fg-2"
      style={{ width: STUB_W, height: STUB_H }}
    >
      <span className="font-semibold text-fg">Unresolved</span>
      <span>{REASON_TEXT[stub.reason]}</span>
      <WhyButton entityId={stub.targetHandle} />
      {stub.candidates.length > 0 && (
        <span className="num [overflow-wrap:anywhere]" title={stub.candidates.map((c) => `${c.vdcmName} ${c.label}`).join('; ')}>
          {stub.candidates.length} candidate{stub.candidates.length === 1 ? '' : 's'}: {stub.candidates.map((c) => `${c.vdcmName} ${c.label}`).join('; ')}
        </span>
      )}
      <Handle type="source" position={Position.Right} id="out" isConnectable={false} style={{ opacity: 0, pointerEvents: 'none' }} />
    </div>
  )
}

/** Weight of the line: the carrying leg is thick and solid, a standby leg thin, dashed and dimmed. */
function strokeOf(edge: EdgeModel): { width: number; dash?: string; opacity: number } {
  const dash = edge.ambiguous ? '2 5' : edge.active ? undefined : '7 5'
  return { width: edge.active ? 2.5 : 1.5, ...(dash && { dash }), opacity: edge.active ? 1 : 0.55 }
}

/**
 * The tag of a line: a button of fixed height on its last horizontal run, with the health icon, the protocol and
 * (when it is not OK) the health word. Address and bitrate are on the rows; the rest is in the card.
 */
function LinkTag({ edge, ends, route, onSelect }: { edge: EdgeModel; ends: EdgeEnds; route: LinkRoute; onSelect: (row: RowModel) => void }) {
  const ui = useContext(LinkUiContext)
  const meta = HEALTH_META[edge.health]
  const lit = ui.lit?.has(edge.id) === true
  const dim = ui.lit !== undefined && !lit
  const open = ui.cardId === edge.id
  return (
    <button
      type="button"
      data-edge={edge.id}
      data-active={edge.active}
      data-lit={lit || undefined}
      data-dim={dim || undefined}
      aria-label={tagLabel(edge, ends)}
      aria-describedby={open ? ui.cardDomId : undefined}
      onMouseEnter={(e) => { ui.openCard(edge.id, e.currentTarget) }}
      onMouseLeave={() => { ui.closeCard(edge.id) }}
      onFocus={(e) => { ui.openCard(edge.id, e.currentTarget) }}
      onBlur={() => { ui.closeCard(edge.id) }}
      onClick={(e) => { ui.pinCard(edge.id, e.currentTarget) }}
      onKeyDown={(e) => {
        // Enter picks the receiving row (as a click on it would); Space and click open the card.
        if (e.key === 'Enter' && ends.toRow) {
          e.preventDefault()
          onSelect(ends.toRow)
        }
      }}
      className={cn(
        'nodrag nopan absolute top-0 left-0 inline-flex items-center justify-center gap-1 rounded-chip border text-data font-semibold whitespace-nowrap transition-opacity',
        edge.health === 'OK' ? 'tone-ok border-line bg-surface' : cn('chip-tone', meta.tone),
        edge.active ? 'text-fg' : 'border-dashed border-fg-2 text-fg-2',
        ui.compact ? 'px-0' : 'px-2',
        'data-[dim]:opacity-30 data-[lit]:ring-2 data-[lit]:ring-accent',
      )}
      style={{
        width: ui.compact ? COMPACT_W : route.tag.w,
        height: TAG_H,
        transform: `translate(${String(ui.compact ? route.tag.x + route.tag.w - COMPACT_W : route.tag.x)}px, ${String(route.tag.y)}px)`,
        pointerEvents: 'all',
      }}
    >
      <HealthIcon name={meta.icon} className="tone-fg size-3.5 shrink-0" />
      {!ui.compact && <span className="num">{tagWords(edge)}</span>}
    </button>
  )
}

function PathLinkEdge({ id, sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, data, markerEnd }: EdgeProps<LinkEdge>) {
  const ui = useContext(LinkUiContext)
  const edge = data?.edge
  const route = data?.route
  const [path] = getSmoothStepPath({
    sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, borderRadius: 8,
    ...(route && { centerX: route.trackX }),
  })
  if (!edge) return null
  const stroke = strokeOf(edge)
  const lit = ui.lit?.has(edge.id) === true
  const dim = ui.lit !== undefined && !lit
  return (
    <>
      {/* A canvas-coloured halo under the line: where two lines cross, the one on top reads as a bridge. */}
      <path d={path} fill="none" stroke="var(--bg-canvas)" strokeWidth={stroke.width + 6} strokeLinejoin="round" data-halo={edge.id} style={{ opacity: dim ? 0.3 : 1 }} />
      <BaseEdge
        id={id}
        path={path}
        interactionWidth={0}
        {...(markerEnd !== undefined && { markerEnd })}
        style={{
          stroke: HEALTH_STROKE[edge.health] ?? HEALTH_STROKE.OK,
          strokeWidth: lit ? stroke.width + 1 : stroke.width,
          opacity: dim ? stroke.opacity * 0.3 : stroke.opacity,
          ...(stroke.dash && { strokeDasharray: stroke.dash }),
        }}
      />
      <EdgeLabelRenderer>
        {route && <LinkTag edge={edge} ends={data.ends} route={route} onSelect={data.onSelect} />}
        {edge.broken && (
          <div
            role="img"
            aria-label="Broken: no signal reaches this input"
            title="Broken: no signal reaches this input"
            className="absolute flex size-5 items-center justify-center rounded-full bg-state-alarm text-on-state"
            style={{ transform: `translate(-110%, -50%) translate(${String(targetX)}px, ${String(targetY)}px)` }}
          >
            ✕
          </div>
        )}
      </EdgeLabelRenderer>
    </>
  )
}

function StubEdge({ id, sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, data }: EdgeProps<Edge<StubEdgeData, 'stub'>>) {
  const route = data?.route
  const [path] = getSmoothStepPath({
    sourceX, sourceY, targetX, targetY, sourcePosition, targetPosition, borderRadius: 8,
    ...(route && { centerX: route.trackX }),
  })
  return <BaseEdge id={id} path={path} interactionWidth={0} style={{ stroke: 'var(--text-muted)', strokeWidth: 1.5, strokeDasharray: '3 5' }} />
}

const nodeTypes = { hop: HopCard, stub: StubCard }
const edgeTypes = { link: PathLinkEdge, stub: StubEdge }

const ignore = () => undefined

/**
 * Where the handles of a card are, given up front: the edges can then be drawn at once, without waiting
 * for the browser to measure the card (and in tests, which have no layout).
 */
function handlesOf(hop: HopModel): NodeHandle[] {
  const out: NodeHandle[] = []
  hop.rows.forEach((row, i) => {
    const y = rowCenter(hop, i) - HANDLE / 2
    if (row.kind === 'input') {
      out.push({ id: row.id, type: 'target', position: Position.Left, x: -HANDLE / 2, y, width: HANDLE, height: HANDLE })
    } else if (row.kind === 'output' || row.kind === 'packager' || row.kind === 'collapsed') {
      out.push({ id: row.id, type: 'source', position: Position.Right, x: hop.width - HANDLE / 2, y, width: HANDLE, height: HANDLE })
    }
  })
  return out
}

function flowElements(
  model: FlowModel,
  layout: Layout,
  selectedId: string | undefined,
  onSelect: (row: RowModel) => void,
  onToggleLane: (key: string) => void,
  routing: Routing,
  ends: ReadonlyMap<string, EdgeEnds>,
): { nodes: (HopNode | StubNode)[]; edges: (LinkEdge | Edge<StubEdgeData>)[] } {
  const nodes: (HopNode | StubNode)[] = [
    ...model.hops.map((hop): HopNode => ({
      id: hop.key,
      type: 'hop',
      position: layout.get(hop.key) ?? { x: 0, y: 0 },
      width: hop.width,
      height: hop.height,
      handles: handlesOf(hop),
      data: { hop, selectedId, onSelect, onToggleLane },
      draggable: false,
      selectable: false,
    })),
    ...model.stubs.map((stub): StubNode => ({
      id: stubKey(stub.id),
      type: 'stub',
      position: layout.get(stubKey(stub.id)) ?? { x: 0, y: 0 },
      width: STUB_W,
      height: STUB_H,
      handles: [{ id: 'out', type: 'source', position: Position.Right, x: STUB_W - HANDLE / 2, y: STUB_H / 2 - HANDLE / 2, width: HANDLE, height: HANDLE }],
      data: { stub },
      draggable: false,
      selectable: false,
    })),
  ]
  // Paint order is the order of the array (a positive zIndex would put the lines over the cards): standby lines
  // first, then the carrying ones, the worse health on top, so a bus of mixed health shows its worst line.
  const paint = (e: EdgeModel) => (e.active ? 5 : 0) + 4 - severityRank(e.health)
  const edges: (LinkEdge | Edge<StubEdgeData>)[] = [
    ...model.stubs.map((stub): Edge<StubEdgeData> => {
      const route = routing.stubs.get(`edge:${stubKey(stub.id)}`)
      return {
        id: `edge:${stubKey(stub.id)}`,
        type: 'stub',
        source: stubKey(stub.id),
        sourceHandle: 'out',
        target: stub.target,
        targetHandle: stub.targetHandle,
        data: { ...(route && { route }) },
        selectable: false,
      }
    }),
    ...[...model.edges]
      .sort((a, b) => paint(a) - paint(b))
      .map((edge): LinkEdge => {
        const route = routing.routes.get(edge.id)
        return {
          id: edge.id,
          type: 'link',
          source: edge.source,
          target: edge.target,
          sourceHandle: edge.sourceHandle,
          targetHandle: edge.targetHandle,
          data: { edge, ...(route && { route }), ends: ends.get(edge.id) as EdgeEnds, onSelect },
          selectable: false,
        }
      }),
  ]
  return { nodes, edges }
}

function FitButton({ layoutKey }: { layoutKey: unknown }) {
  const { fitView } = useReactFlow()
  // Fit once after every layout, so a change of path or of the standby filter shows all of it.
  useEffect(() => {
    const frame = requestAnimationFrame(() => { void fitView({ padding: 0.08, maxZoom: 1 }) })
    return () => { cancelAnimationFrame(frame) }
  }, [fitView, layoutKey])
  return (
    <Button onClick={() => { void fitView({ padding: 0.08, maxZoom: 1 }) }} aria-label="Fit the path to the view">
      <Maximize className="size-4" aria-hidden="true" />
      Fit
    </Button>
  )
}

interface PathDiagramProps {
  path: ServicePath
  showStandby: boolean
  selectedId?: string
  onSelect: (row: RowModel) => void
  /** An edge ID the links table points at: its line lights up and the others dim. */
  highlightedLink?: string
  /** The path of a merged service: who owns what. */
  shared?: SharedContext
}

/** The lane that holds an output, so selecting one of a collapsed lane's outputs opens the lane. */
function laneKeyOf(path: ServicePath, id: string | undefined): string | undefined {
  if (id === undefined) return undefined
  for (const stage of path.stages) {
    for (const hop of stage.hops) {
      const lane = hop.lanes?.find((l) => l.outputs.includes(id))
      if (lane) return laneKey(hopKey(stage, hop), lane.id)
    }
  }
  return undefined
}

interface CardAnchor {
  /** The tag the card belongs to, relative to the diagram's box. */
  left: number
  top: number
  width: number
  height: number
  /** Size of the diagram's box when the card opened, to keep the card inside it. */
  boxW: number
  boxH: number
}

const CARD_W = 288

/** The one floating card: everything about a link, near its tag (on hover or focus, or pinned by a click). */
function LinkCard({ id, edge, ends, anchor }: { id: string; edge: EdgeModel; ends: EdgeEnds; anchor: CardAnchor }) {
  const left = Math.max(4, Math.min(anchor.left + anchor.width / 2 - CARD_W / 2, anchor.boxW - CARD_W - 4))
  const above = anchor.top > 190
  return (
    <div
      id={id}
      role="tooltip"
      data-link-card={edge.id}
      className="pointer-events-none absolute z-20 rounded-card border border-line bg-surface p-3 text-data shadow-raised"
      style={{ width: CARD_W, left, ...(above ? { bottom: anchor.boxH - anchor.top + 6 } : { top: anchor.top + anchor.height + 6 }) }}
    >
      <div className="mb-1.5 flex flex-wrap items-center gap-2">
        <span className="num font-semibold">{[edge.protocol, edge.address].filter(Boolean).join(' ') || 'Link'}</span>
        <StateBadge state={edge.health} />
      </div>
      <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5">
        <dt className="text-fg-2">Protocol</dt>
        <dd>{edge.protocol || 'not reported'}</dd>
        <dt className="text-fg-2">Address</dt>
        <dd className="num">{edge.address || 'not reported'}</dd>
        <dt className="text-fg-2">Bitrate</dt>
        <dd className="num">{edge.bitrate === undefined ? 'not reported' : formatBitrate(edge.bitrate)}</dd>
        <dt className="text-fg-2">Role</dt>
        <dd>
          {ends.role.toUpperCase()} input, {edge.active ? 'carrying the service' : 'standby'}
          {edge.ambiguous && ', ambiguous: several devices could feed it'}
        </dd>
        <dt className="text-fg-2">From</dt>
        <dd className="num">
          {ends.fromDevice} · {ends.fromLabel}
        </dd>
        <dt className="text-fg-2">To</dt>
        <dd className="num">
          {ends.toDevice} · {ends.toLetter ? `${ends.toLetter} ` : ''}
          {ends.toLabel}
        </dd>
      </dl>
    </div>
  )
}

/** Dev only: tags that overlap each other or a card are a bug of the routing; say so in the console. */
function warnOnOverlap(box: HTMLElement | null) {
  if (!box) return
  const rects = (sel: string) =>
    [...box.querySelectorAll<HTMLElement>(sel)]
      .map((el) => ({ id: el.dataset.edge ?? el.dataset.hop ?? '', r: el.getBoundingClientRect() }))
      .filter((x) => x.r.width > 0 && x.r.height > 0)
  const tags = rects('button[data-edge]')
  const cards = rects('[data-hop]')
  const meet = (a: DOMRect, b: DOMRect) => a.left < b.right - 0.5 && b.left < a.right - 0.5 && a.top < b.bottom - 0.5 && b.top < a.bottom - 0.5
  const clashes: string[] = []
  tags.forEach((a, i) => {
    for (const b of tags.slice(i + 1)) if (meet(a.r, b.r)) clashes.push(`${a.id} / ${b.id}`)
    for (const c of cards) if (meet(a.r, c.r)) clashes.push(`${a.id} on card ${c.id}`)
  })
  if (clashes.length > 0) console.warn('[path] link tags overlap:', clashes.join('; '))
}

function Diagram({ path, showStandby, selectedId, onSelect, highlightedLink, shared }: PathDiagramProps) {
  const [opened, setOpened] = useState<ReadonlySet<string>>(() => new Set())
  const onToggleLane = useCallback((key: string) => {
    setOpened((cur) => {
      const next = new Set(cur)
      if (!next.delete(key)) next.add(key)
      return next
    })
  }, [])
  // Selecting an output of a closed lane opens the lane once; the operator can close it again.
  const selectedLane = laneKeyOf(path, selectedId)
  const [seenLane, setSeenLane] = useState<string | undefined>(undefined)
  if (selectedLane !== seenLane) {
    setSeenLane(selectedLane)
    if (selectedLane !== undefined) setOpened((cur) => new Set(cur).add(selectedLane))
  }
  const model = useMemo(
    () => buildModel(path, showStandby, { expanded: opened, ...(shared && { shared }) }),
    [path, showStandby, opened, shared],
  )
  const [placed, setPlaced] = useState<{ model: FlowModel; layout: Layout } | undefined>(undefined)
  useEffect(() => {
    let cancelled = false
    void layoutFlow(model).then((layout) => {
      if (!cancelled) setPlaced({ model, layout })
    })
    return () => { cancelled = true }
  }, [model])

  // Until the new layout is ready the previous one stays on screen, so a toggle or an update does not flash.
  const ready = placed
  // Routes are worked out once per layout; selecting or hovering never redoes them.
  const routing = useMemo(() => (ready ? routeLinks(ready.model, ready.layout) : undefined), [ready])
  const ends = useMemo(() => (ready ? edgeEnds(ready.model) : new Map<string, EdgeEnds>()), [ready])
  const { nodes, edges } = useMemo(
    () =>
      ready && routing
        ? flowElements(ready.model, ready.layout, selectedId, onSelect, onToggleLane, routing, ends)
        : { nodes: [], edges: [] },
    [ready, routing, ends, selectedId, onSelect, onToggleLane],
  )
  const height = useMemo(() => {
    if (!ready) return 320
    let bottom = 0
    for (const hop of ready.model.hops) bottom = Math.max(bottom, (ready.layout.get(hop.key)?.y ?? 0) + hop.height)
    return Math.min(Math.max(bottom + 48, 280), 720)
  }, [ready])

  // Which links light up: the row under the pointer or focus first, then a tag or a row of the links table,
  // then the selected row; every other link dims.
  const [rowLinks, setRowLinks] = useState<ReadonlyMap<string, ReadonlySet<string>>>(() => new Map())
  const lightRows = useCallback((hop: string, rows: ReadonlySet<string> | undefined) => {
    setRowLinks((cur) => {
      if (!rows && !cur.has(hop)) return cur
      const next = new Map(cur)
      if (rows) next.set(hop, rows)
      else next.delete(hop)
      return next
    })
  }, [])
  const [card, setCard] = useState<{ id: string; pinned: boolean; anchor: CardAnchor } | undefined>(undefined)
  const boxRef = useRef<HTMLDivElement>(null)
  const cardDomId = useId()
  const anchorOf = useCallback((el: HTMLElement): CardAnchor => {
    const box = boxRef.current?.getBoundingClientRect()
    const r = el.getBoundingClientRect()
    return {
      left: r.left - (box?.left ?? 0),
      top: r.top - (box?.top ?? 0),
      width: r.width,
      height: r.height,
      boxW: boxRef.current?.clientWidth ?? 0,
      boxH: boxRef.current?.clientHeight ?? 0,
    }
  }, [])
  const openCard = useCallback((id: string, el: HTMLElement) => {
    setCard((cur) => ({ id, pinned: cur?.id === id && cur.pinned, anchor: anchorOf(el) }))
  }, [anchorOf])
  const closeCard = useCallback((id: string) => {
    setCard((cur) => (cur && cur.id === id && !cur.pinned ? undefined : cur))
  }, [])
  const pinCard = useCallback((id: string, el: HTMLElement) => {
    setCard((cur) => (cur?.id === id && cur.pinned ? undefined : { id, pinned: true, anchor: anchorOf(el) }))
  }, [anchorOf])
  // A pinned card goes with Escape, a click anywhere else, or a pan or zoom of the diagram.
  const pinned = card?.pinned === true
  useEffect(() => {
    if (!pinned) return
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') setCard(undefined) }
    const onDown = (e: PointerEvent) => {
      if (e.target instanceof Element && e.target.closest('[data-edge], [data-link-card]')) return
      setCard(undefined)
    }
    document.addEventListener('keydown', onKey)
    document.addEventListener('pointerdown', onDown)
    return () => {
      document.removeEventListener('keydown', onKey)
      document.removeEventListener('pointerdown', onDown)
    }
  }, [pinned])

  const lit = useMemo(() => {
    if (!ready) return undefined
    const edgesOf = (rows: ReadonlySet<string>) => {
      const out = new Set<string>()
      for (const e of ready.model.edges) if (rows.has(e.sourceHandle) || rows.has(e.targetHandle)) out.add(e.id)
      return out.size > 0 ? out : undefined
    }
    const pointed = new Set<string>()
    for (const rows of rowLinks.values()) for (const r of rows) pointed.add(r)
    const fromPointer = pointed.size > 0 ? edgesOf(pointed) : undefined
    if (fromPointer) return fromPointer
    const link = highlightedLink ?? card?.id
    if (link !== undefined) return new Set([link])
    const row = selectedId === undefined ? undefined : ready.model.hops.flatMap((h) => h.rows).find((r) => r.id === selectedId)
    return row ? edgesOf(new Set(row.chain ?? [row.id])) : undefined
  }, [ready, rowLinks, highlightedLink, card?.id, selectedId])
  const compact = useStore((st) => st.transform[2] < COMPACT_ZOOM)
  const dismissSwitch = useDismissSwitch()
  const ui = useMemo<LinkUi>(
    () => ({ lit, compact, cardId: card?.id, cardDomId, openCard, closeCard, pinCard }),
    [lit, compact, card?.id, cardDomId, openCard, closeCard, pinCard],
  )

  useEffect(() => {
    if (!import.meta.env.DEV || !ready) return
    // The browser has measured the tags a moment after React Flow placed them.
    const timer = window.setTimeout(() => { warnOnOverlap(boxRef.current) }, 800)
    return () => { window.clearTimeout(timer) }
  }, [ready, compact])

  if (!ready) return <SkeletonRows rows={5} label="Laying out the path" />
  const cardEdge = card ? ready.model.edges.find((e) => e.id === card.id) : undefined
  const cardEnds = card ? ends.get(card.id) : undefined
  return (
    <div
      ref={boxRef}
      role="group"
      aria-label="Service path diagram"
      className="relative overflow-hidden rounded-card border border-line bg-canvas"
      style={{ height }}
    >
      <LinkLightContext.Provider value={lightRows}>
        <LinkUiContext.Provider value={ui}>
          <ReactFlow
            nodes={nodes}
            edges={edges}
            nodeTypes={nodeTypes}
            edgeTypes={edgeTypes}
            nodesDraggable={false}
            nodesConnectable={false}
            nodesFocusable={false}
            edgesFocusable={false}
            elementsSelectable={false}
            // A node that is neither selectable nor draggable gets pointer-events: none, which would also
            // switch off the rows inside the cards; a click handler (that does nothing) keeps them live.
            onNodeClick={ignore}
            onMoveStart={() => {
              setCard((cur) => (cur?.pinned ? undefined : cur))
              dismissSwitch()
            }}
            minZoom={0.2}
            maxZoom={1.5}
            fitView
            fitViewOptions={{ padding: 0.08, maxZoom: 1 }}
          >
            <Panel position="top-right">
              <FitButton layoutKey={ready} />
            </Panel>
          </ReactFlow>
        </LinkUiContext.Provider>
      </LinkLightContext.Provider>
      {card && cardEdge && cardEnds && (
        <LinkCard id={cardDomId} edge={cardEdge} ends={cardEnds} anchor={card.anchor} />
      )}
    </div>
  )
}

/** The path as a diagram (React Flow, laid out left to right by ELK). The default export is what `React.lazy` loads. */
export default function PathDiagram(props: PathDiagramProps) {
  return (
    <ReactFlowProvider>
      <Diagram {...props} />
    </ReactFlowProvider>
  )
}
