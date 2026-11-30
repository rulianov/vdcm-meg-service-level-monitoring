import { Info } from 'lucide-react'
import { Button } from '@/components/ui/Button'
import { displayTag, isInside, listSelection } from '@/lib/deviceTags/filter'
import { useTagActions, useTagFilter } from './useTagFilter'

const WHERE: Record<'service' | 'alarm' | 'incident', (tags: string) => string> = {
  service: (t) => `This service's devices are tagged ${t}`,
  alarm: (t) => `This alarm's device is tagged ${t}`,
  incident: (t) => `This incident's devices are tagged ${t}`,
}

const MAX_ADD = 3

/**
 * A deep link can open something that lies outside the tag filter. It is shown anyway (never a 404); this banner says which
 * tags its devices carry and offers to widen the filter. Nothing is shown when no filter is applied, when the page is a
 * Devices page, when the object's devices carry no tag, or when one of its tags is inside the filter.
 */
export function OutsideFilterBanner({ what, deviceTags }: { what: 'service' | 'alarm' | 'incident'; deviceTags: readonly string[] | undefined }) {
  const filter = useTagFilter()
  const { clear, add } = useTagActions()
  if (!filter.applied || !deviceTags || deviceTags.length === 0) return null
  if (isInside(filter.tags, deviceTags)) return null
  return (
    <div role="status" className="flex flex-wrap items-center gap-x-3 gap-y-1.5 rounded-card border border-line bg-raised px-3 py-2">
      <Info className="size-4 shrink-0 text-accent" aria-hidden="true" />
      <span>
        {WHERE[what](deviceTags.map(displayTag).join(' + '))}, outside your filter ({listSelection(filter.tags)}).
      </span>
      <span className="ml-auto flex flex-wrap gap-2">
        <Button onClick={clear}>Show all devices</Button>
        {deviceTags.length <= MAX_ADD &&
          deviceTags.map((tag) => (
            <Button
              key={tag}
              onClick={() => {
                add(tag)
              }}
            >
              Add {tag} to filter
            </Button>
          ))}
      </span>
    </div>
  )
}
