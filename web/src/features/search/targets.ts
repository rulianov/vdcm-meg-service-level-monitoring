import type { SearchItem, SearchKind } from '@/api/search'

/** Where a hit opens. An address opens the service that owns it, or its vDCM when no service does. */
export type SearchTarget =
  | { to: '/services/$id'; params: { id: string } }
  | { to: '/devices/$id'; params: { id: string } }
  | { to: '/alarms'; search: { alarm: string } }

export function targetOf(kind: SearchKind, item: SearchItem): SearchTarget {
  switch (kind) {
    case 'service':
      return { to: '/services/$id', params: { id: item.serviceId ?? item.id } }
    case 'vdcm':
      return { to: '/devices/$id', params: { id: item.vdcmId ?? item.id } }
    case 'alarm':
      return { to: '/alarms', search: { alarm: item.id } }
    case 'address':
      return item.serviceId
        ? { to: '/services/$id', params: { id: item.serviceId } }
        : { to: '/devices/$id', params: { id: item.vdcmId ?? item.id } }
  }
}

export const KIND_LABEL: Record<SearchKind, string> = {
  service: 'Services',
  vdcm: 'Devices',
  address: 'Addresses',
  alarm: 'Open alarms',
}
