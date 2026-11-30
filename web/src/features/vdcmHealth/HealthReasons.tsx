import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { vdcmHealthQuery, type HealthReason } from '@/api/vdcmHealth'
import { HealthIcon } from '@/components/icons'
import { HEALTH_META, type HealthState } from '@/domain/health'
import { AlarmDrawer } from '@/features/alarms/AlarmDrawer'
import { cn } from '@/lib/cn'
import { formatRelative } from '@/lib/format'
import { useNow } from '@/lib/useNow'

const LEVEL_STATE: Record<HealthReason['level'], HealthState> = { ALARM: 'ALARM', WARNING: 'WARNING', UNKNOWN: 'UNKNOWN' }

/**
 * Why the vDCM is not OK, at the top of the Overview tab (UI_DESIGN §4.5): the reachability findings and the
 * open alarms that belong to the vDCM itself, the same ones that decide its health state on the server.
 * Nothing is shown for an OK vDCM, and while the summary loads or fails the page stays as it was.
 */
export function HealthReasons({ vdcmId, health, onOpenTab }: { vdcmId: string; health: HealthState; onOpenTab: (tab: 'health' | 'alarms') => void }) {
  const query = useQuery(vdcmHealthQuery(vdcmId))
  const now = useNow(30_000)
  const [alarmId, setAlarmId] = useState<string | undefined>(undefined)

  if (health === 'OK' || health === 'MAINTENANCE') return null
  const reasons = query.data?.reasons ?? []

  return (
    <section aria-labelledby="ov-why" className="flex flex-col gap-2 lg:col-span-2">
      <h2 id="ov-why" className="font-semibold">
        Why this device is {health}
      </h2>
      {query.isPending ? (
        <p role="status" className="text-fg-2">Loading the reasons…</p>
      ) : query.isError && !query.data ? (
        <p role="alert" className="text-state-alarm">Could not load the reasons: {query.error.message}</p>
      ) : reasons.length === 0 ? (
        <p className="text-fg-2">
          No open finding explains this state. It is recalculated every few seconds, so it may be about to change.
        </p>
      ) : (
        <ul className="flex flex-col gap-1.5">
          {reasons.map((r) => {
            const meta = HEALTH_META[LEVEL_STATE[r.level]]
            return (
              <li key={`${r.kind}-${r.alarmId ?? r.text}`} className={cn('flex flex-wrap items-baseline gap-x-2 gap-y-0.5 rounded-chip border border-line px-2 py-1.5', meta.tone)} data-level={r.level}>
                <span className="inline-flex items-center gap-1">
                  <HealthIcon name={meta.icon} className="tone-fg size-4 shrink-0" />
                  <span className="font-semibold">{meta.label}</span>
                </span>
                <span className="min-w-0 break-words">{r.text}</span>
                {r.since && <time dateTime={r.since} className="text-data text-fg-2">since {formatRelative(new Date(r.since), now)}</time>}
                {r.alarmId && (
                  <button
                    type="button"
                    onClick={() => {
                      setAlarmId(r.alarmId)
                    }}
                    className="text-accent underline-offset-2 hover:underline"
                  >
                    Open alarm
                  </button>
                )}
              </li>
            )
          })}
        </ul>
      )}
      <p className="text-data text-fg-2">
        Details:{' '}
        {(['health', 'alarms'] as const).map((tab, i) => (
          <span key={tab}>
            {i > 0 && ', '}
            <button
              type="button"
              onClick={() => {
                onOpenTab(tab)
              }}
              className="text-accent underline-offset-2 hover:underline"
            >
              {tab === 'health' ? 'Health' : 'Alarms'} tab
            </button>
          </span>
        ))}
      </p>
      <AlarmDrawer
        alarmId={alarmId}
        onClose={() => {
          setAlarmId(undefined)
        }}
      />
    </section>
  )
}
