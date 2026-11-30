import { CircleCheck, CircleDashed, CircleHelp, CirclePause, CircleX, Loader2, TriangleAlert } from 'lucide-react'
import { JOB_STATE_LABEL, PHASES, PHASE_LABEL, TARGET_STATE_LABEL, type CheckStatus, type JobState, type Phase, type TargetState } from '@/api/upgrade'
import { cn } from '@/lib/cn'

type Tone = 'ok' | 'alarm' | 'warning' | 'busy' | 'neutral'

const TONE: Record<Tone, string> = {
  ok: 'border-state-ok text-state-ok',
  alarm: 'border-state-alarm text-state-alarm',
  warning: 'border-state-warning text-state-warning',
  busy: 'border-accent text-accent',
  neutral: 'border-line text-fg-2',
}

const ICON: Record<Tone, typeof CircleCheck> = {
  ok: CircleCheck,
  alarm: CircleX,
  warning: TriangleAlert,
  busy: Loader2,
  neutral: CircleDashed,
}

/** A state as a chip: icon and word, never colour alone. */
export function Chip({ tone, label, className }: { tone: Tone; label: string; className?: string }) {
  const Icon = ICON[tone]
  return (
    <span className={cn('inline-flex shrink-0 items-center gap-1 rounded-chip border px-1.5 text-data font-medium', TONE[tone], className)}>
      <Icon className={cn('size-3.5', tone === 'busy' && 'animate-spin motion-reduce:animate-none')} aria-hidden="true" />
      {label}
    </span>
  )
}

const JOB_TONE: Record<JobState, Tone> = {
  planned: 'neutral',
  scheduled: 'neutral',
  running: 'busy',
  paused: 'warning',
  succeeded: 'ok',
  failed: 'alarm',
  cancelled: 'neutral',
}

export function JobStateChip({ state }: { state: JobState }) {
  return <Chip tone={JOB_TONE[state]} label={JOB_STATE_LABEL[state]} />
}

const TARGET_TONE: Record<TargetState, Tone> = {
  waiting: 'neutral',
  running: 'busy',
  awaiting_switchover: 'warning',
  succeeded: 'ok',
  failed: 'alarm',
  skipped: 'neutral',
  cancelled: 'neutral',
}

export function TargetStateChip({ state }: { state: TargetState }) {
  return <Chip tone={TARGET_TONE[state]} label={TARGET_STATE_LABEL[state]} />
}

const CHECK: Record<CheckStatus, { Icon: typeof CircleCheck; classes: string; label: string }> = {
  pass: { Icon: CircleCheck, classes: 'text-state-ok', label: 'Pass' },
  warn: {
    Icon: TriangleAlert,
    classes: 'text-state-warning',
    label: 'Warning',
  },
  fail: { Icon: CircleX, classes: 'text-state-alarm', label: 'Blocks' },
  unknown: { Icon: CircleHelp, classes: 'text-fg-2', label: 'Not known' },
}

export function CheckIcon({ status }: { status: CheckStatus }) {
  const { Icon, classes, label } = CHECK[status]
  return (
    <span className={cn('inline-flex shrink-0 items-center gap-1 text-data font-medium', classes)}>
      <Icon className="size-4" aria-hidden="true" />
      <span className="w-16">{label}</span>
    </span>
  )
}

const STEPS = PHASES.filter((p) => p !== 'pending')

/**
 * The phases of one device as a row of steps: done ones filled, the current one marked (and failed in red when the
 * device failed there). Text for screen readers: "Phase: Upload, 42 %".
 */
export function PhaseSteps({ phase, state, progress }: { phase: Phase; state: TargetState; progress: number }) {
  const at = PHASES.indexOf(phase)
  const label = `Phase: ${PHASE_LABEL[phase]}${state === 'running' && progress > 0 && progress < 100 ? `, ${progress} %` : ''}`
  return (
    <div className="flex flex-col gap-1">
      <ol className="flex flex-wrap gap-1" aria-label={label}>
        {STEPS.map((p) => {
          const i = PHASES.indexOf(p)
          const done = i < at || (p === 'done' && state === 'succeeded')
          const current = i === at && p !== 'done'
          const failedHere = current && state === 'failed'
          return (
            <li
              key={p}
              aria-current={current ? 'step' : undefined}
              className={cn(
                'rounded-chip border px-1.5 text-data',
                done && 'border-state-ok bg-state-ok/10 text-fg',
                current && !failedHere && 'border-accent font-semibold text-accent',
                failedHere && 'border-state-alarm font-semibold text-state-alarm',
                !done && !current && 'border-line text-fg-2',
              )}
            >
              {PHASE_LABEL[p]}
            </li>
          )
        })}
      </ol>
      {state === 'running' && (phase === 'upload' || phase === 'install') && (
        <div
          role="progressbar"
          aria-label={`${PHASE_LABEL[phase]} progress`}
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={progress}
          className="h-1.5 w-full max-w-md overflow-hidden rounded-full bg-surface"
        >
          <div className="h-full bg-accent transition-[width]" style={{ width: `${progress}%` }} />
        </div>
      )}
    </div>
  )
}

export function PausedIcon() {
  return <CirclePause className="size-4 text-state-warning" aria-hidden="true" />
}
