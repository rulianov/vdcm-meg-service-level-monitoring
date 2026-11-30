import { Link } from '@tanstack/react-router'
import { Check, Info, TriangleAlert } from 'lucide-react'
import { useMemo, useState } from 'react'
import type { AlarmTimelineResult } from '@/api/alarmTimeline'
import { ExpandButton } from '@/features/metrics/chartFocus/context'
import { FocusableChart } from '@/features/metrics/chartFocus/FocusableChart'
import { etrFocusId, type FocusSubject } from '@/features/metrics/chartFocus/ids'
import { cn } from '@/lib/cn'
import type { AlarmMarker } from '@/features/metrics/marker'
import type { TimeZoneMode } from '@/lib/format'
import type { AlarmApplicability } from '@/api/alarmTimeline'
import { AlarmSwatch } from './AlarmSwatch'
import { AlarmTimeline } from './AlarmTimeline'
import { auditLines, buildEtr, etrColour, groupNotes, quietIsNotHealth, unauditedVdcms, type EtrChip, type EtrGroupView, type EtrKey } from './etr'
import { describeCounts, formatDuration } from './model'
import { DEFAULT_ETR_VIEW, parseEtrView, storageKeyFor, useStoredState } from './storage'

interface EtrGraphProps {
  data: AlarmTimelineResult
  zone: TimeZoneMode
  /** Shared with the metric charts of the page: one cursor, one zoom. */
  syncKey?: string
  onZoom?: (from: number, to: number) => void
  onOpenAlarm?: (alarmId: string) => void
  /** Whose choices are remembered (the signed-in user), and about which subject. */
  storageUser?: string
  stale?: boolean
  /** "Jump to this alarm's time": drawn on every group's timeline. */
  marker?: AlarmMarker | undefined
  /** Draw this group alone, without the table of all three (the focus view's page of one group). */
  only?: EtrKey | undefined
}

/**
 * The note that makes an empty graph honest: which of the ten required alarms a vDCM does not send, with a
 * link to its alarm-settings audit. No alarm of a group is not health when the device is not allowed to
 * raise it.
 */
export function AuditNotice({ data }: { data: Pick<AlarmTimelineResult, 'audit'> }) {
  const [all, setAll] = useState(false)
  const { audit } = data
  const lines = auditLines(audit.vdcms)
  const unaudited = unauditedVdcms(audit.vdcms)
  const shown = all ? lines : lines.slice(0, 4)
  const links = [...new Map([...lines, ...unaudited].map((l) => [l.vdcmId, l.vdcmName])).entries()]
  if (!audit.available) {
    return (
      <p role="note" className="rounded-chip border border-state-warning px-2 py-1">
        There is no alarm-settings audit profile, so it is not known whether the P1, P2 and P3 alarms are enabled on the devices. An empty graph proves nothing.
      </p>
    )
  }
  if (lines.length === 0 && unaudited.length === 0) return null
  return (
    <div role="note" aria-label="Required alarms that cannot appear" className="flex flex-col gap-1 rounded-chip border border-state-warning px-2 py-1.5" data-testid="audit-notice">
      <p className="flex items-center gap-1.5 font-medium">
        <TriangleAlert className="size-4 shrink-0 text-state-warning" aria-hidden="true" />
        Some required alarms are not switched on, so a quiet graph is not proof of health.
      </p>
      {lines.length > 0 && (
        <ul className="ml-6 list-disc">
          {shown.map((l) => (
            <li key={`${l.vdcmId}-${String(l.alarmId)}`}>{l.text}</li>
          ))}
        </ul>
      )}
      {lines.length > 4 && (
        <button
          type="button"
          className="ml-6 w-fit text-accent underline-offset-2 hover:underline"
          onClick={() => {
            setAll((v) => !v)
          }}
        >
          {all ? 'Show fewer' : `Show all ${String(lines.length)}`}
        </button>
      )}
      {unaudited.length > 0 && (
        <ul className="ml-6 list-disc">
          {unaudited.map((v) => (
            <li key={v.vdcmId}>
              {v.status === 'never'
                ? `The alarm settings of device ${v.vdcmName} were never audited, so it is not known which alarms it sends.`
                : `The alarm settings of device ${v.vdcmName} could not be read, so it is not known which alarms it sends.`}
            </li>
          ))}
        </ul>
      )}
      <p className="ml-6 flex flex-wrap gap-x-4">
        {links.map(([id, name]) => (
          <Link key={id} to="/devices/$id/alarm-audit" params={{ id }} search={{}} className="text-accent underline-offset-2 hover:underline">
            Alarm audit of {name}
          </Link>
        ))}
      </p>
    </div>
  )
}

/** Short text for the chip marker; the whole sentence is the title of the chip and the note under the graph. */
function caveatShort(a: AlarmApplicability): string {
  switch (a.applies) {
    case 'none':
      return 'not expected on this service: see the note under the graph'
    case 'partial':
      return 'only possible on the transcoded part of this service: see the note under the graph'
    default:
      return 'may not apply to this subject: see the note under the graph'
  }
}

/** The sentence from the server about where an alarm can occur, so that an empty series is not read as health. */
function ApplicabilityNote({ note, chip }: { note: AlarmApplicability; chip: EtrChip | undefined }) {
  const caveat = note.applies !== 'applies'
  return (
    <li
      className={cn('flex items-start gap-1.5 rounded-chip border px-2 py-1 text-data', caveat ? 'border-state-warning' : 'border-line text-fg-2')}
      data-note={String(note.alarmId)}
      data-applies={note.applies}
    >
      {caveat ? <Info className="mt-0.5 size-3.5 shrink-0 text-accent" aria-hidden="true" /> : <Check className="mt-0.5 size-3.5 shrink-0 text-state-ok" aria-hidden="true" />}
      {chip && <AlarmSwatch colour={chip.colour} shape={chip.shape} className="mt-0.5 shrink-0" />}
      <span>{note.reason}</span>
    </li>
  )
}

function GroupSection({
  group,
  data,
  zone,
  syncKey,
  onZoom,
  onOpenAlarm,
  noted,
  hidden,
  setHidden,
  now,
  stale,
  marker,
}: {
  group: EtrGroupView
  data: AlarmTimelineResult
  zone: TimeZoneMode
  syncKey: string | undefined
  onZoom: ((from: number, to: number) => void) | undefined
  onOpenAlarm: ((alarmId: string) => void) | undefined
  noted: ReadonlySet<number>
  hidden: readonly string[]
  setHidden: (next: string[]) => void
  now: number
  stale: boolean
  marker: AlarmMarker | undefined
}) {
  const { window: win } = data
  const notes = useMemo(() => groupNotes(group, data.applicability), [group, data.applicability])
  const vdcms = useMemo(() => [...new Set(data.intervals.filter((i) => i.priority === group.key).map((i) => i.vdcmName))].sort(), [data.intervals, group.key])
  const groupKeys = group.chips.map((c) => c.key)
  const setGroup = (on: boolean) => {
    setHidden(on ? hidden.filter((h) => !groupKeys.includes(h)) : [...new Set([...hidden, ...groupKeys])])
  }
  const subject: FocusSubject = { kind: data.scope.kind === 'service' ? 'service' : 'device', id: data.scope.id }
  const graph = (
    <section aria-label={group.title} className="flex flex-col gap-2 rounded-card border border-line bg-surface p-3" data-group={group.key}>
      <header className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5">
        <h3 className="flex items-center gap-2 font-semibold">
          <span aria-hidden="true" className="inline-block size-3 rounded-sm" style={{ background: etrColour(group.key) }} />
          {group.title}
        </h3>
        <span className="text-fg-2">{group.description}</span>
        <span className="num ml-auto text-fg-2" data-testid={`${group.key}-total`}>
          {describeCounts(group.counts)}, {formatDuration(group.seconds)} of alarm time
        </span>
        <ExpandButton />
      </header>

      <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label={`${group.title} alarms to include`}>
        {group.chips.map((chip) => {
          const on = !hidden.includes(chip.key)
          const caveat = quietIsNotHealth(chip.applicability) ? chip.applicability : undefined
          return (
            <button
              key={chip.key}
              type="button"
              aria-pressed={on}
              data-chip={chip.key}
              title={caveat?.reason}
              onClick={() => {
                setHidden(on ? [...hidden, chip.key] : hidden.filter((h) => h !== chip.key))
              }}
              className={cn(
                'inline-flex items-center gap-1.5 rounded-chip border px-2 py-0.5 text-data hover:bg-raised',
                on ? 'border-line text-fg' : 'border-line text-fg-muted line-through',
              )}
              style={on ? { borderColor: chip.colour } : undefined}
            >
              <AlarmSwatch colour={on ? chip.colour : 'var(--text-muted)'} shape={chip.shape} />
              <span>{chip.name}</span>{' '}
              <span className={cn('num', chip.count === 0 ? 'text-fg-muted' : 'text-fg-2')}>{chip.count}</span>
              {chip.alarmId !== undefined && noted.has(chip.alarmId) && (
                <>
                  <TriangleAlert className="size-3.5 text-state-warning" aria-hidden="true" />
                  <span className="sr-only">not enabled on every device</span>
                </>
              )}
              {caveat && (
                <>
                  <Info className="size-3.5 text-accent" aria-hidden="true" data-applicability={caveat.applies} />
                  <span className="sr-only">{caveatShort(caveat)}</span>
                </>
              )}
            </button>
          )
        })}
        <button type="button" className="rounded-chip px-1.5 py-0.5 text-data text-accent hover:underline" onClick={() => { setGroup(true) }}>
          All
        </button>
        <button type="button" className="rounded-chip px-1.5 py-0.5 text-data text-accent hover:underline" onClick={() => { setGroup(false) }}>
          None
        </button>
      </div>

      {vdcms.length > 0 && <p className="text-data text-fg-2">All blocks of {vdcms.join(', ')}. One bar per alarm, raise to clear; PIDs are in its tooltip.</p>}

      {notes.length > 0 && (
        <ul aria-label={`${group.title} alarms that apply to part of the service only`} className="flex flex-col gap-1" data-testid={`${group.key}-notes`}>
          {notes.map((n) => (
            <ApplicabilityNote key={n.alarmId} note={n} chip={group.chips.find((c) => c.alarmId === n.alarmId)} />
          ))}
        </ul>
      )}

      <AlarmTimeline
        title={`${group.title} alarms`}
        lanes={group.typeLanes}
        window={win}
        now={now}
        zone={zone}
        {...(syncKey !== undefined && { syncKey })}
        {...(onZoom && { onZoom })}
        {...(onOpenAlarm && { onOpenAlarm })}
        {...(marker && { marker })}
        colourBy="alarm"
        maxHeight={320}
        empty={`No ${group.title} alarms in this range${group.chips.some((c) => hidden.includes(c.key)) ? ' with this filter' : ''}.`}
        stale={stale}
      />
    </section>
  )
  return (
    <FocusableChart id={etrFocusId(group.key)} title={`ETR 290 ${group.title}`} subject={subject}>
      {graph}
    </FocusableChart>
  )
}

/**
 * The P1/P2/P3 graph: per ETR 290 priority group one real-time occurrence timeline, a row per alarm type with
 * one bar per alarm from raise to clear, chips to include or leave out single alarm types, the count of the
 * group ("3 alarms (1 sustained, 2 brief)") and its alarm time in the range. A PID is an attribute of an
 * alarm, never a series or a multiplier.
 */
export function EtrGraph({ data, zone, syncKey, onZoom, onOpenAlarm, storageUser = 'anonymous', stale = false, marker, only }: EtrGraphProps) {
  const key = storageKeyFor(storageUser, data.scope.kind, data.scope.id, 'etr')
  const [view, setView] = useStoredState(key, parseEtrView, DEFAULT_ETR_VIEW)
  const hidden = view.hidden
  const hiddenSet = useMemo(() => new Set(hidden), [hidden])
  const now = Date.parse(data.generatedAt) / 1000
  const all = useMemo(() => buildEtr(data, hiddenSet, data.window, now), [data, hiddenSet, now])
  const groups = only === undefined ? all : all.filter((g) => g.key === only)
  const noted = useMemo(() => new Set(data.audit.vdcms.flatMap((v) => v.notes.map((n) => n.alarmId))), [data.audit])

  return (
    <div className="flex flex-col gap-3" data-testid="etr-graph">
      <AuditNotice data={data} />

      {only === undefined && (
      <table className="w-fit max-w-full text-left" aria-label="Alarm time per ETR 290 group">
        <caption className="sr-only">Alarm time per ETR 290 group in the chosen range</caption>
        <thead>
          <tr className="text-fg-2">
            <th scope="col" className="pr-6 font-medium">Group</th>
            <th scope="col" className="pr-6 font-medium">Alarms</th>
            <th scope="col" className="font-medium">Alarm time</th>
          </tr>
        </thead>
        <tbody>
          {groups.map((g) => (
            <tr key={g.key} data-summary={g.key}>
              <th scope="row" className="pr-6 font-medium">
                <span className="inline-flex items-center gap-2">
                  <span aria-hidden="true" className="inline-block size-3 rounded-sm" style={{ background: etrColour(g.key) }} />
                  {g.title}
                </span>
              </th>
              <td className="num pr-6">{describeCounts(g.counts)}</td>
              <td className="num">{g.seconds} s ({formatDuration(g.seconds)})</td>
            </tr>
          ))}
        </tbody>
      </table>
      )}

      {groups.map((g) => (
        <GroupSection
          key={g.key}
          group={g}
          data={data}
          zone={zone}
          syncKey={syncKey}
          onZoom={onZoom}
          onOpenAlarm={onOpenAlarm}
          noted={noted}
          hidden={hidden}
          setHidden={(next) => {
            setView({ hidden: next })
          }}
          now={now}
          stale={stale}
          marker={marker}
        />
      ))}
    </div>
  )
}
