import type { ReactNode } from 'react'
import { UNTAGGED, titleScope } from '@/lib/deviceTags/filter'
import { ShowAllDevices } from './ShowAllDevices'
import type { TagFilter } from './useTagFilter'

/** "tag Lab", "tags Lab, Dallas +1", or "untagged devices" for Untagged alone: reads after "for". */
const where = (filter: TagFilter): string => {
  const [only] = filter.tags
  if (filter.tags.length === 1 && only === UNTAGGED) return 'untagged devices'
  return `${filter.tags.length === 1 ? 'tag' : 'tags'} ${titleScope(filter.tags)}`
}

/** " for tag Lab" when a tag filter is applied to the page, otherwise "". */
export function scopeSuffix(filter: TagFilter): string {
  return filter.applied ? ` for ${where(filter)}` : ''
}

export interface Empty {
  title: string
  description?: string
  action?: ReactNode
}

/**
 * Empty-state wording of a page that the tag filter narrows: "No open alarms for tag Lab" with a "Show all devices"
 * button. Without an applied filter `plain` is returned as it is. `what` is the title without the scope ("No open
 * alarms"), `filtered` what to add about the filter.
 */
export function tagEmpty(filter: TagFilter, plain: Empty, what: string, filtered?: string): Empty {
  if (!filter.applied) return plain
  return {
    title: `${what} for ${where(filter)}`,
    description: filtered ?? 'The tag filter is on: devices with other tags are not counted here.',
    action: <ShowAllDevices />,
  }
}
