import { useQuery } from '@tanstack/react-query'
import { X } from 'lucide-react'
import { serviceQuery } from '@/api/services'

/** The service an alarm list is limited to (`serviceId` in the URL, e.g. from "Alarms in this window" on a chart), with a way to drop it. */
export function ServiceFilterChip({ serviceId, onClear }: { serviceId: string; onClear: () => void }) {
  const service = useQuery(serviceQuery(serviceId))
  const name = service.data?.service.name ?? serviceId
  return (
    <span className="inline-flex items-center gap-1 rounded-chip border border-accent bg-raised py-0.5 pr-0.5 pl-2" data-testid="service-filter-chip">
      <span className="text-fg-2">Service</span> <span className="font-medium">{name}</span>
      <button
        type="button"
        aria-label={`Remove the service filter ${name}`}
        onClick={onClear}
        className="inline-flex size-5 items-center justify-center rounded-chip text-fg-2 hover:bg-surface hover:text-fg"
      >
        <X className="size-3.5" aria-hidden="true" />
      </button>
    </span>
  )
}
