import { DELIVERY_STATUSES, type DeliveryStatus } from '@/api/notifications'

export const TABS = [
  { id: 'rules', label: 'Rules' },
  { id: 'channels', label: 'Channels' },
  { id: 'maintenance', label: 'Maintenance and silences' },
  { id: 'deliveries', label: 'Delivery log' },
] as const
export type TabId = (typeof TABS)[number]['id']

/** Old links only: `range=24h|7d|30d`. The delivery log reads the shared window; these are rewritten to it (DeliveriesPanel). */
export const LEGACY_RANGES = ['24h', '7d', '30d'] as const
export type LegacyRange = (typeof LEGACY_RANGES)[number]
/** Length of the window the delivery log shows when the URL has none. */
export const DEFAULT_RANGE_SECONDS = 7 * 86_400

/** URL state of the Notifications page (UI_DESIGN §1.7): the tab and the delivery log filters. Defaults stay out of the URL. The period is the shared window (`from` / `to`). */
export interface NotificationsSearch {
  tab?: Exclude<TabId, 'rules'>
  status?: DeliveryStatus
  channel?: string
  q?: string
  range?: LegacyRange
}

const text = (v: unknown): string | undefined => (typeof v === 'string' && v.trim() !== '' ? v.trim() : undefined)

/**
 * Keys with a value this page does not know come back as undefined on purpose: the router merges the validated
 * search over the raw one, so an invalid value only disappears if it is overwritten.
 */
export function validateNotificationsSearch(search: Record<string, unknown>): NotificationsSearch {
  const tab = TABS.find((t) => t.id === search.tab)
  const status = DELIVERY_STATUSES.find((s) => s === search.status)
  const range = LEGACY_RANGES.find((r) => r === search.range)
  return {
    tab: tab && tab.id !== 'rules' ? tab.id : undefined,
    status,
    channel: text(search.channel),
    q: text(search.q),
    range,
  }
}
