import * as DropdownMenu from '@radix-ui/react-dropdown-menu'
import { Check, ChevronDown, Eraser, History, X } from 'lucide-react'
import { useEffect, useRef, useState, useSyncExternalStore, type MouseEvent } from 'react'
import { cn } from '@/lib/cn'
import { shortenMiddle } from './describePlace'
import { TRAIL_OPEN_EVENT, type Trail } from './useTrail'
import type { TrailEntry } from './store'

/** Width from which the chips are shown in the bar; below it the bar is one "Recent" dropdown. */
export const WIDE_QUERY = '(min-width: 1024px)'
const CHIP_CHARS = 30
export const RESTORES = 'Restores filters, time window and tags'

/** A browser without matchMedia (tests, old engines) counts as wide. */
function useIsWide(): boolean {
  return useSyncExternalStore(
    (notify) => {
      if (typeof window.matchMedia !== 'function') return () => undefined
      const query = window.matchMedia(WIDE_QUERY)
      query.addEventListener('change', notify)
      return () => {
        query.removeEventListener('change', notify)
      }
    },
    () => typeof window.matchMedia !== 'function' || window.matchMedia(WIDE_QUERY).matches,
    () => true,
  )
}

const tooltip = (entry: TrailEntry) => [entry.title, entry.summary, RESTORES].filter((line) => line !== '').join('\n')

const itemClass =
  'flex min-w-0 cursor-pointer items-center gap-2 rounded-chip px-2 py-1.5 outline-none data-[highlighted]:bg-surface'

function Chip({ entry, current, trail }: { entry: TrailEntry; current: boolean; trail: Trail }) {
  const link = useRef<HTMLAnchorElement>(null)
  useEffect(() => {
    if (current) link.current?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
  }, [current])
  const open = (event: MouseEvent<HTMLAnchorElement>) => {
    // A modified click keeps its browser meaning (new tab, window): the address is a real link.
    if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return
    event.preventDefault()
    trail.go(entry)
  }
  return (
    <li className="min-w-0 shrink">
      <span
        className={cn(
          'inline-flex max-w-[17rem] min-w-0 items-center rounded-chip border',
          current ? 'border-accent bg-raised font-semibold' : 'border-line bg-surface hover:bg-raised',
        )}
      >
        <a
          ref={link}
          href={entry.url}
          title={tooltip(entry)}
          aria-label={entry.title}
          aria-current={current ? 'page' : undefined}
          onClick={open}
          className={cn('min-w-0 truncate py-0.5 pl-2 whitespace-nowrap', current ? 'pr-2' : 'pr-1')}
        >
          {shortenMiddle(entry.title, CHIP_CHARS)}
        </a>
        {!current && (
          <button
            type="button"
            aria-label={`Remove ${entry.title} from the trail`}
            title="Remove from the trail"
            onClick={() => {
              trail.remove(entry.id)
            }}
            className="inline-flex items-center self-stretch rounded-r-chip px-1 text-fg-2 hover:text-fg"
          >
            <X className="size-3" aria-hidden="true" />
          </button>
        )}
      </span>
    </li>
  )
}

function RecentMenu({ trail, wide, open, onOpenChange }: { trail: Trail; wide: boolean; open: boolean; onOpenChange: (open: boolean) => void }) {
  // Newest first, like any history list; the strip keeps its own, stable order.
  const rows = [...trail.entries].reverse()
  return (
    <DropdownMenu.Root open={open} onOpenChange={onOpenChange}>
      <DropdownMenu.Trigger
        aria-label="Recent places"
        className={cn(
          'inline-flex items-center gap-1.5 rounded-chip border border-line bg-surface px-2 py-0.5 hover:bg-raised',
          !wide && 'min-w-0 flex-1',
        )}
      >
        <History className="size-3.5 shrink-0" aria-hidden="true" />
        {!wide && <span className="font-medium">Recent</span>}
        {!wide && (
          <span className="min-w-0 flex-1 truncate text-left text-fg-2">
            {trail.entries.find((e) => e.id === trail.currentId)?.title ?? ''}
          </span>
        )}
        <ChevronDown className="size-3.5 shrink-0" aria-hidden="true" />
      </DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content
          align="start"
          sideOffset={4}
          collisionPadding={8}
          className="z-50 max-h-[70dvh] w-[min(34rem,calc(100vw-1rem))] overflow-y-auto rounded-card border border-line bg-raised p-1 text-fg shadow-raised max-lg:w-[calc(100vw-1rem)]"
        >
          <DropdownMenu.Label className="section-label px-2 py-1">Recent places</DropdownMenu.Label>
          {rows.map((entry) => {
            const current = entry.id === trail.currentId
            const detail = entry.summary.split('\n').join(' · ')
            return (
              <div key={entry.id} className="flex items-center">
                <DropdownMenu.Item
                  className={cn(itemClass, 'flex-1')}
                  aria-current={current ? 'page' : undefined}
                  title={tooltip(entry)}
                  onSelect={() => {
                    trail.go(entry)
                  }}
                >
                  <span className="inline-flex size-4 shrink-0 items-center justify-center">
                    {current && <Check className="size-3.5 text-accent" aria-hidden="true" />}
                  </span>
                  <span className="min-w-0 flex-1">
                    <span className={cn('block truncate', current && 'font-semibold')}>{entry.title}</span>
                    {detail !== '' && <span className="block truncate text-fg-2">{detail}</span>}
                  </span>
                </DropdownMenu.Item>
                {!current && (
                  <DropdownMenu.Item
                    className={cn(itemClass, 'shrink-0 px-2')}
                    aria-label={`Remove ${entry.title} from the trail`}
                    onSelect={(event) => {
                      event.preventDefault() // the list stays open for the next one
                      trail.remove(entry.id)
                    }}
                  >
                    <X className="size-3.5" aria-hidden="true" />
                  </DropdownMenu.Item>
                )}
              </div>
            )
          })}
          <DropdownMenu.Separator className="my-1 h-px bg-line" />
          <DropdownMenu.Item
            className={itemClass}
            onSelect={() => {
              trail.clear()
            }}
          >
            <Eraser className="size-3.5" aria-hidden="true" />
            Clear trail
          </DropdownMenu.Item>
          <p className="px-2 py-1 text-fg-2">{RESTORES}.</p>
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  )
}

/**
 * The recent-places bar, between the top bar and the page: the last five places as chips (oldest first, the current one
 * marked), each a link to the address it was saved with. Below 1024 px it is one "Recent" dropdown. Outside <main>, so the
 * sticky toolbars of the pages are unaffected.
 */
export function TrailBar({ trail }: { trail: Trail }) {
  const wide = useIsWide()
  const [open, setOpen] = useState(false)
  useEffect(() => {
    const show = () => {
      setOpen(true)
    }
    window.addEventListener(TRAIL_OPEN_EVENT, show)
    return () => {
      window.removeEventListener(TRAIL_OPEN_EVENT, show)
    }
  }, [])

  if (trail.entries.length === 0) return null
  return (
    <nav aria-label="Recent places" className="flex items-center gap-2 border-b border-line bg-surface px-3 py-1 text-data">
      {wide ? (
        <>
          <span className="section-label shrink-0">Recent</span>
          <ol className="flex min-w-0 flex-1 items-center gap-1.5 overflow-x-auto py-0.5">
            {trail.entries.map((entry) => (
              <Chip key={entry.id} entry={entry} current={entry.id === trail.currentId} trail={trail} />
            ))}
          </ol>
        </>
      ) : null}
      <RecentMenu trail={trail} wide={wide} open={open} onOpenChange={setOpen} />
    </nav>
  )
}
