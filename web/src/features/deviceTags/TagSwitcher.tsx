import * as DropdownMenu from '@radix-ui/react-dropdown-menu'
import { useQuery } from '@tanstack/react-query'
import { Check, ChevronDown, Tag, X } from 'lucide-react'
import { deviceTagsQuery } from '@/api/deviceTags'
import { cn } from '@/lib/cn'
import { UNTAGGED, canonicalTag, describeSelection, listSelection, sameTag } from '@/lib/deviceTags/filter'
import { useTagActions, useTagFilter } from './useTagFilter'

/** Id of the pill's button. */
export const TAG_BUTTON_ID = 'tag-filter-button'

const item =
  'flex cursor-pointer items-center gap-2 rounded-chip px-2 py-1.5 outline-none data-[highlighted]:bg-surface'

function Box({ checked }: { checked: boolean }) {
  return (
    <span
      className={cn(
        'inline-flex size-3.5 shrink-0 items-center justify-center rounded-chip border',
        checked ? 'border-accent bg-accent text-on-state' : 'border-fg-2',
      )}
    >
      {checked && <Check className="size-3" strokeWidth={3} aria-hidden="true" />}
    </span>
  )
}

function Count({ n, label }: { n: number; label: string }) {
  return (
    <span className="num ml-auto pl-3 text-fg-2" title={`${n} ${label}`}>
      {n}
    </span>
  )
}

/** Keeps the menu open while several tags are ticked. */
const stay = (event: Event) => {
  event.preventDefault()
}

/**
 * The global tag filter, immediately before the time window pill: "All tags" or the tag(s) the Overview, Services, Alarms,
 * Incidents, Reports and Search are narrowed to (several tags are ORed). The choice lives in the URL (`tags`), is kept
 * through navigation and remembered per user. Devices pages ignore it, which the dimmed pill says. There is nothing to
 * switch between until a device carries a tag, so then the pill is not shown (unless a link or a stored choice names a tag:
 * the way back to "All devices" must stay reachable).
 */
export function TagSwitcher() {
  const filter = useTagFilter()
  const { toggle, clear } = useTagActions()
  const list = useQuery(deviceTagsQuery())
  const known = list.data?.tags ?? []
  const untagged = list.data?.untagged ?? 0

  if (known.length === 0 && !filter.selected) return null

  // The server's spelling wins over what the URL says ("lab" for "Lab").
  const names = known.map((t) => t.tag)
  const selected = filter.tags.map((t) => canonicalTag(t, names))
  const label = describeSelection(selected)
  const checked = (tag: string) => filter.tags.some((t) => sameTag(t, tag))
  // Selected tags the server has no devices for any more: shown so that they can be taken out.
  const stale = selected.filter((t) => t !== UNTAGGED && !names.some((n) => sameTag(n, t)))
  const showUntagged = untagged > 0 || checked(UNTAGGED)

  const dimmed = filter.onDevices
  const title = dimmed
    ? `Not applied on Devices: the list shows every device.${filter.selected ? ` Selected: ${listSelection(selected)}.` : ''}`
    : filter.selected
      ? `Showing devices tagged ${listSelection(selected)}. Click to change.`
      : 'Filter Overview, Services, Alarms, Incidents and Reports by device tag.'

  return (
    <DropdownMenu.Root>
      <DropdownMenu.Trigger
        id={TAG_BUTTON_ID}
        aria-label={`Tags: ${filter.selected ? listSelection(selected) : 'all'}${dimmed ? ' (not applied on Devices)' : ''}`}
        title={title}
        className={cn(
          'inline-flex max-w-full items-center gap-1.5 rounded-chip border px-2 py-1',
          filter.selected ? 'border-accent bg-accent text-on-state hover:brightness-110' : 'border-line bg-surface hover:bg-raised',
          dimmed && 'opacity-60',
        )}
      >
        <Tag className="size-3.5 shrink-0" aria-hidden="true" />
        <span className="truncate max-sm:max-w-28 sm:max-w-48">{label}</span>
        <ChevronDown className="size-3.5 shrink-0" aria-hidden="true" />
      </DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content
          align="end"
          sideOffset={6}
          collisionPadding={8}
          className="z-50 max-h-[min(70dvh,26rem)] min-w-56 max-w-[calc(100vw-1rem)] overflow-y-auto rounded-card border border-line bg-raised p-1 text-fg shadow-raised max-sm:w-[calc(100vw-1rem)]"
        >
          <DropdownMenu.Label className="section-label px-2 py-1">Device tags</DropdownMenu.Label>
          {dimmed && (
            <p className="px-2 pb-1.5 text-data text-fg-2">
              Not applied on Devices. It applies to Overview, Services, Alarms, Incidents and Reports.
            </p>
          )}
          {known.map((t) => (
            <DropdownMenu.CheckboxItem
              key={t.tag}
              checked={checked(t.tag)}
              onSelect={stay}
              onCheckedChange={() => {
                toggle(t.tag)
              }}
              className={item}
            >
              <Box checked={checked(t.tag)} />
              <span className="truncate">{t.tag}</span>
              <Count n={t.devices} label={t.devices === 1 ? 'device' : 'devices'} />
            </DropdownMenu.CheckboxItem>
          ))}
          {stale.map((tag) => (
            <DropdownMenu.CheckboxItem
              key={tag}
              checked
              onSelect={stay}
              onCheckedChange={() => {
                toggle(tag)
              }}
              aria-label={`Remove ${tag} from the filter (no devices)`}
              className={item}
            >
              <Box checked />
              <span className="truncate">{tag}</span>
              <span className="ml-auto flex items-center gap-1.5 pl-3 text-fg-2">
                no devices
                <X className="size-3.5" aria-hidden="true" />
              </span>
            </DropdownMenu.CheckboxItem>
          ))}
          {showUntagged && (
            <>
              <DropdownMenu.Separator className="my-1 h-px bg-line" />
              <DropdownMenu.CheckboxItem
                checked={checked(UNTAGGED)}
                onSelect={stay}
                onCheckedChange={() => {
                  toggle(UNTAGGED)
                }}
                className={item}
              >
                <Box checked={checked(UNTAGGED)} />
                Untagged
                <Count n={untagged} label="devices without a tag" />
              </DropdownMenu.CheckboxItem>
            </>
          )}
          <DropdownMenu.Separator className="my-1 h-px bg-line" />
          <DropdownMenu.Item onSelect={clear} disabled={!filter.selected} className={cn(item, 'data-[disabled]:opacity-50')}>
            All devices
          </DropdownMenu.Item>
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  )
}
