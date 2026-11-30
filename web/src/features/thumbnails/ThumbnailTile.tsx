import * as Dialog from '@radix-ui/react-dialog'
import { Link } from '@tanstack/react-router'
import { ImageOff, Maximize2, Pause, Play, RefreshCw, X } from 'lucide-react'
import { useId, useRef, useState } from 'react'
import { reasonText, type ThumbPosition } from '@/api/thumbnails'
import { Button } from '@/components/ui/Button'
import { StateBadge } from '@/components/ui/StateBadge'
import { asHealth } from '@/domain/health'
import { netText, netTitle } from '@/domain/netEndpoint'
import { cn } from '@/lib/cn'
import { useDocumentVisible, useInView, useThumbnail } from './useThumbnail'

/** "4 s ago", "2 min ago" for a picture's age. */
export function pictureAge(at: Date, now: Date): string {
  const s = Math.max(0, Math.round((now.getTime() - at.getTime()) / 1000))
  if (s < 60) return `${s} s ago`
  if (s < 3600) return `${Math.floor(s / 60)} min ago`
  return `${Math.floor(s / 3600)} h ago`
}

interface TileProps {
  serviceId: string
  position: ThumbPosition
  intervalMs: number
  now: Date
  /** The page-level pause. */
  paused: boolean
  refreshToken: number
  /** Engineers and above are pointed to the alarm-settings audit when a vDCM has thumbnails off. */
  canOpenAudit: boolean
  /** Engineers and above may switch the thumbnail service of a vDCM that has it off; undefined hides the button. */
  onEnableThumbnails?: ((vdcm: { id: string; name: string }) => void) | undefined
}

function sideLabel(p: ThumbPosition): string {
  const what = p.side === 'input' ? 'Input' : 'Output'
  const leg = p.leg === 'backup' ? 'backup leg' : p.leg === 'main' ? 'main leg' : `${p.leg} leg`
  return `${what} · ${p.vdcmName} · ${leg}${p.active ? '' : ' (standby)'}`
}

/**
 * One position of the path: its label and health, the latest picture (or why there is none), the age of the picture,
 * the time to the next refresh, and controls to pause, refresh and enlarge. Pictures are only requested while the tile
 * is on screen, the tab is visible and neither the tile nor the page is paused.
 */
export function ThumbnailTile({ serviceId, position, intervalMs, now, paused, refreshToken, canOpenAudit, onEnableThumbnails }: TileProps) {
  const rootRef = useRef<HTMLElement>(null)
  const titleId = useId()
  const statusId = useId()
  const [tilePaused, setTilePaused] = useState(false)
  const [enlarged, setEnlarged] = useState(false)
  const visible = useDocumentVisible()
  const inView = useInView(rootRef)
  const isPaused = paused || tilePaused
  const { state, refresh } = useThumbnail({
    serviceId,
    positionId: position.id,
    supported: position.supported,
    intervalMs,
    active: !isPaused && visible && inView,
    refreshToken,
  })

  const { frame, error } = state
  const countdown = state.nextAt !== undefined ? Math.max(0, Math.ceil((state.nextAt - now.getTime()) / 1000)) : undefined
  const reason = position.supported ? undefined : (position.reasonText ?? reasonText(position.reason))
  const failure = error !== undefined ? error.message : undefined

  let status: string
  if (!position.supported) status = ''
  else if (isPaused) status = 'Paused'
  else if (!visible) status = 'Paused while this tab is hidden'
  else if (state.busy) status = 'Refreshing…'
  else if (countdown !== undefined) status = `Next picture in ${countdown} s`
  else status = state.phase === 'idle' ? 'Waiting' : ''

  const caption = frame?.capturedAt ? `Captured ${pictureAge(frame.capturedAt, now)}` : frame ? 'Capture time unknown' : undefined
  const needsAudit = (position.supported ? error?.code : position.reason) === 'device_thumbnails_disabled'

  const picture = frame ? (
    <button
      type="button"
      onClick={() => { setEnlarged(true) }}
      aria-label={`Enlarge the picture of ${position.label}`}
      {...(position.endpoint && { title: netTitle(position.endpoint) })}
      className="group relative block size-full cursor-zoom-in"
    >
      <img
        src={frame.url}
        alt={`${position.label} on ${position.vdcmName}${position.endpoint ? `, ${netTitle(position.endpoint)}` : ''}`}
        loading="lazy"
        decoding="async"
        className="size-full object-contain"
      />
      <Maximize2
        className="absolute top-1.5 right-1.5 size-4 rounded-chip bg-canvas/80 p-0.5 text-fg opacity-0 group-hover:opacity-100 group-focus-visible:opacity-100"
        aria-hidden="true"
      />
    </button>
  ) : (
    <div
      role="status"
      className="flex size-full flex-col items-center justify-center gap-1.5 px-3 text-center text-fg-2"
      data-placeholder={position.supported ? (error ? 'failed' : 'loading') : 'unavailable'}
    >
      {position.supported && error === undefined ? (
        <span>Loading the picture…</span>
      ) : (
        <>
          <ImageOff className="size-6" aria-hidden="true" />
          <span className="font-medium text-fg">No picture</span>
          <span>{reason ?? failure}</span>
        </>
      )}
    </div>
  )

  return (
    <article
      ref={rootRef}
      aria-labelledby={titleId}
      data-position={position.id}
      className="flex min-w-0 flex-col overflow-hidden rounded-card border border-line bg-surface"
    >
      <header className="flex flex-col gap-1 px-3 pt-2.5 pb-2">
        <div className="flex items-start justify-between gap-2">
          <h3 id={titleId} className="min-w-0 font-medium break-words">
            {position.label}
          </h3>
          <StateBadge state={asHealth(position.health)} className="shrink-0" />
        </div>
        <p className="text-data text-fg-2">
          {sideLabel(position)}
          {position.scope === 'service' && ' · this service only'}
        </p>
        {position.endpoint && (
          // The network port or destination, beside the label's internal port; the sentence is the tooltip.
          <p data-net title={netTitle(position.endpoint)} className="num truncate text-data text-fg-2">
            {netText(position.endpoint)}
          </p>
        )}
      </header>

      <div className="aspect-video bg-canvas">{picture}</div>

      {frame && error !== undefined && (
        <p className="border-t border-line px-3 py-1.5 text-data text-state-warning" role="status">
          Could not refresh: {failure}
        </p>
      )}
      {frame?.stale && (
        <p className="border-t border-line px-3 py-1.5 text-data text-state-warning">
          The device could not give a new picture; this is the last one it gave.
        </p>
      )}

      <footer className="mt-auto flex flex-wrap items-center gap-x-3 gap-y-1 border-t border-line px-3 py-2">
        <p id={statusId} className="min-w-0 flex-1 text-data text-fg-2">
          {caption && <span>{caption}</span>}
          {caption && status && <span aria-hidden="true"> · </span>}
          <span>{status}</span>
        </p>
        {needsAudit && onEnableThumbnails !== undefined && (
          <Button
            onClick={() => {
              onEnableThumbnails({ id: position.vdcmId, name: position.vdcmName })
            }}
          >
            Enable thumbnails on {position.vdcmName}…
          </Button>
        )}
        {needsAudit && canOpenAudit && (
          <Link to="/devices/$id/alarm-audit" params={{ id: position.vdcmId }} className="text-data text-accent underline-offset-2 hover:underline">
            Alarm-settings audit
          </Link>
        )}
        {position.supported && (
          <div className="flex items-center gap-1">
            <Button
              variant="ghost"
              className="px-2"
              aria-pressed={tilePaused}
              aria-label={tilePaused ? `Resume ${position.label}` : `Pause ${position.label}`}
              title={tilePaused ? 'Resume refreshing' : 'Pause refreshing'}
              onClick={() => { setTilePaused((v) => !v) }}
            >
              {tilePaused ? <Play className="size-4" aria-hidden="true" /> : <Pause className="size-4" aria-hidden="true" />}
            </Button>
            <Button
              variant="ghost"
              className="px-2"
              aria-label={`Refresh ${position.label}`}
              title="Take a new picture now"
              disabled={state.busy}
              onClick={refresh}
            >
              <RefreshCw className="size-4" aria-hidden="true" />
            </Button>
          </div>
        )}
      </footer>

      <Dialog.Root open={enlarged} onOpenChange={setEnlarged}>
        <Dialog.Portal>
          <Dialog.Overlay className="fixed inset-0 z-40 bg-scrim" />
          <Dialog.Content
            className={cn(
              'fixed top-1/2 left-1/2 z-50 flex max-h-[calc(100dvh-2rem)] w-[min(60rem,calc(100vw-2rem))] -translate-x-1/2 -translate-y-1/2 flex-col',
              'rounded-card border border-line bg-raised text-fg shadow-raised',
            )}
          >
            <header className="flex items-start gap-3 border-b border-line px-4 py-3">
              <div className="min-w-0 flex-1">
                <Dialog.Title className="text-title font-semibold">{position.label}</Dialog.Title>
                <Dialog.Description className="mt-0.5 text-fg-2">
                  {sideLabel(position)}
                  {position.endpoint ? ` · ${netText(position.endpoint)}` : ''}
                  {caption ? ` · ${caption}` : ''}
                </Dialog.Description>
              </div>
              <Dialog.Close aria-label="Close" className="rounded-chip p-1 text-fg-2 hover:bg-surface hover:text-fg">
                <X className="size-4" aria-hidden="true" />
              </Dialog.Close>
            </header>
            <div className="min-h-0 flex-1 overflow-auto bg-canvas p-2">
              {frame ? (
                <img src={frame.url} alt={`${position.label} on ${position.vdcmName}, enlarged`} className="mx-auto h-auto max-h-[70dvh] w-full object-contain" />
              ) : (
                <p className="px-3 py-8 text-center text-fg-2">No picture is available.</p>
              )}
            </div>
            <footer className="flex items-center gap-2 border-t border-line px-4 py-2">
              <span className="flex-1 text-data text-fg-2">{status}</span>
              {position.supported && (
                <Button onClick={refresh} disabled={state.busy}>
                  <RefreshCw className="size-4" aria-hidden="true" />
                  Refresh
                </Button>
              )}
            </footer>
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog.Root>
    </article>
  )
}
