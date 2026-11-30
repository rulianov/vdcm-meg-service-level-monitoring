import * as Dialog from '@radix-ui/react-dialog'
import { Link, useRouter } from '@tanstack/react-router'
import { ExternalLink, X } from 'lucide-react'
import type { ReactNode, RefObject } from 'react'
import type { MetricsRange } from '@/api/metrics'
import { absoluteSpec, formatWindow, liveSpec } from '@/lib/timeWindow/spec'
import type { FocusSubject } from './ids'

interface OpenInNewTabProps {
  subject: FocusSubject
  chartId: string
  range: MetricsRange | undefined
}

/** The `from` and `to` of a chart's range, for a chart whose page keeps its range somewhere other than the address. */
function windowSearch(range: MetricsRange | undefined): { from?: string; to?: string } {
  if (!range) return {}
  return formatWindow(range.kind === 'preset' ? liveSpec(range.seconds) : absoluteSpec(range.from * 1000, range.to * 1000))
}

/**
 * A link to the page of the chart: the same chart, subject and time window in the address, so it can be shared and survives a
 * reload. The shared window (`from`, `to`) and the tag filter travel by themselves (the router keeps them through every link); a
 * chart whose page has a range of its own (the Health tab) names it in `range`. The tab and the alarm marker are carried so that
 * the page can say where Back goes and draw the same marker.
 */
function OpenInNewTab({ subject, chartId, range }: OpenInNewTabProps) {
  const router = useRouter({ warn: false }) as ReturnType<typeof useRouter> | undefined
  if (!router) return null
  const current = router.state.location.search as Record<string, unknown>
  const text = (v: unknown) => (typeof v === 'string' && v !== '' ? v : undefined)
  const [tab, at, alarm] = [text(current.tab), text(current.at), text(current.alarm)]
  return (
    <Link
      to="/chart/$kind/$id/$chartId"
      params={{ kind: subject.kind, id: subject.id, chartId }}
      search={{ ...windowSearch(range), ...(tab && { tab }), ...(at && { at }), ...(alarm && { alarm }) } as never}
      target="_blank"
      rel="noopener noreferrer"
      className="inline-flex min-h-7 items-center gap-1.5 rounded-chip px-2 text-data text-accent hover:bg-surface hover:underline focus-visible:outline-2"
    >
      <ExternalLink aria-hidden="true" className="size-3.5" />
      Open in new tab
    </Link>
  )
}

interface ChartFocusDialogProps {
  title: string
  chartId: string
  subject: FocusSubject | undefined
  range: MetricsRange | undefined
  onClose: () => void
  /** The Expand button that opened it: focus goes back to it, wherever the dialog was closed from. */
  returnTo: RefObject<HTMLButtonElement | null>
  children: ReactNode
}

/**
 * The focus view of a chart as an overlay: nearly the whole window (all of it on a phone), only this chart, the page behind it
 * inert and not scrolling. Radix keeps the focus inside and closes on Esc; the Close button and a click on the scrim close it too.
 * It sits under the alarm drawer (z-40/z-50), which a chart in it can open.
 */
export function ChartFocusDialog({ title, chartId, subject, range, onClose, returnTo, children }: ChartFocusDialogProps) {
  return (
    <Dialog.Root
      open
      onOpenChange={(open) => {
        if (!open) onClose()
      }}
    >
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-30 bg-scrim data-[state=open]:animate-[fade-in_150ms_ease-out]" />
        <Dialog.Content
          data-chart-focus={chartId}
          className="fixed inset-0 z-30 flex flex-col bg-raised text-fg shadow-raised sm:inset-4 sm:rounded-card sm:border sm:border-line"
          onCloseAutoFocus={(event) => {
            // The overlay has no Radix trigger (the address opens it), so focus is put back by hand.
            const button = returnTo.current
            if (button?.isConnected) {
              event.preventDefault()
              button.focus()
            }
          }}
        >
          <header className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-line px-3 py-2">
            <Dialog.Title className="min-w-0 flex-1 truncate text-title font-semibold" title={title}>
              {title}
            </Dialog.Title>
            {subject && <OpenInNewTab subject={subject} chartId={chartId} range={range} />}
            <Dialog.Close aria-label="Close" title="Close (Esc)" className="rounded-chip p-1 text-fg-2 hover:bg-surface hover:text-fg focus-visible:outline-2">
              <X className="size-4" aria-hidden="true" />
            </Dialog.Close>
          </header>
          <Dialog.Description className="sr-only">Only this chart, large, with the time window of the page. Esc closes it and returns to the page.</Dialog.Description>
          <div className="min-h-0 flex-1 overflow-y-auto p-3">{children}</div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}
