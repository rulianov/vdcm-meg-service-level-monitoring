import type { DryRunResult } from '@/api/masks'
import { formatCount } from '@/lib/format'

const plural = (n: number, one: string, many: string) => `${formatCount(n)} ${n === 1 ? one : many}`

/** The answer of `POST /alarm-masks/dry-run`: how much ground a mask covers and which open alarms it would close. */
export function DryRunPreview({ result }: { result: DryRunResult }) {
  const { scope } = result
  return (
    <div className="flex flex-col gap-2">
      <p>
        <strong>{plural(result.openAlarms, 'open alarm', 'open alarms')}</strong>{' '}
        {result.openAlarms === 0 ? 'would be closed now. Alarms of this kind that arrive later are dropped.' : 'would be closed now with the reason “masked”. Alarms of this kind that arrive later are dropped.'}
      </p>
      <p className="text-fg-2">
        The scope covers {plural(scope.entityCount, 'entity', 'entities')} on {plural(scope.vdcms.length, 'device', 'devices')}
        {scope.truncated ? ' (cut off at the limit: the scope is unusually large)' : ''}.
      </p>
      {scope.vdcms.length > 0 && (
        <ul aria-label="Devices covered" className="flex flex-wrap gap-1.5">
          {scope.vdcms.map((v) => (
            <li key={v.id} className="rounded-chip border border-line px-1.5 text-data">
              {v.name}
              {v.alarms > 0 && <span className="text-fg-2"> · {plural(v.alarms, 'alarm', 'alarms')}</span>}
            </li>
          ))}
        </ul>
      )}
      {result.entities.length > 0 && (
        <details>
          <summary className="cursor-pointer text-fg-2">Entities with open alarms ({result.entities.length})</summary>
          <ul aria-label="Entities with open alarms" className="mt-1 flex flex-col gap-0.5">
            {result.entities.map((e) => (
              <li key={e.entityId}>
                {e.vdcmName} · {e.name} <span className="text-fg-2">({e.kind.replaceAll('_', ' ')}) · {plural(e.alarms, 'alarm', 'alarms')}</span>
              </li>
            ))}
          </ul>
        </details>
      )}
    </div>
  )
}
