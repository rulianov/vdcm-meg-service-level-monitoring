import { formatDuration } from '@/lib/duration'
import { formatNumber } from '@/features/metrics/units'

const BYTE_UNITS = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'] as const

/** Bytes with decimal units, as the vDCM's own GUI and the design mock-up show them: 6.17 GB, 57 MB. */
export function formatBytes(bytes: number | undefined): string {
  if (bytes === undefined || !Number.isFinite(bytes)) return '–'
  const abs = Math.abs(bytes)
  let i = 0
  let v = abs
  while (v >= 1000 && i < BYTE_UNITS.length - 1) {
    v /= 1000
    i++
  }
  const text = i === 0 ? String(Math.round(v)) : formatNumber(v)
  return `${bytes < 0 ? '-' : ''}${text} ${BYTE_UNITS[i] ?? 'B'}`
}

const BIT_UNITS = ['b/s', 'kb/s', 'Mb/s', 'Gb/s', 'Tb/s'] as const

/** A bit rate: 64.1 Mb/s. */
export function formatBitRate(bps: number | undefined): string {
  if (bps === undefined || !Number.isFinite(bps)) return '–'
  let i = 0
  let v = Math.abs(bps)
  while (v >= 1000 && i < BIT_UNITS.length - 1) {
    v /= 1000
    i++
  }
  return `${formatNumber(v)} ${BIT_UNITS[i] ?? 'b/s'}`
}

/** A link speed in Mb/s as "1 G", "10 G", "100 M". */
export function formatSpeed(mbps: number | undefined): string {
  if (mbps === undefined) return '–'
  return mbps >= 1000 ? `${formatNumber(mbps / 1000)} G` : `${String(mbps)} M`
}

/** A rate per second with the precision a small value needs: 0, 0.2, 12, 1.2 k. */
export function formatRate(perSecond: number | undefined, unit = ''): string {
  if (perSecond === undefined || !Number.isFinite(perSecond)) return '–'
  const text = perSecond >= 1000 ? `${formatNumber(perSecond / 1000)} k` : formatNumber(perSecond)
  return unit === '' ? text : `${text} ${unit}`
}

export function formatPercent(value: number | undefined, digits = 0): string {
  if (value === undefined || !Number.isFinite(value)) return '–'
  return `${value.toFixed(digits)} %`
}

/** The clock offset: "+0.1 ms", "-3.2 s". The sign is shown because it says which clock runs ahead. */
export function formatOffset(seconds: number | undefined): string {
  if (seconds === undefined || !Number.isFinite(seconds)) return '–'
  const abs = Math.abs(seconds)
  const sign = seconds < 0 ? '-' : '+'
  if (abs < 1e-3) return `${sign}${formatNumber(abs * 1e6)} µs`
  if (abs < 1) return `${sign}${formatNumber(abs * 1e3)} ms`
  return `${sign}${formatNumber(abs)} s`
}

/** Seconds as "61 d 3 h"; a negative number is a time already gone. */
export function formatSpan(seconds: number | undefined): string {
  if (seconds === undefined || !Number.isFinite(seconds)) return '–'
  return formatDuration(Math.abs(seconds))
}

/** "in 1 068 d 2 h", "6 d 4 h ago": how far a time is from now. */
export function formatDistance(seconds: number): string {
  return seconds < 0 ? `${formatDuration(-seconds)} ago` : `in ${formatDuration(seconds)}`
}

/** A process name group to show: the exporter's names are used as they are. */
export function eventText(e: { kind: string; subject?: string; detail?: Record<string, unknown> }): string {
  const reason = typeof e.detail?.reason === 'string' ? e.detail.reason : ''
  const down = typeof e.detail?.downSeconds === 'number' ? e.detail.downSeconds : undefined
  switch (e.kind) {
    case 'process_restart':
      return `${e.subject ?? 'A process'} restarted${
        reason === 'reappeared' && down !== undefined ? ` after being gone for ${formatDuration(down)}` : reason === 'cpu_time_reset' ? ' (its CPU time started over)' : ''
      }`
    case 'process_stopped':
      return `${e.subject ?? 'A process'} stopped`
    case 'reboot':
      return 'The host rebooted'
    default:
      return e.kind.replaceAll('_', ' ')
  }
}
