import { useQuery } from '@tanstack/react-query'
import { ListFilter } from 'lucide-react'
import { useId, useMemo, useState, type ReactNode } from 'react'
import { alarmTimelineQuery, type AlarmTimelineResult, type TimelineSubject } from '@/api/alarmTimeline'
import type { MetricsRange } from '@/api/metrics'
import { Button } from '@/components/ui/Button'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { AlarmDrawer } from '@/features/alarms/AlarmDrawer'
import { ExpandButton } from '@/features/metrics/chartFocus/context'
import { FocusableChart } from '@/features/metrics/chartFocus/FocusableChart'
import { ALARM_TIMELINE_ID, type FocusSubject } from '@/features/metrics/chartFocus/ids'
import type { AlarmMarker } from '@/features/metrics/marker'
import type { TimeZoneMode } from '@/lib/format'
import { AlarmPicker } from './AlarmPicker'
import { AlarmTimeline } from './AlarmTimeline'
import { EtrGraph } from './EtrGraph'
import type { EtrKey } from './etr'
import { buildLanes, chosenLanes, groupAsLanes, groupLanes, type Lane } from './model'
import { DEFAULT_VIEW, parseView, storageKeyFor, useStoredState } from './storage'

/** Lanes shown before "N more"; one click adds MORE_STEP. Hundreds of lanes are legible only with a cap. */
export const LANE_CAP = 30
export const MORE_STEP = 50

interface GraphProps {
  subject: TimelineSubject
  range: MetricsRange
  zone: TimeZoneMode
  /** The cursor/zoom group of the page's metric charts; omit to use the graph on its own. */
  syncKey?: string
  onZoom?: (from: number, to: number) => void
  /** Whose choices are remembered: the signed-in user's name. */
  storageUser?: string
  /** "Jump to this alarm's time": the instant to mark and the alarm to outline (see AlarmTimelineProps.marker). */
  marker?: AlarmMarker | undefined
}

function useTimelineData(subject: TimelineSubject, range: MetricsRange) {
  return useQuery(alarmTimelineQuery(subject, range))
}

function Failed({ query, what }: { query: { error: Error; refetch: () => Promise<unknown> }; what: string }) {
  return (
    <QueryError
      what={what}
      error={query.error}
      onRetry={() => {
        void query.refetch()
      }}
    />
  )
}

function Warnings({ data }: { data: AlarmTimelineResult }) {
  if (!data.truncated && !data.warnings?.length) return null
  return (
    <p role="status" className="rounded-chip border border-state-warning px-2 py-1">
      {data.truncated
        ? `The range holds ${String(data.total)} alarms; the ${String(data.intervals.length)} open and newest are drawn. Narrow the range to see the rest. `
        : ''}
      {data.warnings?.join(' ')}
    </p>
  )
}

/**
 * Alarm timeline of a service or a vDCM: swim lanes for the alarms correlated to the subject on the time
 * axis of the Metrics tab, with a picker for single alarms and groups of alarms. Alarms of every vDCM the
 * service passes through are in it, each lane saying which.
 */
export function AlarmTimelineSection({ subject, range, zone, syncKey, onZoom, storageUser = 'anonymous', marker }: GraphProps) {
  const query = useTimelineData(subject, range)
  const [alarmId, setAlarmId] = useState<string | undefined>()
  const [picking, setPicking] = useState(false)
  const [limit, setLimit] = useState(LANE_CAP)
  const storageKey = storageKeyFor(storageUser, subject.kind, subject.id, 'timeline')
  const [view, setView] = useStoredState(storageKey, parseView, DEFAULT_VIEW)
  const data = query.data

  const allLanes = useMemo(() => buildLanes(data?.intervals ?? []), [data?.intervals])
  const chosen = useMemo(() => (data ? chosenLanes(allLanes, view.selection, data.window) : []), [allLanes, view.selection, data])
  const capped = chosen.slice(0, limit)
  const display: Lane[] = useMemo(
    () => (view.laneMode === 'group' ? groupAsLanes(capped, view.groupBy) : groupLanes(capped, view.groupBy).flatMap((g) => g.lanes)),
    [capped, view.laneMode, view.groupBy],
  )
  const hidden = chosen.length - capped.length
  const focusSubject = useMemo<FocusSubject>(() => ({ kind: subject.kind === 'service' ? 'service' : 'device', id: subject.id }), [subject.kind, subject.id])

  // Drawn once in the page and once in the focus view, from the state held above: the same picks, lanes and data. The alarm
  // drawer stays outside, so that it opens once.
  const graph = (
    <section aria-label="Alarm timeline" className="flex flex-col gap-3 rounded-card border border-line bg-surface p-3">
      <header className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <h2 className="font-semibold">
          Alarm timeline
        </h2>
        <span className="text-fg-2">
          {subject.kind === 'service' ? 'Alarms correlated to this service, on every device it passes through' : "This device's own alarms"}
        </span>
        {data && (
          <Button
            className="ml-auto"
            aria-expanded={picking}
            onClick={() => {
              setPicking((v) => !v)
            }}
          >
            <ListFilter className="size-4" aria-hidden="true" />
            Choose alarms
          </Button>
        )}
        <ExpandButton push={!data} />
      </header>

      {query.isPending ? (
        <SkeletonRows rows={4} label="Loading the alarm timeline" />
      ) : query.isError && !data ? (
        <Failed query={query} what="the alarm timeline" />
      ) : data ? (
        <>
          <Warnings data={data} />
          {picking && (
            <AlarmPicker
              lanes={allLanes}
              chosen={chosen}
              view={view}
              onChange={(next) => {
                setView(next)
                setLimit(LANE_CAP)
              }}
            />
          )}
          {data.intervals.length === 0 ? (
            <EmptyState
              tone="ok"
              title="No alarms in this range"
              description="Nothing was raised for this subject in the chosen range. Check the ETR 290 section for alarms that are switched off on a device: a quiet graph is only good news when they are on."
            />
          ) : (
            <>
              <AlarmTimeline
                title="Alarm lanes"
                lanes={display}
                window={data.window}
                now={Date.parse(data.generatedAt) / 1000}
                zone={zone}
                {...(syncKey !== undefined && { syncKey })}
                {...(onZoom && { onZoom })}
                {...(marker && { marker })}
                onOpenAlarm={setAlarmId}
                {...(view.laneMode === 'alarm' && { headings: view.groupBy })}
                stale={query.isPlaceholderData}
                empty="No alarm is chosen. Use “Choose alarms” to pick some, or go back to the default view."
              />
              {hidden > 0 && (
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-fg-2">{hidden} more {hidden === 1 ? 'alarm' : 'alarms'} not drawn.</span>
                  <Button
                    onClick={() => {
                      setLimit((n) => n + MORE_STEP)
                    }}
                  >
                    Show {Math.min(MORE_STEP, hidden)} more
                  </Button>
                  <Button
                    variant="ghost"
                    onClick={() => {
                      setLimit(Number.MAX_SAFE_INTEGER)
                    }}
                  >
                    Show all
                  </Button>
                </div>
              )}
              <Legend />
            </>
          )}
        </>
      ) : null}
    </section>
  )
  return (
    <>
      <FocusableChart id={ALARM_TIMELINE_ID} title="Alarm timeline" subject={focusSubject} range={range}>
        {graph}
      </FocusableChart>
      <AlarmDrawer
        alarmId={alarmId}
        onClose={() => {
          setAlarmId(undefined)
        }}
      />
    </>
  )
}

/** What the bars mean; every cue also has a non-colour form. */
function Legend() {
  return (
    <ul aria-label="Legend" className="flex flex-wrap gap-x-4 gap-y-1 text-data text-fg-2">
      <li>Bar colour: severity (critical, major, minor, warning, info; the icon beside the name repeats it)</li>
      <li>Arrow: still active</li>
      <li>Hatched: flapping</li>
      <li>Pale, dashed: soaking, not yet confirmed</li>
    </ul>
  )
}

/**
 * The P1/P2/P3 section: a graph per ETR 290 priority group of the subject's alarms, with the filter for
 * single alarms and the note on required alarms that a vDCM does not send.
 */
export function EtrSection({ subject, range, zone, syncKey, onZoom, storageUser = 'anonymous', marker }: GraphProps) {
  const query = useTimelineData(subject, range)
  const [alarmId, setAlarmId] = useState<string | undefined>()
  const headingId = useId()
  const data = query.data
  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-3">
      <header className="flex flex-wrap items-baseline gap-x-3">
        <h2 id={headingId} className="font-semibold">
          ETR 290 alarms: P1, P2, P3
        </h2>
        <span className="text-fg-2">Sync, CC, PAT, PMT, TS loss and PID errors (P1), transport, PTS and CAT errors (P2), unreferenced PID (P3)</span>
      </header>
      {query.isPending ? (
        <SkeletonRows rows={4} label="Loading the ETR 290 alarms" />
      ) : query.isError && !data ? (
        <Failed query={query} what="the ETR 290 alarms" />
      ) : data ? (
        <>
          <Warnings data={data} />
          <EtrGraph
            data={data}
            zone={zone}
            {...(syncKey !== undefined && { syncKey })}
            {...(onZoom && { onZoom })}
            {...(marker && { marker })}
            onOpenAlarm={setAlarmId}
            storageUser={storageUser}
            stale={query.isPlaceholderData}
          />
        </>
      ) : null}
      <AlarmDrawer
        alarmId={alarmId}
        onClose={() => {
          setAlarmId(undefined)
        }}
      />
    </section>
  )
}

/**
 * One ETR 290 group on its own: the page of the focus view of a P1, P2 or P3 chart. The same graph as in the section above, with
 * its chips and notes; `missing` is shown when the answer has no such group.
 */
export function EtrGroupFocus({ group, missing, subject, range, zone, syncKey, onZoom, storageUser = 'anonymous', marker }: GraphProps & { group: EtrKey; missing: ReactNode }) {
  const query = useTimelineData(subject, range)
  const [alarmId, setAlarmId] = useState<string | undefined>()
  const data = query.data
  let body: ReactNode = null
  if (query.isPending) body = <SkeletonRows rows={4} label="Loading the ETR 290 alarms" />
  else if (query.isError && !data) body = <Failed query={query} what="the ETR 290 alarms" />
  else if (data && !data.etr290.some((g) => g.key === group)) body = missing
  else if (data)
    body = (
      <>
        <Warnings data={data} />
        <EtrGraph
          data={data}
          zone={zone}
          only={group}
          {...(syncKey !== undefined && { syncKey })}
          {...(onZoom && { onZoom })}
          {...(marker && { marker })}
          onOpenAlarm={setAlarmId}
          storageUser={storageUser}
          stale={query.isPlaceholderData}
        />
      </>
    )
  return (
    <div className="flex flex-col gap-3">
      {body}
      <AlarmDrawer
        alarmId={alarmId}
        onClose={() => {
          setAlarmId(undefined)
        }}
      />
    </div>
  )
}
