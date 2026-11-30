import { Link } from '@tanstack/react-router'
import { X } from 'lucide-react'
import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { SEVERITY_META, asSeverity } from '@/domain/severity'
import type { IncidentClick, IncidentClickHandler } from './MetricChart'
import { ALARMS_IN_WINDOW, useAlarmsSearch, type AlarmScope } from './WindowNote'

interface Picked extends IncidentClick {
  id: string
}

const WIDTH = 288

/**
 * A click on an incident mark opens this small popover: open the incident in the Alarms page's Incidents view, or the
 * alarms of the tab's scope in the window the tab shows (the window is in the URL and travels with the link). Escape, a
 * click elsewhere or either link closes it.
 */
function IncidentPopover({ picked, scope, onClose }: { picked: Picked; scope: AlarmScope; onClose: () => void }) {
  const ref = useRef<HTMLDivElement>(null)
  const search = useAlarmsSearch(scope)
  useEffect(() => {
    ref.current?.querySelector<HTMLElement>('a')?.focus()
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
    }
    const onDown = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) onClose()
    }
    document.addEventListener('keydown', onKey)
    document.addEventListener('mousedown', onDown)
    // The popover is fixed to the screen: once the page scrolls under it, it no longer points at its mark.
    window.addEventListener('scroll', onClose, true)
    return () => {
      document.removeEventListener('keydown', onKey)
      document.removeEventListener('mousedown', onDown)
      window.removeEventListener('scroll', onClose, true)
    }
  }, [onClose])

  const left = Math.max(8, Math.min(picked.x - 12, window.innerWidth - WIDTH - 8))
  const flip = picked.y > window.innerHeight - 170
  const severity = SEVERITY_META[asSeverity(picked.severity)].label
  const link = 'block rounded-chip px-2 py-1 text-accent underline-offset-2 hover:bg-surface hover:underline focus-visible:outline-2'
  return (
    <div
      ref={ref}
      role="dialog"
      aria-label={`Incident ${picked.title}`}
      data-testid="incident-popover"
      className="fixed z-50 flex flex-col gap-1 rounded-card border border-line bg-raised p-2 text-data text-fg shadow-raised"
      style={{ left, width: WIDTH, ...(flip ? { bottom: window.innerHeight - picked.y + 8 } : { top: picked.y + 8 }) }}
    >
      <div className="flex items-start gap-2">
        <p className="min-w-0 flex-1">
          <span className="block truncate font-medium" title={picked.title}>
            {picked.title}
          </span>
          <span className="text-fg-2">{severity} incident</span>
        </p>
        <button type="button" aria-label="Close" onClick={onClose} className="inline-flex size-6 shrink-0 items-center justify-center rounded-chip text-fg-2 hover:bg-surface hover:text-fg">
          <X className="size-4" aria-hidden="true" />
        </button>
      </div>
      <Link to="/alarms" search={{ view: 'incidents', incident: picked.id }} className={link} onClick={onClose}>
        Open incident
      </Link>
      <Link to="/alarms" search={search} className={link} onClick={onClose}>
        {ALARMS_IN_WINDOW}
      </Link>
    </div>
  )
}

/** The handler for `MetricChart.onIncidentClick` and the popover it opens (render `menu` once per tab). */
export function useIncidentMenu(scope: AlarmScope): { onIncidentClick: IncidentClickHandler; menu: ReactNode } {
  const [picked, setPicked] = useState<Picked | null>(null)
  const onIncidentClick = useCallback<IncidentClickHandler>((id, _from, _to, at) => {
    setPicked({ id, ...at })
  }, [])
  const close = useCallback(() => {
    setPicked(null)
  }, [])
  return { onIncidentClick, menu: picked && <IncidentPopover picked={picked} scope={scope} onClose={close} /> }
}
