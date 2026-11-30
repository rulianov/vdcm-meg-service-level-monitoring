import { useQuery } from '@tanstack/react-query'
import { vdcmHealthQuery } from '@/api/vdcmHealth'
import { HealthIcon } from '@/components/icons'
import { HEALTH_META } from '@/domain/health'
import { cn } from '@/lib/cn'
import { cpuTemperature, sensorName } from './cpuTemp'

/**
 * "CPU 63 °C" in the header of the vDCM page: the hottest CPU sensor, from the same health answer the Health tab reads
 * (same query key, so there is one request however many places show it). It turns amber, with an icon and the word, when the
 * sensor is close to its limit. Hidden when the vDCM cannot be reached, the host figures are out of date, the host reports
 * no CPU sensor, or the answer is not there yet: a stale or invented number is worse than none.
 */
export function CpuTempChip({ vdcmId, reachable }: { vdcmId: string; reachable: boolean }) {
  const health = useQuery(vdcmHealthQuery(vdcmId))
  const cpu = health.data && !health.data.hostStale ? cpuTemperature(health.data) : undefined
  if (!reachable || !cpu) return null
  const meta = cpu.state && cpu.state !== 'OK' ? HEALTH_META[cpu.state] : undefined
  const detail = `${sensorName(cpu.reading)}${cpu.reading.critCelsius ? ` · limit ${cpu.reading.critCelsius.toFixed(0)} °C` : ''}`
  return (
    <span
      data-chip="cpu-temperature"
      data-state={cpu.state}
      title={`CPU temperature: hottest CPU sensor, ${detail}`}
      className={cn(
        'chip-tone inline-flex items-center gap-1 rounded-chip border border-line px-1.5 py-px text-data whitespace-nowrap',
        meta?.tone,
      )}
    >
      {meta && <HealthIcon name={meta.icon} className="tone-fg size-3.5 shrink-0" />}
      <span className="text-fg-2">CPU</span>
      <span className="num font-semibold">{cpu.reading.celsius.toFixed(0)} °C</span>
      {meta && <span className="sr-only">({meta.label})</span>}
    </span>
  )
}
