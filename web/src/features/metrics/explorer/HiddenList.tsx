import { ChevronRight, Eye } from 'lucide-react'
import { Button } from '@/components/ui/Button'
import { cn } from '@/lib/cn'
import type { HiddenEntry, HiddenReason } from './visibility'

/*
 * The last block of the Metrics tab: everything that is not on the page, why, and how to bring it back. "Hidden by you" is the
 * reader's own Hide; "display preferences" is the global switch; "not relevant" is a section that does not fit what the
 * service's blocks are (an RTP/FEC section on an ABR2TS input). The data of all of it is still collected and stored.
 */

const REASON: Record<HiddenReason, string> = {
  user: 'hidden by you',
  preference: 'off in display preferences',
  irrelevant: 'not relevant for this service',
}

export interface HiddenListProps {
  entries: readonly HiddenEntry[]
  /** Entries that are on the page for now only (found by search, or named by a link). */
  peeked: ReadonlySet<string>
  open: boolean
  onToggle: () => void
  onUnhide: (entry: HiddenEntry) => void
  onUnhideAll: () => void
  onOpenPrefs: () => void
  /** The toolbar's "Show all sections" is on. */
  showAll: boolean
  onShowAll: (on: boolean) => void
  /** There are sections that do not fit the service. */
  hasIrrelevant: boolean
}

export const entryKey = (e: Pick<HiddenEntry, 'kind' | 'id'>): string => `${e.kind}:${e.id}`

export function HiddenList(p: HiddenListProps) {
  const sections = p.entries.filter((e) => e.kind === 'section')
  const charts = p.entries.filter((e) => e.kind === 'panel')
  const row = (e: HiddenEntry) => (
    <li key={entryKey(e)} className="flex flex-wrap items-center gap-x-3 gap-y-1 py-1" data-hidden-entry={entryKey(e)}>
      <span className="min-w-0 flex-1">
        <span className="font-medium">{e.title}</span>
        {e.kind === 'panel' && <span className="text-fg-2"> · {e.sectionTitle}</span>}
        <span className="text-fg-2"> · {REASON[e.reason]}</span>
        {p.peeked.has(entryKey(e)) && <span className="text-fg-2"> · shown for now</span>}
      </span>
      <Button
        aria-label={`Unhide ${e.kind === 'panel' ? 'chart' : 'section'} ${e.title}${e.kind === 'panel' ? ` of ${e.sectionTitle}` : ''}`}
        onClick={() => {
          p.onUnhide(e)
        }}
      >
        <Eye aria-hidden="true" className="size-3.5" />
        Unhide
      </Button>
    </li>
  )
  return (
    <section id="sec-hidden" data-spy-id="hidden" aria-labelledby="sec-hidden-title" className="flex scroll-mt-[calc(var(--explorer-top,0px)+0.5rem)] flex-col">
      <div className="z-20 flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-line bg-canvas py-1.5">
        <h2 id="sec-hidden-title" className="font-semibold">
          <button type="button" aria-expanded={p.open} aria-controls="sec-hidden-body" onClick={p.onToggle} className="inline-flex min-h-7 items-center gap-1.5 rounded-chip pr-2 hover:bg-raised focus-visible:outline-2">
            <ChevronRight aria-hidden="true" className={cn('size-4 shrink-0 text-fg-2 transition-transform motion-reduce:transition-none', p.open && 'rotate-90')} />
            Hidden ({p.entries.length})
          </button>
        </h2>
        <span className="text-fg-2">Not shown on this page. The data is still collected and stored.</span>
      </div>
      {p.open && (
        <div id="sec-hidden-body" className="flex flex-col gap-3 pt-3">
          <div className="flex flex-wrap items-center gap-2">
            <Button onClick={p.onUnhideAll}>Unhide all</Button>
            {p.hasIrrelevant && (
              <Button aria-pressed={p.showAll} onClick={() => { p.onShowAll(!p.showAll) }}>
                {p.showAll ? 'Stop listing sections that do not fit' : 'List sections that do not fit'}
              </Button>
            )}
            <button type="button" className="text-accent underline-offset-2 hover:underline" onClick={p.onOpenPrefs}>
              Metrics display preferences…
            </button>
          </div>
          {sections.length > 0 && (
            <div>
              <h3 className="font-medium">Sections ({sections.length})</h3>
              <ul className="divide-y divide-line">{sections.map(row)}</ul>
            </div>
          )}
          {charts.length > 0 && (
            <div>
              <h3 className="font-medium">Charts ({charts.length})</h3>
              <ul className="divide-y divide-line">{charts.map(row)}</ul>
            </div>
          )}
        </div>
      )}
    </section>
  )
}
