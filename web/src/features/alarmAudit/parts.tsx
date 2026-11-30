import {
  ArrowLeftRight,
  CheckCircle2,
  CircleHelp,
  CloudOff,
  OctagonX,
  SearchX,
  Timer,
  TriangleAlert,
  type LucideIcon,
} from 'lucide-react'
import type { AuditSetting, Finding, FindingStatus, RunStatus } from '@/api/alarmAudit'
import { ApiError } from '@/api/client'
import { cn } from '@/lib/cn'

interface StatusMeta {
  label: string
  meaning: string
  Icon: LucideIcon
  tone: string
}

/** Why a finding is not compliant. Icon shape and word differ per status, so colour is never the only signal. */
export const FINDING_META: Record<FindingStatus, StatusMeta> = {
  compliant: { label: 'Compliant', meaning: 'Enabled and sent northbound, as the profile requires', Icon: CheckCircle2, tone: 'tone-ok' },
  disabled: { label: 'Disabled', meaning: 'The alarm is switched off on the device, so the monitor never sees it', Icon: OctagonX, tone: 'tone-alarm' },
  northbound_off: { label: 'Northbound off', meaning: 'Enabled on the device, but not sent northbound: it never reaches the REST API', Icon: CloudOff, tone: 'tone-alarm' },
  severity_low: { label: 'Severity low', meaning: 'The severity on the device is below the minimum of the profile', Icon: TriangleAlert, tone: 'tone-warning' },
  debounce_exceeded: { label: 'Debounce too long', meaning: 'A debounce time exceeds the limit of the profile', Icon: Timer, tone: 'tone-warning' },
  missing: { label: 'Missing', meaning: 'The device has no such alarm', Icon: SearchX, tone: 'tone-warning' },
  unknown: { label: 'Not checked', meaning: 'The alarm family could not be read, so nothing is known', Icon: CircleHelp, tone: 'tone-unknown' },
  mismatch: { label: 'Mismatch', meaning: 'A setting differs from the profile', Icon: ArrowLeftRight, tone: 'tone-warning' },
}

export const RUN_META: Record<RunStatus, StatusMeta> = {
  ok: { label: 'OK', meaning: 'Every alarm family needed by the profile was read', Icon: CheckCircle2, tone: 'tone-ok' },
  partial: { label: 'Partial', meaning: 'Some alarm families could not be read, so some rows could not be judged', Icon: TriangleAlert, tone: 'tone-warning' },
  error: { label: 'Error', meaning: 'The latest audit attempt failed', Icon: OctagonX, tone: 'tone-alarm' },
  never: { label: 'Never', meaning: 'This device has never been audited', Icon: CircleHelp, tone: 'tone-unknown' },
}

function Chip({ meta, status, title, className }: { meta: StatusMeta; status: string; title?: string; className?: string }) {
  return (
    <span
      data-status={status}
      title={title ?? meta.meaning}
      className={cn('inline-flex items-center gap-1 whitespace-nowrap', meta.tone, className)}
    >
      <meta.Icon className="tone-fg size-3.5 shrink-0" aria-hidden="true" strokeWidth={2.4} />
      <span className="text-fg">{meta.label}</span>
    </span>
  )
}

const UNKNOWN_META: StatusMeta = { label: '', meaning: '', Icon: CircleHelp, tone: 'tone-unknown' }

/** Finding status as icon + word. A status this UI does not know yet is shown as the server sent it. */
export function FindingStatusChip({ status }: { status: string }) {
  const meta = (FINDING_META as Record<string, StatusMeta | undefined>)[status] ?? { ...UNKNOWN_META, label: status.replaceAll('_', ' ') }
  return <Chip meta={meta} status={status} />
}

/** Outcome of an audit attempt as icon + word; `title` carries the reason of a failure. */
export function RunStatusChip({ status, title }: { status: string; title?: string }) {
  const meta = (RUN_META as Record<string, StatusMeta | undefined>)[status] ?? { ...UNKNOWN_META, label: status }
  return <Chip meta={meta} status={status} title={title} />
}

export const SCOPE_LABEL: Record<string, string> = {
  node: 'Node',
  xgress: 'Xgress',
  vmfp: 'VMFP',
  thumbnail: 'Thumbnail',
  options: 'Options',
}
export const scopeLabel = (scope: string) => SCOPE_LABEL[scope] ?? scope

/** Key that names a finding in a selection and in the `items` of a remediation. */
export const findingKey = (f: { scope: string; alarmId: number }) => `${f.scope}:${f.alarmId}`

/** `problems` are codes such as `northbound_off`; the table shows them as words. */
export const problemText = (code: string) => code.replaceAll('_', ' ')

// ---- settings -------------------------------------------------------------------------

type FieldKey = keyof AuditSetting

const FIELDS: readonly { key: FieldKey; label: string }[] = [
  { key: 'enable', label: 'Enable' },
  { key: 'enableNorthbound', label: 'Northbound' },
  { key: 'severity', label: 'Severity' },
  { key: 'debounceBegin', label: 'Debounce begin' },
  { key: 'debounceEnd', label: 'Debounce end' },
  { key: 'thumbnailEnabled', label: 'Thumbnail' },
  { key: 'generateAlarms', label: 'generateAlarms' },
]

function valueText(key: FieldKey, value: AuditSetting[FieldKey], expected: boolean): string {
  if (value === undefined) return '–'
  if (typeof value === 'boolean') return value ? 'On' : 'Off'
  if (typeof value === 'number') return `${expected ? 'at most ' : ''}${value} s`
  return key === 'severity' && expected ? `${value} or higher` : value
}

/** Does the value found on the device break the expectation? Minimum severity and debounce limits are not equalities. */
function differs(key: FieldKey, expected: AuditSetting, actual: AuditSetting | null, finding: Finding): boolean {
  if (actual === null) return true
  switch (key) {
    case 'severity':
      return finding.problems.includes('severity_below_min')
    case 'debounceBegin':
      return finding.problems.includes('debounce_begin_exceeded')
    case 'debounceEnd':
      return finding.problems.includes('debounce_end_exceeded')
    default: {
      const want = expected[key]
      const got = actual[key]
      return typeof want === 'string' && typeof got === 'string' ? want.toLowerCase() !== got.toLowerCase() : want !== got
    }
  }
}

function presentFields(expected: AuditSetting) {
  return FIELDS.filter((f) => expected[f.key] !== undefined && expected[f.key] !== '')
}

/** What the profile requires of one finding: one line per setting. */
export function ExpectedSettings({ finding }: { finding: Finding }) {
  return (
    <ul className="flex flex-col">
      {presentFields(finding.expected).map((f) => (
        <li key={f.key}>
          <span className="text-fg-2">{f.label}: </span>
          {valueText(f.key, finding.expected[f.key], true)}
        </li>
      ))}
    </ul>
  )
}

/** What was found on the vDCM, line by line against the expectation; a line that breaks it carries a glyph and the word "differs". */
export function ActualSettings({ finding }: { finding: Finding }) {
  if (finding.actual === null) {
    return (
      <span className="text-fg-2">
        {finding.status === 'missing' ? 'Not found on the device' : 'Not read'}
      </span>
    )
  }
  const actual = finding.actual
  return (
    <ul className="flex flex-col">
      {presentFields(finding.expected).map((f) => {
        const bad = differs(f.key, finding.expected, actual, finding)
        return (
          <li key={f.key} data-differs={bad}>
            <span className="text-fg-2">{f.label}: </span>
            <span className={cn(bad && 'font-semibold')}>{valueText(f.key, actual[f.key], false)}</span>
            {bad && (
              <>
                <TriangleAlert className="ml-1 inline size-3.5 align-text-bottom text-state-warning" aria-hidden="true" />
                <span className="sr-only"> (differs)</span>
              </>
            )}
          </li>
        )
      })}
    </ul>
  )
}

/** Before or after of one change: only the settings that the change touches. */
export function ChangeSettings({ setting, keys }: { setting: AuditSetting; keys: readonly FieldKey[] }) {
  return (
    <>
      {FIELDS.filter((f) => keys.includes(f.key)).map((f, i) => (
        <span key={f.key}>
          {i > 0 && ', '}
          <span className="text-fg-2">{f.label} </span>
          {valueText(f.key, setting[f.key], false)}
        </span>
      ))}
    </>
  )
}

/** The settings a change sets (those present in `after`). */
export const changedKeys = (after: AuditSetting): FieldKey[] =>
  FIELDS.filter((f) => after[f.key] !== undefined).map((f) => f.key)

// ---- errors ---------------------------------------------------------------------------

export type AuditAction = 'run' | 'preview' | 'apply'

/** What the user reads when a call fails. Never includes anything but the server's problem text. */
export function auditErrorText(error: unknown, action: AuditAction): string {
  if (!(error instanceof ApiError)) return 'Could not reach the monitor. Check your network connection and try again.'
  const detail = error.message.replace(/[.\s]+$/, '')
  switch (error.status) {
    case 409:
      return action === 'apply'
        ? `Nothing was changed. The device is busy with another audit or fix, or has no privileged credential: ${detail}.`
        : `The device is busy with another audit or fix. Try again in a moment: ${detail}.`
    case 502:
      return action === 'apply'
        ? `Nothing was changed. The device could not be read: ${detail}.`
        : `The device could not be read: ${detail}.`
    case 504:
      return 'The device did not answer in time. Try again later.'
    case 403:
      return action === 'run' ? 'Your role may not run an audit.' : 'Only administrators may fix drift.'
    default:
      return detail
  }
}

/** Message of a 422 for one field, e.g. a wrong typed name for `confirm`. */
export function fieldError(error: unknown, field: string): string | undefined {
  if (!(error instanceof ApiError) || error.status !== 422) return undefined
  return error.problem?.errors?.find((e) => e.field === field)?.message
}
