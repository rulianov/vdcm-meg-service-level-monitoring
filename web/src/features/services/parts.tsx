import { SeverityIcon } from '@/components/icons'
import type { MemberBrief, ServiceSummary } from '@/api/services'
import { HEALTH_META, asHealth, type HealthState } from '@/domain/health'
import { SEVERITY_META, asSeverity } from '@/domain/severity'
import { cn } from '@/lib/cn'
import { alarmName } from '@/features/alarms/parts'

const FUNCTION_META: Record<string, { short: string; name: string }> = {
  passthrough: { short: 'GW', name: 'Gateway / pass-through' },
  protocol_conversion: { short: 'PC', name: 'Protocol conversion' },
  descrambling: { short: 'DSC', name: 'Descrambling' },
  transcode: { short: 'XC', name: 'Transcode' },
  encode: { short: 'ENC', name: 'Encode' },
  abr: { short: 'ABR', name: 'ABR ladder' },
  hls: { short: 'HLS', name: 'HLS packaging' },
  dash: { short: 'DASH', name: 'DASH packaging' },
  cmaf: { short: 'CMAF', name: 'CMAF packaging' },
  decode: { short: 'DEC', name: 'Decode to baseband' },
}

export const functionName = (f: string) => FUNCTION_META[f]?.name ?? f.replaceAll('_', ' ')

/** GW, PC, DEC…: the chip text of a function. */
export const functionShort = (f: string) => FUNCTION_META[f]?.short ?? f

/** Chips a table cell shows before folding the rest into "+N"; the Functions column is sized for this many. */
export const FUNCTION_CHIPS_MAX = 4

/**
 * Function chips: GW, XC, ABR, HLS… (§4.2), with the full name in the tooltip and for assistive technology.
 * In a table cell pass `max`: chips beyond it fold into one "+N" chip (its tooltip lists them), so a long list
 * never runs past the column edge into the next column.
 */
export function FunctionChips({ functions, max }: { functions: readonly string[]; max?: number }) {
  if (functions.length === 0) return <span className="text-fg-muted">–</span>
  const folded = max !== undefined && functions.length > max
  // The "+N" chip takes the place of the last visible one, so the row never has more than `max` chips.
  const shown = folded ? functions.slice(0, Math.max(max - 1, 1)) : functions
  const hidden = functions.slice(shown.length)
  const chip = 'rounded-chip border border-line px-1 text-data font-semibold no-underline'
  return (
    <span className="inline-flex items-center gap-1">
      {shown.map((f) => (
        <abbr key={f} title={functionName(f)} className={chip}>
          {FUNCTION_META[f]?.short ?? f}
        </abbr>
      ))}
      {hidden.length > 0 && (
        <abbr title={hidden.map(functionName).join(', ')} className={cn(chip, 'text-fg-2')}>
          +{hidden.length}
        </abbr>
      )}
    </span>
  )
}

/** Severity glyph (shape differs per severity) with the issue title; the severity word is for screen readers and the tooltip. */
export function IssueTitle({ title: rawTitle, severity, className }: { title: string; severity: string; className?: string }) {
  const title = alarmName(rawTitle)
  const meta = SEVERITY_META[asSeverity(severity)]
  return (
    <span className={cn('inline-flex max-w-full min-w-0 items-center gap-1', meta.tone, className)} title={`${meta.label}: ${title}`}>
      <SeverityIcon name={meta.icon} className="tone-fg size-4 shrink-0" />
      <span className="truncate text-fg">{title}</span>
      <span className="sr-only"> ({meta.label})</span>
    </span>
  )
}

/** Stands where the worst issue would be for a service that is WARNING without an alarm: it runs on its backup. */
export function StandbyText({ notes }: { notes: readonly string[] | undefined }) {
  if (!notes || notes.length === 0) return <span className="text-fg-muted">–</span>
  return (
    <span className="truncate text-fg-2" title={notes.join('; ')}>
      On backup
    </span>
  )
}

/** Worst first: the order a breakdown reads in. */
const BREAKDOWN_ORDER: readonly HealthState[] = ['ALARM', 'WARNING', 'UNKNOWN', 'MAINTENANCE', 'OK']

/** "1 ALARM · 2 OK": the members of a merged service per health state, worst first (words, not colour). */
export function healthBreakdown(counts: Readonly<Record<string, number>>): string {
  return BREAKDOWN_ORDER.filter((h) => (counts[h] ?? 0) > 0)
    .map((h) => `${String(counts[h])} ${HEALTH_META[h].label}`)
    .join(' · ')
}

/** "Halcyon Channel (DEC PC): ALARM", one line per member: the tooltip and the text for assistive technology. */
export function memberLines(members: readonly MemberBrief[]): string[] {
  return members.map((m) => {
    const fns = m.functions.map(functionShort).join(' ')
    return `${m.name}${fns ? ` (${fns})` : ''}: ${HEALTH_META[asHealth(m.health)].label}${m.alarmCount > 0 ? `, ${String(m.alarmCount)} open ${m.alarmCount === 1 ? 'alarm' : 'alarms'}` : ''}`
  })
}

type Merged = Pick<ServiceSummary, 'memberCount' | 'members' | 'names' | 'healthCounts'> & { membersTruncated?: boolean | undefined }

/**
 * "4 services · 1 ALARM · 3 OK": a merged service is several services that read one input (a decoder and a gateway of
 * one program, for example); this says how many and which is the problem. The count is words, never colour alone, and
 * the full list per member is in the tooltip and for screen readers. Nothing for a single service.
 */
export function MergedChip({ service, className }: { service: Merged; className?: string }) {
  if (service.memberCount < 2) return null
  const lines = memberLines(service.members)
  const more = service.memberCount - service.members.length
  const tip = [
    `${String(service.memberCount)} services read this input and are shown as one`,
    ...lines,
    ...(more > 0 ? [`and ${String(more)} more`] : []),
    ...(service.names.length > 0 ? [`Also named: ${service.names.join(', ')}`] : []),
  ].join('\n')
  return (
    <span
      data-testid="merged-chip"
      title={tip}
      className={cn('min-w-0 max-w-[16rem] shrink truncate rounded-chip border border-line px-1 text-data text-fg-2', className)}
    >
      {service.memberCount} services · {healthBreakdown(service.healthCounts)}
      <span className="sr-only">. {lines.join('; ')}{more > 0 ? `; and ${String(more)} more` : ''}</span>
    </span>
  )
}
