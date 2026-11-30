import * as Popover from '@radix-ui/react-popover'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { CheckCircle2, Loader2, TriangleAlert } from 'lucide-react'
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type MouseEvent,
  type ReactNode,
} from 'react'
import { runServiceAction, type ActionOutcome, type RedundancyAction } from '@/api/actions'
import { ApiError } from '@/api/client'
import type { ServicePath } from '@/api/path'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { hasRole } from '@/domain/roles'
import { cn } from '@/lib/cn'
import { actionErrorText } from './ActionDialog'
import { liveCarrying } from './liveActions'
import { SyncNote } from './SyncNote'
import { noteSwitch, refreshSwitch } from './switchSync'
import { useActionsView, type ActionsView } from './useActionsView'
import {
  actionKey,
  endpoint,
  indexSwitches,
  inputInfos,
  isRunnable,
  legName,
  legState,
  ownerNoun,
  reverseOf,
  rowKey,
  sameLeg,
  switchTitle,
} from './switchModel'

/*
 * Switching redundancy on the path diagram (docs/UI_DESIGN.md, "Switching from the path"; internal/actions).
 *
 * A standby input row of a service gets a "Make active" button for engineers and admins: on hover, focus and
 * selection (always reachable by keyboard), and in the "Selected block" panel. It opens one popover that rehearses the
 * switch on the device (a dry run, only when the popover opens) and confirms with one click. Operators and viewers see
 * nothing new. What the diagram shows after a switch is never guessed: it says "Updating..." until the refetched
 * inventory shows the new leg. The buttons come from the same reading of the actions list as the Redundancy actions panel
 * (useActionsView.ts): while the list and the live path disagree about the leg that carries, no button is drawn, a note is.
 */

/** When to stop waiting for the diagram to follow (the lists are read again with a back-off meanwhile, switchSync.ts). */
export const SWITCH_STALE_MS = 60_000
/** How long "now active" stays in the status line when no popover is open. */
const DONE_NOTE_MS = 6_000

export type FlowPhase = 'running' | 'updating' | 'done' | 'unverified' | 'stale' | 'failed'

/** The one switch of this page that was confirmed: running, waiting for the diagram, or ended badly. */
export interface Flow {
  action: RedundancyAction
  phase: FlowPhase
  outcome?: ActionOutcome
  error?: unknown
  since: number
}

interface Shown {
  vdcmId: string
  entityId: string
  anchor: HTMLElement
  candidates: readonly RedundancyAction[]
  picked?: RedundancyAction
}

interface PathSwitchValue {
  index: ReadonlyMap<string, readonly RedundancyAction[]>
  view: ActionsView
  flow: Flow | undefined
  shown: Shown | undefined
  letterOf: (vdcmId: string, entityId: string) => string | undefined
  open: (vdcmId: string, entityId: string, anchor: HTMLElement) => void
  dismiss: () => void
}

const PathSwitchContext = createContext<PathSwitchValue | undefined>(undefined)

/** What a row of the diagram (or the selection panel) needs to draw the switch; undefined when there is none. */
export interface RowSwitch {
  candidates: readonly RedundancyAction[]
  flow: Flow | undefined
  /** Every action behind the row is known to be unavailable: the button explains instead of switching. */
  unavailable: boolean
  /** Another switch of the page is running. */
  blocked: boolean
  isOpen: boolean
  letter: string | undefined
  label: string
  open: (anchor: HTMLElement) => void
}

export function useRowSwitch(vdcmId: string, entityId: string): RowSwitch | undefined {
  const ctx = useContext(PathSwitchContext)
  const info = ctx?.letterOf(vdcmId, entityId)
  return useMemo(() => {
    if (!ctx || entityId === '') return undefined
    const candidates = ctx.index.get(rowKey(vdcmId, entityId)) ?? []
    const flow = ctx.flow && ctx.flow.action.vdcmId === vdcmId && ctx.flow.action.to.entityId === entityId ? ctx.flow : undefined
    if (candidates.length === 0 && !flow) return undefined
    const first = candidates[0] ?? flow?.action
    return {
      candidates,
      flow,
      unavailable: candidates.length > 0 && candidates.every((a) => !isRunnable(a)),
      blocked: ctx.flow?.phase === 'running',
      isOpen: ctx.shown?.vdcmId === vdcmId && ctx.shown.entityId === entityId,
      letter: info,
      label: first?.to.label ?? '',
      open: (anchor) => { ctx.open(vdcmId, entityId, anchor) },
    }
  }, [ctx, vdcmId, entityId, info])
}

/** Closes the popover (a pan or zoom of the diagram moves its anchor away); a running switch is never walked away from. */
export function useDismissSwitch(): () => void {
  return useContext(PathSwitchContext)?.dismiss ?? noop
}
const noop = () => undefined

const FLOW_TEXT: Record<FlowPhase, string> = {
  running: 'Switching…',
  updating: 'Updating…',
  done: 'Done',
  unverified: 'Not confirmed',
  stale: 'Not updated yet',
  failed: 'Switch failed',
}

/** The words of the status line and of the chip on the row. */
function statusText(flow: Flow, letter: string | undefined): string {
  const what = `${ownerNoun(flow.action)} to ${legName(flow.action.to.label, letter)}`
  switch (flow.phase) {
    case 'running':
      return `Switching ${what}…`
    case 'updating':
      return `Confirmed on the device: ${what}. Updating the diagram…`
    case 'done':
      return `${legName(flow.action.to.label, letter)} is now active.`
    case 'unverified':
      return `Not confirmed: the device has not shown ${legName(flow.action.to.label, letter)} as active yet. Check the device.`
    case 'stale':
      return `The device reports ${legName(flow.action.to.label, letter)} active. The list of actions shows the last inventory and will follow.`
    case 'failed':
      return `Switch failed: ${what}. ${flow.outcome ? flow.outcome.message : actionErrorText(flow.error)}`
  }
}

interface ProviderProps {
  /** The service the page asks for (canonical id of a merged service); the actions list is read for it. */
  serviceId: string
  path: ServicePath
  /** The path is the union of several services: an input switch moves all of them. */
  merged?: boolean
  children: ReactNode
}

export function PathSwitchProvider({ serviceId, path, merged = false, children }: ProviderProps) {
  const session = useSession()
  const queryClient = useQueryClient()
  const allowed = hasRole(session.role, 'engineer')
  const view = useActionsView(serviceId, { enabled: allowed, path })
  const canExecute = allowed && view.query.data?.canExecute === true
  const items = view.items
  // No button for an action the list and the live path disagree about: the note says why.
  const index = useMemo(
    () => (canExecute ? indexSwitches(items.filter((a) => !view.stale.has(actionKey(a, serviceId)))) : new Map<string, readonly RedundancyAction[]>()),
    [canExecute, items, view.stale, serviceId],
  )
  const infos = useMemo(() => inputInfos(path), [path])
  const letterOf = useCallback((vdcmId: string, entityId: string) => infos.get(rowKey(vdcmId, entityId))?.letter, [infos])

  const [raw, setFlow] = useState<Flow | undefined>(undefined)
  const [shown, setShown] = useState<Shown | undefined>(undefined)
  // A switch that waits for the diagram is done once the refetched list shows its action carrying and the live path does not say otherwise.
  const flow = useMemo<Flow | undefined>(() => {
    if (!raw || (raw.phase !== 'updating' && raw.phase !== 'unverified' && raw.phase !== 'stale')) return raw
    const key = actionKey(raw.action, serviceId)
    const carried = items.find((a) => actionKey(a, serviceId) === key)?.currentlyActive === true
    return carried && liveCarrying(path, raw.action) !== false ? { ...raw, phase: 'done' } : raw
  }, [raw, items, serviceId, path])
  const flowRef = useRef(flow)
  useEffect(() => { flowRef.current = flow }, [flow])
  // Where the popover was opened, for the focus when it closes after the button has gone.
  const lastRef = useRef<{ anchor: HTMLElement; target: string } | undefined>(undefined)

  // The three reads a switch makes stale, for the page's service and the action's own (they differ on a merged service).
  const refresh = useCallback(
    (action: RedundancyAction | undefined) => { refreshSwitch(queryClient, [serviceId, action?.serviceId]) },
    [queryClient, serviceId],
  )

  const dismiss = useCallback(() => {
    if (flowRef.current?.phase === 'running') return
    setShown(undefined)
  }, [])

  const open = useCallback(
    (vdcmId: string, entityId: string, anchor: HTMLElement) => {
      lastRef.current = { anchor, target: `${vdcmId}|${entityId}` }
      setShown((cur) => {
        if (cur && cur.anchor === anchor) return undefined // a second click on the button closes it
        const candidates = index.get(rowKey(vdcmId, entityId)) ?? []
        const f = flowRef.current
        const own = f && f.action.vdcmId === vdcmId && f.action.to.entityId === entityId ? f.action : undefined
        const picked = own ?? (candidates.length === 1 ? candidates[0] : undefined)
        return { vdcmId, entityId, anchor, candidates: candidates.length > 0 ? candidates : own ? [own] : [], ...(picked && { picked }) }
      })
    },
    [index],
  )

  const confirm = useCallback(
    (action: RedundancyAction, anchor?: HTMLElement) => {
      setFlow({ action, phase: 'running', since: Date.now() })
      setShown((cur) => (cur ? { ...cur, picked: action } : anchor ? { vdcmId: action.vdcmId, entityId: action.to.entityId ?? '', anchor, candidates: [action], picked: action } : cur))
      runServiceAction(action.serviceId ?? serviceId, action.id, { confirm: true, dryRun: false, via: 'path' }, session.csrfToken)
        .then((outcome) => {
          const phase: FlowPhase = outcome.status === 'failed' ? 'failed' : outcome.status === 'unverified' ? 'unverified' : 'updating'
          setFlow((cur) => (cur && cur.action.id === action.id ? { ...cur, phase, outcome } : cur))
          // The lists are read again with a back-off until they and the live path agree (useActionsView).
          if (outcome.status !== 'failed') noteSwitch([serviceId, action.serviceId], action)
          refresh(action)
        })
        .catch((error: unknown) => {
          // The answer was lost or refused. A refusal (ApiError) means nothing was switched; a lost answer may mean
          // it was, so that case keeps watching the diagram instead of claiming either.
          const refused = error instanceof ApiError
          setFlow((cur) => (cur && cur.action.id === action.id ? { ...cur, phase: refused ? 'failed' : 'unverified', error } : cur))
          if (!refused) noteSwitch([serviceId, action.serviceId], action)
          refresh(action)
        })
    },
    [refresh, serviceId, session.csrfToken],
  )

  // Waiting for the diagram: the lists are read again with a back-off by useActionsView (the switch is noted when it is confirmed); after
  // the window the status says the list has not followed.
  const phase = flow?.phase
  const flowAction = flow?.action
  const since = flow?.since
  useEffect(() => {
    if (!flowAction || since === undefined || (phase !== 'updating' && phase !== 'unverified')) return
    const id = window.setTimeout(() => {
      setFlow((cur) => (cur && cur.phase === 'updating' ? { ...cur, phase: 'stale' } : cur))
    }, Math.max(0, SWITCH_STALE_MS - (Date.now() - since)))
    return () => { window.clearTimeout(id) }
  }, [phase, flowAction, since])
  // "Done" stays while its popover is open and goes a few seconds after the diagram showed it.
  useEffect(() => {
    if (phase !== 'done' || shown) return
    const id = window.setTimeout(() => { setFlow((cur) => (cur?.phase === 'done' ? undefined : cur)) }, DONE_NOTE_MS)
    return () => { window.clearTimeout(id) }
  }, [phase, shown])

  const close = useCallback(() => {
    setShown(undefined)
    const phase = flowRef.current?.phase
    if (phase === 'done' || phase === 'failed' || phase === 'stale') setFlow(undefined)
  }, [])

  const value = useMemo<PathSwitchValue>(
    () => ({ index, view, flow, shown, letterOf, open, dismiss }),
    [index, view, flow, shown, letterOf, open, dismiss],
  )
  const virtualAnchor = useMemo(() => ({ current: shown?.anchor ?? null }), [shown?.anchor])
  const titleId = useId()
  const contentRef = useRef<HTMLDivElement>(null)

  return (
    <PathSwitchContext.Provider value={value}>
      <SwitchStatus flow={flow} view={view} letter={flow ? letterOf(flow.action.vdcmId, flow.action.to.entityId ?? '') : undefined} />
      {children}
      <Popover.Root open={shown !== undefined} onOpenChange={(next) => { if (!next && flowRef.current?.phase !== 'running') close() }}>
        {shown && <Popover.Anchor virtualRef={virtualAnchor} />}
        <Popover.Portal>
          <Popover.Content
            ref={contentRef}
            side="bottom"
            align="end"
            sideOffset={6}
            collisionPadding={8}
            aria-labelledby={titleId}
            tabIndex={-1}
            onOpenAutoFocus={(e) => {
              // Not the confirm button: a held Space would click it on keyup.
              e.preventDefault()
              contentRef.current?.focus()
            }}
            onCloseAutoFocus={(e) => {
              e.preventDefault()
              const last = lastRef.current
              const el = last?.anchor.isConnected
                ? last.anchor
                : last
                  ? (document.querySelector<HTMLElement>(`[data-switch-row="${CSS.escape(last.target)}"]`) ??
                    document.querySelector<HTMLElement>(`[data-row-id="${CSS.escape(last.target.split('|')[1] ?? '')}"]`))
                  : null
              el?.focus()
            }}
            onInteractOutside={(e) => {
              const t = e.target
              if (flowRef.current?.phase === 'running' || (t instanceof Node && shown?.anchor.contains(t))) e.preventDefault()
            }}
            onEscapeKeyDown={(e) => { if (flowRef.current?.phase === 'running') e.preventDefault() }}
            className="z-50 w-[min(22rem,calc(100vw-1rem))] rounded-card border border-line bg-raised p-3 text-fg shadow-raised outline-none"
          >
            {shown && (
              <SwitchBody
                key={shown.vdcmId + shown.entityId}
                titleId={titleId}
                serviceId={serviceId}
                shown={shown}
                flow={flow}
                items={items}
                merged={merged}
                infos={infos}
                letterOf={letterOf}
                onPick={(a) => { setShown((cur) => (cur ? { ...cur, picked: a } : cur)) }}
                onBack={() => { setShown((cur) => (cur ? { ...cur, picked: undefined } : cur)) }}
                onConfirm={(a) => { confirm(a) }}
                onRetry={() => { setFlow(undefined) }}
                onClose={close}
              />
            )}
          </Popover.Content>
        </Popover.Portal>
      </Popover.Root>
    </PathSwitchContext.Provider>
  )
}

/** The line above the diagram that says, in words, what the last switch is doing; also the screen-reader announcement. */
function SwitchStatus({ flow, view, letter }: { flow: Flow | undefined; view: ActionsView; letter: string | undefined }) {
  // With no switch of this page going on, the list and the live path may still disagree (another operator, the device itself): a quiet note.
  if (!flow && view.pending) {
    return (
      <div role="status" className="rounded-chip border border-line bg-surface px-2 py-1.5">
        <SyncNote view={view} />
      </div>
    )
  }
  return (
    <p role="status" className={flow ? 'flex items-start gap-2 rounded-chip border border-line bg-surface px-2 py-1.5' : 'sr-only'}>
      {flow && <PhaseIcon phase={flow.phase} />}
      {flow ? statusText(flow, letter) : ''}
    </p>
  )
}

function PhaseIcon({ phase }: { phase: FlowPhase }) {
  if (phase === 'running' || phase === 'updating') return <Loader2 className="mt-0.5 size-4 shrink-0 animate-spin motion-reduce:animate-none" aria-hidden="true" />
  if (phase === 'done') return <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-state-ok" aria-hidden="true" />
  return <TriangleAlert className={cn('mt-0.5 size-4 shrink-0', phase === 'failed' ? 'text-state-alarm' : 'text-state-warning')} aria-hidden="true" />
}

// ---- the button on a row and in the selection panel -----------------------------------------------------------

interface SwitchButtonProps {
  rs: RowSwitch
  /** `inline` sits on the row of the diagram, `panel` in the selection panel. */
  variant: 'inline' | 'panel'
  vdcmId: string
  entityId: string
  selected?: boolean
  right?: number
  /** Where the inline button sits: over the right of a table row (middle), at the foot of a card of the flow view, or under a block. */
  placement?: 'row' | 'node' | 'below'
  /** The whole accessible name, when the row alone does not say what the switch is for (the main lane of an output group). */
  label?: string
  /** Words added to the accessible name: which stage the switch is for ("for output :26007"). */
  suffix?: string
  /** Drawn all the time, not only on hover, focus and selection: the way back to the main is not something to hunt for. */
  persist?: boolean
}

function buttonLabel(rs: RowSwitch): string {
  const target = rs.letter ? `input ${rs.letter}` : 'this input'
  const e = endpoint(rs.label)
  if (rs.flow) return `${FLOW_TEXT[rs.flow.phase]} ${target} ${e}. Show details`
  return `Make ${target} active, ${e}`
}

export function SwitchButton({ rs, variant, vdcmId, entityId, selected, right, placement = 'row', label, suffix, persist }: SwitchButtonProps) {
  const disabled = rs.blocked && !rs.flow
  const flow = rs.flow
  const text = flow ? FLOW_TEXT[flow.phase] : 'Make active'
  const common = {
    type: 'button' as const,
    'data-switch-row': rowKey(vdcmId, entityId),
    'aria-haspopup': 'dialog' as const,
    'aria-expanded': rs.isOpen,
    'aria-label': flow || (label === undefined && suffix === undefined) ? buttonLabel(rs) : (label ?? `${buttonLabel(rs)}${suffix ?? ''}`),
    'aria-disabled': disabled || (rs.unavailable && !flow) || undefined,
    title: disabled ? 'Another switch is running' : rs.unavailable && !flow ? 'Not available: open to see why' : undefined,
    onClick: (e: MouseEvent<HTMLButtonElement>) => {
      e.stopPropagation()
      if (!disabled) rs.open(e.currentTarget)
    },
  }
  const icon = flow ? <PhaseIcon phase={flow.phase} /> : null
  if (variant === 'panel') {
    return (
      <Button {...common} variant="secondary" className={cn('[@media(pointer:coarse)]:min-h-11', (disabled || rs.unavailable) && 'opacity-60')}>
        {icon}
        {text}
      </Button>
    )
  }
  const visible = flow !== undefined || rs.isOpen || persist === true
  return (
    <button
      {...common}
      data-selected={selected || undefined}
      style={placement === 'below' ? undefined : { right: placement === 'node' ? (right ?? 0) + 8 : (right ?? 0) + 12 }}
      className={cn(
        'nodrag nopan absolute inline-flex h-[22px] items-center gap-1 rounded-chip border border-line bg-surface px-2 text-data font-medium whitespace-nowrap text-fg shadow-raised',
        placement === 'node' ? 'bottom-1.5' : placement === 'below' ? 'top-full left-1/2 mt-1.5 -translate-x-1/2' : 'top-1/2 -translate-y-1/2',
        'after:absolute after:-inset-1 after:content-[""] [@media(pointer:coarse)]:h-8',
        rs.unavailable && !flow && 'text-fg-2',
        flow?.phase === 'failed' && 'border-state-alarm',
        visible
          ? 'opacity-100'
          : 'pointer-events-none opacity-0 group-hover/row:pointer-events-auto group-hover/row:opacity-100 group-focus-within/row:pointer-events-auto group-focus-within/row:opacity-100 group-data-[selected]/row:pointer-events-auto group-data-[selected]/row:opacity-100',
      )}
    >
      {icon}
      {text}
    </button>
  )
}

/** Wraps the row button of the diagram with the switch button; the width of the health badge keeps it clear of it. */
export function SwitchSlot({ rs, selected, vdcmId, entityId, height, health, children }: {
  rs: RowSwitch
  selected: boolean
  vdcmId: string
  entityId: string
  height: number
  /** The health of the row: its badge changes width with it. */
  health: string
  children: ReactNode
}) {
  const ref = useRef<HTMLDivElement>(null)
  const [badge, setBadge] = useState(0)
  useLayoutEffect(() => {
    const b = ref.current?.querySelector<HTMLElement>('[data-state]')
    if (b) setBadge(b.offsetWidth)
  }, [health])
  return (
    <div
      ref={ref}
      data-selected={selected || undefined}
      style={{ height }}
      className="group/row relative border-t border-line first:border-t-0"
    >
      {children}
      <SwitchButton rs={rs} variant="inline" vdcmId={vdcmId} entityId={entityId} selected={selected} right={badge + 8} />
    </div>
  )
}

// ---- the popover ----------------------------------------------------------------------------------------------

interface BodyProps {
  titleId: string
  serviceId: string
  shown: Shown
  flow: Flow | undefined
  items: readonly RedundancyAction[]
  merged: boolean
  infos: ReturnType<typeof inputInfos>
  letterOf: (vdcmId: string, entityId: string) => string | undefined
  onPick: (a: RedundancyAction) => void
  onBack: () => void
  onConfirm: (a: RedundancyAction) => void
  onRetry: () => void
  onClose: () => void
}

function SwitchBody(props: BodyProps) {
  const { shown, flow } = props
  const picked = shown.picked
  const own = picked !== undefined && flow !== undefined && flow.action.id === picked.id && (flow.action.serviceId ?? '') === (picked.serviceId ?? '')
  if (own) return <ResultView {...props} flow={flow} />
  if (!picked) return <Picker {...props} />
  return <ConfirmView {...props} action={picked} />
}

function Heading({ id, children }: { id: string; children: ReactNode }) {
  return (
    <h2 id={id} className="text-title font-semibold">
      {children}
    </h2>
  )
}

function Picker({ titleId, shown, letterOf, onPick, onClose }: BodyProps) {
  const first = shown.candidates[0]
  const letter = letterOf(shown.vdcmId, shown.entityId)
  return (
    <div className="flex flex-col gap-2">
      <Heading id={titleId}>{first ? `Make ${legName(first.to.label, letter)} active for` : 'Make active'}</Heading>
      <ul className="flex flex-col gap-1.5">
        {shown.candidates.map((a) => (
          <li key={actionKey(a)}>
            <Button
              aria-disabled={!isRunnable(a) || undefined}
              className="h-auto w-full justify-start py-1 text-left whitespace-normal [@media(pointer:coarse)]:min-h-11"
              onClick={() => { onPick(a) }}
            >
              {ownerNoun(a)}
              <span className="font-normal text-fg-2">on {a.vdcmName}</span>
            </Button>
          </li>
        ))}
      </ul>
      <div className="flex justify-end">
        <Button onClick={onClose}>Cancel</Button>
      </div>
    </div>
  )
}

function Lines({ action, letterOf, deviceNow }: { action: RedundancyAction; letterOf: BodyProps['letterOf']; deviceNow?: string }) {
  const name = (entityId: string | undefined, label: string) => legName(label, entityId ? letterOf(action.vdcmId, entityId) : undefined)
  return (
    <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5">
      <dt className="text-fg-2">On</dt>
      <dd>
        <span className="font-medium">{action.vdcmName}</span>{' '}
        <span className="text-fg-2">
          ({legState(action, 'device')})
        </span>
      </dd>
      <dt className="text-fg-2">Now</dt>
      <dd className="num">{deviceNow ?? (action.from.label === '' ? 'not known' : name(action.from.entityId, action.from.label))}</dd>
      <dt className="text-fg-2">After</dt>
      <dd className="num font-semibold">{name(action.to.entityId, action.to.label)}</dd>
    </dl>
  )
}

function Cautions({ action, health, merged }: { action: RedundancyAction; health: string | undefined; merged: boolean }) {
  const warn = [...(action.warnings ?? [])]
  if (health !== undefined && health !== 'OK' && health !== 'MAINTENANCE') {
    warn.unshift(`${endpoint(action.to.label)} reports ${health}: switching to it may take the service off air.`)
  }
  if (merged && action.level === 'input') warn.push('Every service that reads this input switches with it.')
  if (warn.length === 0) return null
  return (
    <ul className="flex flex-col gap-1">
      {warn.map((w) => (
        <li key={w} className="flex items-start gap-2 rounded-chip border border-state-warning px-2 py-1.5">
          <TriangleAlert className="mt-0.5 size-4 shrink-0 text-state-warning" aria-hidden="true" />
          {w}
        </li>
      ))}
    </ul>
  )
}

function ConfirmView(props: BodyProps & { action: RedundancyAction }) {
  const { titleId, shown, action, letterOf, infos, merged, serviceId, onConfirm, onBack, onClose } = props
  const session = useSession()
  const runnable = isRunnable(action)
  const owner = action.serviceId ?? serviceId
  const letter = letterOf(action.vdcmId, action.to.entityId ?? '')
  // The one read of the device: only when the popover opens, never on hover.
  const check = useQuery({
    queryKey: ['actions', 'check', owner, action.id],
    queryFn: ({ signal }) => runServiceAction(owner, action.id, { confirm: false, dryRun: true, via: 'path' }, session.csrfToken, signal),
    enabled: runnable,
    retry: false,
    gcTime: 0,
    staleTime: 0,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  })
  const outcome = check.data
  const deviceActive = outcome?.before?.active
  const already = outcome !== undefined && outcome.status === 'done' && sameLeg(deviceActive, action.to)
  const outOfDateName =
    deviceActive !== undefined && !already && action.from.label !== '' && !sameLeg(deviceActive, action.from)
      ? legName(deviceActive.label, letterOf(action.vdcmId, deviceActive.entityId ?? ''))
      : undefined
  const ready = outcome !== undefined && outcome.status === 'done' && !already
  const checkFailed = check.isError || (outcome !== undefined && outcome.status !== 'done')
  const info = infos.get(rowKey(action.vdcmId, action.to.entityId ?? ''))
  return (
    <div className="flex flex-col gap-2">
      <Heading id={titleId}>{switchTitle(action, letter)}</Heading>
      <Lines
        action={action}
        letterOf={letterOf}
        {...(deviceActive && deviceActive.label !== '' && { deviceNow: legName(deviceActive.label, letterOf(action.vdcmId, deviceActive.entityId ?? '')) })}
      />
      {!runnable ? (
        <p className="flex items-start gap-2 rounded-chip border border-line px-2 py-1.5">
          <TriangleAlert className="mt-0.5 size-4 shrink-0 text-state-warning" aria-hidden="true" />
          {action.reason ?? 'This switch is not available.'}
        </p>
      ) : (
        <>
          <Cautions action={action} health={info?.health} merged={merged} />
          <div role="status" aria-live="polite" className="flex flex-col gap-1">
            {check.isPending && (
              <p className="flex items-center gap-2 text-fg-2">
                <Loader2 className="size-4 animate-spin motion-reduce:animate-none" aria-hidden="true" />
                Checking the device…
              </p>
            )}
            {ready && <p className="text-fg-2">The device confirms it can take this. Nothing is sent until you press Switch.</p>}
            {outOfDateName !== undefined && <p className="text-fg-2">The diagram was out of date: the device shows {outOfDateName} active.</p>}
            {already && <p className="font-medium">{legName(action.to.label, letter)} is already active on the device. The diagram follows at the next inventory.</p>}
          </div>
          {check.isError && (
            <p role="alert" className="flex items-start gap-2 rounded-chip border border-state-alarm px-2 py-1.5">
              <TriangleAlert className="mt-0.5 size-4 shrink-0 text-state-alarm" aria-hidden="true" />
              {actionErrorText(check.error)}
            </p>
          )}
          {outcome !== undefined && outcome.status !== 'done' && (
            <p role="alert" className="flex items-start gap-2 rounded-chip border border-state-alarm px-2 py-1.5">
              <TriangleAlert className="mt-0.5 size-4 shrink-0 text-state-alarm" aria-hidden="true" />
              {outcome.message}
            </p>
          )}
        </>
      )}
      <div className="flex flex-wrap justify-end gap-2">
        {shown.candidates.length > 1 && <Button onClick={onBack}>Back</Button>}
        {runnable && checkFailed && (
          <Button onClick={() => void check.refetch()}>Check again</Button>
        )}
        {runnable && !already && !checkFailed && (
          <Button variant="danger" disabled={!ready} className="[@media(pointer:coarse)]:min-h-11" onClick={() => { onConfirm(action) }}>
            Switch to {legName(action.to.label, letter)}
          </Button>
        )}
        <Button className="[@media(pointer:coarse)]:min-h-11" onClick={onClose}>
          {runnable && !already && !checkFailed ? 'Cancel' : 'Close'}
        </Button>
      </div>
    </div>
  )
}

function ResultView({ titleId, flow, items, letterOf, onConfirm, onRetry, onClose }: BodyProps & { flow: Flow }) {
  const action = flow.action
  const letter = letterOf(action.vdcmId, action.to.entityId ?? '')
  const back = flow.phase === 'updating' || flow.phase === 'done' ? reverseOf(items, action) : undefined
  const fromName = back ? legName(back.to.label, letterOf(back.vdcmId, back.to.entityId ?? '')) : ''
  return (
    <div className="flex flex-col gap-2">
      <Heading id={titleId}>{switchTitle(action, letter)}</Heading>
      <p role={flow.phase === 'failed' ? 'alert' : undefined} className="flex items-start gap-2">
        <PhaseIcon phase={flow.phase} />
        <span>
          {flow.phase === 'running' ? 'Switching… the device is read again to confirm.' : statusText(flow, letter)}
          {flow.outcome && flow.phase !== 'failed' && flow.outcome.status === 'unverified' ? ` ${flow.outcome.message}` : ''}
          {flow.error !== undefined && flow.phase === 'unverified' ? ` ${actionErrorText(flow.error)}` : ''}
        </span>
      </p>
      <div className="flex flex-wrap justify-end gap-2">
        {flow.phase === 'failed' && <Button onClick={onRetry}>Try again</Button>}
        {back && (
          <Button onClick={() => { onConfirm(back) }}>
            Switch back to {fromName}
          </Button>
        )}
        <Button disabled={flow.phase === 'running'} onClick={onClose}>
          Close
        </Button>
      </div>
    </div>
  )
}
