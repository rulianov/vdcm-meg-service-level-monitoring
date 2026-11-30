import { formatDateTime, formatRelative, type TimeZoneMode } from '@/lib/format'

interface RelativeTimeProps {
  iso: string
  now: Date
  zone: TimeZoneMode
  className?: string
}

/** "3 min ago" with the full date and time in the tooltip, in the zone chosen in the top bar (§3.5). */
export function RelativeTime({ iso, now, zone, className }: RelativeTimeProps) {
  const date = new Date(iso)
  return (
    <time dateTime={iso} title={formatDateTime(date, zone)} className={className}>
      {formatRelative(date, now)}
    </time>
  )
}
