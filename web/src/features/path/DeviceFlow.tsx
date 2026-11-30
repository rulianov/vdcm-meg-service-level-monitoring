import { Link } from '@tanstack/react-router'
import { Minus, Plus, ScanLine } from 'lucide-react'
import { Fragment, useCallback, useId, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent, type PointerEvent, type RefObject } from 'react'
import type { ServicePath } from '@/api/path'
import { HealthIcon } from '@/components/icons'
import { Button } from '@/components/ui/Button'
import { StateBadge } from '@/components/ui/StateBadge'
import { HEALTH_META } from '@/domain/health'
import { useDismissSwitch } from '@/features/actions/PathSwitch'
import { cn } from '@/lib/cn'
import { NodeView, WireMark } from './FlowNode'
import { CrossWires, WireMarkers, WirePill } from './FlowWires'
import {
  CARDS,
  STACK,
  layoutFlow,
  layoutPath,
  orientationFor,
  pillWidth,
  type CardSpec,
  type FlowLayout,
  type Orientation,
  type PathLayout,
} from './flowLayout'
import { BackupBox, BackupChips, BackupRibbonStrip } from './BackupParts'
import { GroupBox } from './GroupBox'
import { boxTextWidth, groupHeight, type GroupView } from './groups'
import { WhyButton } from './ExplainDrawer'
import { buildFlow, foldKeyOf, traceAcross, type FlowEdge, type FlowHop, type FlowLink, type Trace } from './flowModel'
import { redGeometry, type RedGeometry } from './redundancy/geometry'
import { RedundancyCard } from './redundancy/RedundancyCard'
import { buildScene, sceneReason, type Scene } from './redundancyScene'
import { ACTIVE_ACTIVE_MARK, ACTIVE_ACTIVE_TITLE, LEG_LABEL, REASON_TEXT, RECEIVE_ONLY_CHIP, tagLabel, type RowModel, type SharedContext } from './model'
import { COMPACT_ZOOM, tagWords } from './routing'

/*
 * The flow view of the Path tab (docs/UI_DESIGN.md §4.3, "Flow view"). One card per device, the blocks of the device as the
 * stored graph has them inside it, and the links between devices as curves from the output block of one card to the input
 * block of the next: the stages run left to right (a main and its backup or pool legs stacked in one column), or, in a
 * narrow container (under 720 px), top to bottom with a short connector between one card and the next. Layout and graph
 * are pure (flowLayout.ts, flowModel.ts); this file draws them.
 */

export interface DeviceFlowProps {
  path: ServicePath
  showStandby: boolean
  selectedId?: string
  onSelect: (row: RowModel) => void
  /** Escape on a block clears the selection. */
  onClear?: () => void
  /** An edge ID the links table points at: its chip lights up. */
  highlightedLink?: string
  /** The path of a merged service: who owns what. */
  shared?: SharedContext
  /** The link (stored edge ID) picked in the diagram: its detail is in the panel below. */
  selectedLinkId?: string
  onSelectLink?: (id: string) => void
}

/** Border of a card (`border-2`): the blocks sit inside it. */
const BORDER = 2
/**
 * Below this fit the picture is not shrunk any more: it scrolls sideways (the zoom buttons go on from there). It is the
 * zoom below which the Make active button leaves the cards, so a standby input is never out of reach at the first look.
 */
const FIT_FLOOR = COMPACT_ZOOM
const MIN_SCALE = 0.3
const MAX_SCALE = 1.5
const ZOOM_STEP = 1.25

/** The width of an element, kept up to date. Before the first measurement it is `fallback`. */
function useElementWidth(ref: RefObject<HTMLElement | null>, fallback: number): number {
  const [width, setWidth] = useState(0)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const read = () => { setWidth(el.clientWidth) }
    read()
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(read)
    observer.observe(el)
    return () => { observer.disconnect() }
  }, [ref])
  return width > 0 ? width : fallback
}

/** Curved wires of one device: the carrying ones pulse, a standby one is dashed, a broken one is red and dashed. */
function Wires({ hop, layout, lit }: { hop: FlowHop; layout: FlowLayout; lit: Trace | undefined }) {
  const uid = useId().replaceAll(':', '')
  const byId = new Map(hop.edges.map((e) => [e.id, e]))
  const marker = (name: string) => `${uid}-${name}`
  return (
    <svg width={layout.width} height={layout.height} aria-hidden="true" className="pointer-events-none absolute top-0 left-0 z-[1] overflow-visible">
      <WireMarkers uid={uid} />
      {layout.edges.map((re) => {
        const e = byId.get(re.id)
        if (!e) return null
        const traced = lit?.edges.has(e.id) === true
        const dim = lit !== undefined && !traced
        const unknown = e.pairing === 'unknown'
        const kind = traced && e.state === 'ok' ? 'trace' : e.state === 'broken' ? 'broken' : e.state === 'dead' ? 'dead' : 'ok'
        const stroke =
          e.state === 'broken' ? 'var(--state-alarm)' : e.state === 'dead' ? 'var(--flow-affected)' : traced ? 'var(--accent)' : 'var(--flow-wire)'
        return (
          <g
            key={e.id}
            data-edge={e.id}
            data-state={e.state}
            data-pairing={e.pairing === 'unknown' ? 'unknown' : undefined}
            data-lit={traced || undefined}
            data-dim={dim || undefined}
            className={cn('transition-opacity', dim && 'opacity-20')}
          >
            {/* A canvas-coloured halo under the wire: where two cross, the one on top reads as a bridge. */}
            <path d={re.d} fill="none" strokeWidth={7} strokeLinejoin="round" style={{ stroke: 'var(--bg-canvas)' }} />
            <path
              d={re.d}
              fill="none"
              strokeLinecap="round"
              strokeWidth={traced ? 3 : 2.2}
              markerEnd={`url(#${marker(kind)})`}
              {...(e.state === 'standby' && { strokeDasharray: '5 6' })}
              {...(unknown && e.state !== 'standby' && { strokeDasharray: '1.5 5' })}
              {...(e.state === 'broken' && { strokeDasharray: '3 5' })}
              {...(e.state === 'dead' && { strokeDasharray: '2 6' })}
              style={{ stroke, opacity: e.state === 'standby' || e.state === 'dead' || unknown ? 0.7 : 1 }}
            />
            {e.state === 'ok' && !unknown && (
              <path
                d={re.d}
                data-pulse
                fill="none"
                strokeLinecap="round"
                strokeWidth={2.4}
                strokeDasharray="0.1 12"
                className="animate-[flow-dash_1.1s_linear_infinite] motion-reduce:animate-none"
                style={{ stroke: 'var(--flow-pulse)' }}
              />
            )}
          </g>
        )
      })}
    </svg>
  )
}

/** A link that cannot be drawn as a wire (an end that is not drawn): a chip on the card it ends in, named like the Table's tag. */
function LinkChip({ link, lit, onSelect, onLight }: { link: FlowLink; lit: boolean; onSelect: (row: RowModel) => void; onLight: (id: string | undefined, via: 'hover' | 'focus') => void }) {
  const { edge, ends } = link
  const meta = HEALTH_META[edge.health]
  return (
    <li className="flex h-[30px] items-center gap-1.5">
      <button
        type="button"
        data-edge={edge.id}
        data-active={edge.active}
        data-lit={lit || undefined}
        aria-label={tagLabel(edge, ends)}
        title={tagLabel(edge, ends)}
        onClick={() => { if (ends.toRow) onSelect(ends.toRow) }}
        onMouseEnter={() => { onLight(link.toId, 'hover') }}
        onMouseLeave={() => { onLight(undefined, 'hover') }}
        onFocus={() => { onLight(link.toId, 'focus') }}
        onBlur={() => { onLight(undefined, 'focus') }}
        className={cn(
          'inline-flex max-w-full items-center gap-1.5 rounded-chip border bg-surface px-2 py-0.5 text-data font-semibold',
          edge.health === 'OK' ? 'tone-ok border-line' : cn('chip-tone', meta.tone),
          edge.active ? 'text-fg' : 'border-dashed border-fg-2 text-fg-2',
          lit && 'ring-2 ring-accent',
        )}
      >
        <HealthIcon name={meta.icon} className="tone-fg size-3.5 shrink-0" />
        <span className="num shrink-0">{tagWords(edge)}</span>
        <span className="min-w-0 truncate font-normal text-fg-2">
          from {ends.fromDevice} · {ends.fromLabel}
          {ends.toLetter ? ` → ${ends.toLetter}` : ''}
        </span>
      </button>
      {edge.broken && (
        <span role="img" aria-label="Broken: no signal reaches this input" title="Broken: no signal reaches this input" className="inline-flex size-5 items-center justify-center rounded-full bg-state-alarm text-on-state">
          ✕
        </span>
      )}
    </li>
  )
}


/** The fixed rows of a card above its blocks: header, note, and what is listed before the flow (group boxes, chips, stubs, folds). */
function chromeOf(
  hop: FlowHop,
  narrow: boolean,
  textW: number,
): { head: number; ribbon: number; note: number; extras: number; total: number; groups: { group: GroupView; height: number }[]; textW: number } {
  const opened = hop.folds.filter((f) => f.open).length
  const groups = hop.groups.filter((g) => g.boxed).map((group) => ({ group, height: groupHeight(group, textW) }))
  const items = hop.incoming.length + hop.stubs.length + opened + hop.pairingNotes.length + groups.length
  const stubsH = hop.stubs.reduce((sum, s) => sum + (s.backup ? CARDS.backupBox : CARDS.stub), 0)
  const groupsH = groups.reduce((sum, g) => sum + g.height, 0)
  const extras =
    items === 0
      ? 0
      : hop.incoming.length * CARDS.chip + stubsH + groupsH + opened * CARDS.fold + hop.pairingNotes.length * CARDS.pairNote + (items - 1) * 6 + CARDS.extrasPad + 1
  const head = narrow ? CARDS.headNarrow : CARDS.head
  const note = hop.note ? CARDS.note : 0
  const ribbon = hop.ribbons.length * CARDS.ribbon
  return { head, ribbon, note, extras, total: head + ribbon + note + extras, groups, textW }
}

interface CardBox {
  hop: FlowHop
  inner: FlowLayout
  chrome: ReturnType<typeof chromeOf>
  spec: CardSpec
}

/** A hop with redundancy groups drawn as signal lanes (redundancy/): its own card, sized by `redGeometry`. */
interface RedBox {
  hop: FlowHop
  spec: CardSpec
  red: { scene: Scene; geo: RedGeometry }
}

const isRed = (c: CardBox | RedBox): c is RedBox => 'red' in c

function redBox(hop: FlowHop, scene: Scene): RedBox {
  const geo = redGeometry(scene)
  return { hop, spec: { key: hop.key, stage: hop.stageIndex, w: geo.w, h: geo.h, ports: geo.ports }, red: { scene, geo } }
}

/** The size of a card and where its blocks are inside it, from the layout of its blocks. */
function cardBox(hop: FlowHop, inner: FlowLayout, narrow: boolean): CardBox {
  const hasBody = hop.nodes.length > 0
  const bodyW = hasBody ? inner.width : 0
  const w = Math.max(narrow ? 0 : CARDS.minW, bodyW) + 2 * BORDER
  const chrome = chromeOf(hop, narrow, boxTextWidth(w - 2 * BORDER))
  const h = 2 * BORDER + chrome.total + (hasBody ? 1 + inner.height : 0)
  const ports = new Map<string, { x: number; y: number; w: number; h: number }>()
  for (const [id, b] of inner.boxes) ports.set(id, { x: BORDER + b.x, y: BORDER + chrome.total + 1 + b.y, w: b.w, h: b.h })
  return { hop, inner, chrome, spec: { key: hop.key, stage: hop.stageIndex, w, h, ports } }
}

interface FrameProps {
  card: CardBox
  x: number
  y: number
  w: number
  scale: number
  lit: Trace | undefined
  selectedId: string | undefined
  highlightedLink: string | undefined
  onSelect: (row: RowModel) => void
  onToggleFold: (key: string) => void
  onLight: (id: string | undefined, via: 'hover' | 'focus') => void
}

function CardFrame({ card, x, y, w, scale, lit, selectedId, highlightedLink, onSelect, onToggleFold, onLight }: FrameProps) {
  const { hop, inner, chrome } = card
  const compact = scale < COMPACT_ZOOM
  const edgeById = new Map(hop.edges.map((e): [string, FlowEdge] => [e.id, e]))
  const openFolds = hop.folds.filter((f) => f.open)
  return (
    <section
      data-hop={hop.key}
      data-active={hop.active}
      data-receive-only={hop.receiveOnly || undefined}
      data-backup={hop.ribbons.length > 0 ? hop.ribbons.map((r) => r.serviceId).join(' ') : undefined}
      role="group"
      aria-label={`${hop.vdcmName}${hop.redundant ? ` ${LEG_LABEL[hop.leg]}` : ''}`}
      style={{ left: x, top: y, width: w, height: card.spec.h }}
      className={cn('absolute overflow-hidden rounded-card bg-surface', hop.active ? 'border-2 border-fg-2' : 'border-2 border-dashed border-line')}
    >
      <header style={{ height: chrome.head }} className="flex flex-wrap content-center items-center gap-x-1.5 gap-y-1 overflow-hidden px-3">
        <Link to="/devices/$id" params={{ id: hop.vdcmId }} className="min-w-0 max-w-full truncate font-semibold text-accent underline-offset-2 hover:underline">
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
        <span className="ml-auto">
          <StateBadge state={hop.health} />
        </span>
      </header>
      {hop.ribbons.map((r) => (
        <BackupRibbonStrip key={r.serviceId} ribbon={r} height={CARDS.ribbon} />
      ))}
      {hop.note && (
        <p style={{ height: chrome.note }} title={hop.note} className="truncate px-3 text-data text-fg-2">
          {hop.note}
        </p>
      )}

      {chrome.extras > 0 && (
        <div style={{ height: chrome.extras }} className="flex flex-col gap-1.5 overflow-hidden border-t border-line px-3 py-2">
          {chrome.groups.map((g) => (
            <GroupBox key={g.group.id} group={g.group} textW={chrome.textW} height={g.height} />
          ))}
          {hop.incoming.length > 0 && (
            <ul aria-label={`Connections into ${hop.vdcmName}`} className="flex flex-col gap-1.5">
              {hop.incoming.map((l) => (
                <LinkChip key={l.edge.id} link={l} lit={highlightedLink === l.edge.id} onSelect={onSelect} onLight={onLight} />
              ))}
            </ul>
          )}
          {hop.stubs.map((s) => s.backup ? (
            <BackupBox key={s.id} backup={s.backup} entityId={s.targetHandle} id={s.id} height={CARDS.backupBox} />
          ) : (
            <div
              key={s.id}
              role="note"
              data-stub={s.id}
              style={{ height: CARDS.stub }}
              className="flex shrink-0 flex-col gap-0.5 overflow-y-auto rounded-card border-2 border-dashed border-line bg-canvas px-3 py-2 text-data text-fg-2"
            >
              <span className="font-semibold text-fg">Unresolved</span>
              <span>{REASON_TEXT[s.reason]}</span>
              <WhyButton entityId={s.targetHandle} />
              {s.candidates.length > 0 && (
                <span className="num [overflow-wrap:anywhere]" title={s.candidates.map((c) => `${c.vdcmName} ${c.label}`).join('; ')}>
                  {s.candidates.length} candidate{s.candidates.length === 1 ? '' : 's'}: {s.candidates.map((c) => `${c.vdcmName} ${c.label}`).join('; ')}
                </span>
              )}
            </div>
          ))}
          {hop.pairingNotes.map((n) => (
            <p
              key={n.lane}
              role="note"
              data-pairing-note={n.lane}
              title={n.detail}
              aria-label={n.detail}
              style={{ height: CARDS.pairNote }}
              className="shrink-0 overflow-hidden rounded-card border-2 border-dotted border-fg-2 bg-canvas px-3 py-1.5 text-data text-fg-2"
            >
              {n.text}
            </p>
          ))}
          {openFolds.map((f) => (
            <Button key={f.key} aria-expanded className="shrink-0 self-start text-data" style={{ height: CARDS.fold - 6 }} onClick={() => { onToggleFold(f.key) }}>
              Fold the {f.count} outputs of {f.label}
            </Button>
          ))}
        </div>
      )}

      {hop.nodes.length > 0 && (
        <div
          data-body
          className="relative border-t border-line bg-canvas"
          style={{
            height: inner.height + 1,
            backgroundImage: 'radial-gradient(circle at 1px 1px, color-mix(in srgb, var(--text-muted) 30%, transparent) 1px, transparent 1.4px)',
            backgroundSize: '22px 22px',
          }}
        >
          <Wires hop={hop} layout={inner} lit={lit} />
          {inner.edges.map((re) => {
            const e = edgeById.get(re.id)
            return e ? <WireMark key={re.id} hop={hop} edge={e} x={re.mid.x} y={re.mid.y} dim={lit !== undefined && !lit.edges.has(e.id)} /> : null
          })}
          {inner.order.map((id) => {
            const node = hop.nodes.find((n) => n.id === id)
            const box = inner.boxes.get(id)
            if (!node || !box) return null
            return (
              <NodeView
                key={id}
                hop={hop}
                node={node}
                box={box}
                selected={selectedId === id}
                dim={lit !== undefined && !lit.nodes.has(id)}
                compact={compact}
                onSelect={onSelect}
                onToggleFold={onToggleFold}
                onLight={onLight}
              />
            )
          })}
        </div>
      )}
    </section>
  )
}

/** The path as a flow of functional blocks, the devices wired across. */
export default function DeviceFlow({ path, showStandby, selectedId, onSelect, onClear, highlightedLink, shared, selectedLinkId, onSelectLink }: DeviceFlowProps) {
  const rootRef = useRef<HTMLDivElement>(null)
  const containerWidth = useElementWidth(rootRef, 1000)
  const orientation: Orientation = orientationFor(containerWidth)
  const narrow = orientation === 'v'
  const available = Math.max(containerWidth - 4, 260)

  const [opened, setOpened] = useState<ReadonlySet<string>>(() => new Set())
  const toggleFold = useCallback((key: string) => {
    setOpened((cur) => {
      const next = new Set(cur)
      if (!next.delete(key)) next.add(key)
      return next
    })
  }, [])
  // Picking an output of a folded lane opens the lane once; the operator can fold it again.
  const selectedLane = foldKeyOf(path, selectedId)
  const [seenLane, setSeenLane] = useState<string | undefined>(undefined)
  if (selectedLane !== seenLane) {
    setSeenLane(selectedLane)
    if (selectedLane !== undefined) setOpened((cur) => new Set(cur).add(selectedLane))
  }

  const graph = useMemo(
    () => buildFlow(path, showStandby, { opened, ...(shared && { shared }) }),
    [path, showStandby, opened, shared],
  )
  // Each card: the layout of its blocks, then all the cards with the links between them.
  // A hop with groups is drawn as signal lanes; a hop the lanes cannot draw whole, and any hop in a narrow container (under 720 px, where the
  // outline of classic cards is used), stays a classic card.
  const scenes = useMemo(() => {
    const m = new Map<string, Scene>()
    if (narrow) return m
    for (const h of graph.hops) {
      const sc = buildScene(h, graph, { absorb: true })
      if (sc) m.set(h.key, sc)
    }
    return m
  }, [graph, narrow])
  const notDrawn = useMemo(
    () =>
      narrow
        ? []
        : graph.hops.flatMap((h) => {
            const why = scenes.has(h.key) ? undefined : sceneReason(h, graph, { absorb: true })
            return why === undefined ? [] : [`${h.vdcmName} is drawn as a classic card: ${why}.`]
          }),
    [graph, narrow, scenes],
  )
  // The device that feeds the main of a redundancy card is drawn inside it: it has no card of its own.
  const absorbed = useMemo(() => new Set([...scenes.values()].flatMap((sc) => (sc.up ? [sc.up.hop.key] : []))), [scenes])
  const cards = useMemo(() => {
    const innerWidth = available - STACK.padX - STACK.padR - 2 * BORDER
    return graph.hops
      .filter((h) => !absorbed.has(h.key))
      .map((h): CardBox | RedBox => {
        const sc = scenes.get(h.key)
        if (sc) return redBox(h, sc)
        return cardBox(h, layoutFlow(h.nodes, h.edges, { orientation, width: innerWidth }), narrow)
      })
  }, [graph, orientation, narrow, available, scenes, absorbed])
  const layout: PathLayout = useMemo(
    () =>
      layoutPath(
        cards.map((c) => c.spec),
        graph.wires.filter((w) => !absorbed.has(w.fromHop)).map((w) => ({ id: w.id, fromCard: w.fromHop, fromNode: w.fromId, toCard: w.toHop, toNode: w.toId, pillW: pillWidth(w.text) })),
        { orientation, width: available },
      ),
    [cards, graph, orientation, available, absorbed],
  )
  const cardByKey = useMemo(() => new Map(cards.map((c) => [c.hop.key, c])), [cards])
  const wireById = useMemo(() => new Map(graph.wires.map((w) => [w.id, w])), [graph])
  const routedById = useMemo(() => new Map(layout.wires.map((r) => [r.id, r])), [layout])

  const fit = orientation === 'h' ? Math.min(1, Math.max(FIT_FLOOR, available / Math.max(1, layout.width))) : 1
  const [zoom, setZoom] = useState(1)
  const scale = orientation === 'h' ? Math.min(MAX_SCALE, Math.max(MIN_SCALE, fit * zoom)) : 1
  const dismissSwitch = useDismissSwitch()
  const zoomBy = (factor: number) => {
    dismissSwitch()
    setZoom((z) => Math.min(MAX_SCALE / fit, Math.max(MIN_SCALE / fit, z * factor)))
  }

  // What lights up: the pointer first, then keyboard focus, then the selection (a link, or a block), then the links table.
  const [hover, setHover] = useState<string | undefined>(undefined)
  const [focus, setFocus] = useState<string | undefined>(undefined)
  const onLight = useCallback((id: string | undefined, via: 'hover' | 'focus') => {
    if (via === 'hover') setHover(id)
    else setFocus(id)
  }, [])
  const activeId = hover ?? focus ?? selectedLinkId ?? selectedId ?? highlightedLink
  const lit = useMemo(() => (activeId === undefined ? undefined : traceAcross(graph, activeId)), [graph, activeId])
  const selectLink = useCallback((id: string) => { onSelectLink?.(id) }, [onSelectLink])

  // Drag the background to pan a picture that is wider than the view.
  const pan = useRef<{ x: number; left: number } | undefined>(undefined)
  const onPointerDown = (e: PointerEvent<HTMLDivElement>) => {
    const el = e.currentTarget
    if (e.button !== 0 || (e.target instanceof Element && e.target.closest('button, a, [data-hit]')) || el.scrollWidth <= el.clientWidth) return
    pan.current = { x: e.clientX, left: el.scrollLeft }
    el.setPointerCapture(e.pointerId)
    dismissSwitch()
  }
  const onPointerMove = (e: PointerEvent<HTMLDivElement>) => {
    if (pan.current) e.currentTarget.scrollLeft = pan.current.left - (e.clientX - pan.current.x)
  }
  const endPan = () => { pan.current = undefined }

  // The blocks in reading order, card after card: Up and Down walk it.
  const flat = useMemo(
    () =>
      layout.order.flatMap((k) => {
        const c = cardByKey.get(k)
        if (!c) return []
        return isRed(c) ? c.red.geo.order : c.inner.order.map((id) => ({ hop: k, id }))
      }),
    [layout, cardByKey],
  )
  const focusNode = (id: string) => {
    rootRef.current?.querySelector<HTMLElement>(`[data-flow-node][data-row-id="${CSS.escape(id)}"]`)?.focus()
  }
  // Arrow keys follow the signal, across the links too: Left and Right to what feeds and what follows, Up and Down along
  // the reading order. On a link: Left to its source block, Right to the block it feeds.
  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    const el = e.target instanceof Element ? e.target : null
    const pill = el?.closest<HTMLElement>('[data-wire]')
    if (pill) {
      const w = wireById.get(pill.dataset.wire ?? '')
      if (!w) return
      if (e.key === 'Escape') {
        if ((selectedLinkId !== undefined || selectedId !== undefined) && onClear) {
          e.preventDefault()
          onClear()
        }
      } else if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') {
        e.preventDefault()
        focusNode(e.key === 'ArrowRight' ? w.toId : w.fromId)
      }
      return
    }
    const target = el?.closest<HTMLElement>('[data-flow-node]')
    if (!target) return
    const id = target.dataset.rowId ?? ''
    const hop = graph.hops.find((h) => h.key === target.dataset.hopKey)
    const node = hop?.nodes.find((n) => n.id === id)
    if (!hop || !node) return
    if (e.key === 'Escape') {
      if ((selectedId !== undefined || selectedLinkId !== undefined) && onClear) {
        e.preventDefault()
        onClear()
      }
      return
    }
    const at = flat.findIndex((f) => f.hop === hop.key && f.id === id)
    const to =
      e.key === 'ArrowRight' ? (node.feeds[0] ?? wireById.get(node.outWires[0] ?? '')?.toId)
      : e.key === 'ArrowLeft' ? (node.fedBy[0] ?? wireById.get(node.inWires[0] ?? '')?.fromId)
      : e.key === 'ArrowDown' ? flat[at + 1]?.id
      : e.key === 'ArrowUp' ? flat[at - 1]?.id
      : undefined
    if (to === undefined) return
    e.preventDefault()
    focusNode(to)
  }

  const orientationWord = narrow ? 'top to bottom' : 'left to right'
  return (
    // The keys are handled on the blocks and pills (real buttons); this only listens for them on the way up.
    // eslint-disable-next-line jsx-a11y/no-noninteractive-element-interactions
    <div
      ref={rootRef}
      role="group"
      aria-label="Service path flow"
      data-orientation={orientation}
      data-scale={scale.toFixed(2)}
      onKeyDown={onKeyDown}
      className="flex flex-col gap-3"
    >
      {orientation === 'h' && graph.hops.some((h) => h.nodes.length > 0) && (
        <div role="group" aria-label="Zoom the flow" className="flex items-center justify-end gap-1.5">
          <span className="num text-fg-2" aria-live="polite">
            {Math.round(scale * 100)}%
          </span>
          <Button aria-label="Zoom out" disabled={scale <= MIN_SCALE + 0.001} onClick={() => { zoomBy(1 / ZOOM_STEP) }}>
            <Minus className="size-4" aria-hidden="true" />
          </Button>
          <Button aria-label="Zoom in" disabled={scale >= MAX_SCALE - 0.001} onClick={() => { zoomBy(ZOOM_STEP) }}>
            <Plus className="size-4" aria-hidden="true" />
          </Button>
          <Button aria-label="Fit the flow to the view" onClick={() => { dismissSwitch(); setZoom(1) }}>
            <ScanLine className="size-4" aria-hidden="true" />
            Fit
          </Button>
        </div>
      )}
      {notDrawn.length > 0 && (
        <p role="note" className="mb-2 rounded-card border border-dashed border-line px-3 py-1.5 text-data text-fg-2">
          {notDrawn.join(' ')}
        </p>
      )}
      <div
        role="group"
        aria-label={`Signal flow, ${orientationWord}`}
        data-orientation={orientation}
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={endPan}
        onPointerCancel={endPan}
        className="overflow-x-auto rounded-card"
      >
        <div className="relative" style={{ width: layout.width * scale, height: layout.height * scale }}>
          <div className="absolute top-0 left-0 origin-top-left" style={{ width: layout.width, height: layout.height, transform: `scale(${String(scale)})` }}>
            <CrossWires layout={layout} wires={graph.wires} lit={lit} selectedLinkId={selectedLinkId} onSelectLink={selectLink} onLight={onLight} />
            {layout.order.map((key) => {
              const card = cardByKey.get(key)
              const place = layout.cards.get(key)
              if (!card || !place) return null
              // The links that leave a card come right after it, so that Tab goes stage by stage.
              const leaving = graph.wires.filter((w) => w.fromHop === key && routedById.has(w.id))
              return (
                <Fragment key={key}>
                  {isRed(card) ? (
                    <RedundancyCard
                      hop={card.hop}
                      scene={card.red.scene}
                      geo={card.red.geo}
                      x={place.x}
                      y={place.y}
                      w={place.w}
                      selectedId={selectedId}
                      selectedLinkId={selectedLinkId}
                      lit={lit}
                      onSelect={onSelect}
                      onSelectLink={selectLink}
                      onLight={onLight}
                      scale={scale}
                    />
                  ) : (
                    <CardFrame
                      card={card}
                      x={place.x}
                      y={place.y}
                      w={place.w}
                      scale={scale}
                      lit={lit}
                      selectedId={selectedId}
                      highlightedLink={highlightedLink}
                      onSelect={onSelect}
                      onToggleFold={toggleFold}
                      onLight={onLight}
                    />
                  )}
                  {leaving.map((w) => {
                    const r = routedById.get(w.id)
                    return r ? (
                      <WirePill
                        key={w.id}
                        wire={w}
                        x={r.pill.x}
                        y={r.pill.y}
                        width={r.pillW}
                        lit={lit?.edges.has(w.id) === true}
                        dim={lit !== undefined && !lit.edges.has(w.id)}
                        selected={selectedLinkId === w.id}
                        onSelect={selectLink}
                        onLight={onLight}
                      />
                    ) : null
                  })}
                </Fragment>
              )
            })}
          </div>
        </div>
      </div>
    </div>
  )
}
