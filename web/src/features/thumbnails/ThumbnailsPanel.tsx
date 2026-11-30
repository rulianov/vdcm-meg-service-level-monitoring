import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Pause, Play, RefreshCw } from 'lucide-react'
import { useId, useMemo, useState } from 'react'
import { useSession } from '@/api/session'
import { serviceThumbnailsQuery, type ThumbPosition } from '@/api/thumbnails'
import { Button } from '@/components/ui/Button'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { hasRole } from '@/domain/roles'
import { useNow } from '@/lib/useNow'
import { EnableDialog, type EnableTarget } from '@/features/readiness/EnableDialog'
import { ThumbnailTile } from './ThumbnailTile'

interface ThumbnailsPanelProps {
  serviceId: string
  /** The entity picked in the path diagram: when it is a position of this service the tab shows only that one. */
  selectedId?: string | undefined
  onClearSelection?: () => void
}

/** Positions grouped by stage, in the order the server sent them (stage, inputs before outputs). */
function byStage(items: readonly ThumbPosition[]): { stage: number; items: ThumbPosition[] }[] {
  const out: { stage: number; items: ThumbPosition[] }[] = []
  for (const p of items) {
    let g = out.find((x) => x.stage === p.stage)
    if (!g) {
      g = { stage: p.stage, items: [] }
      out.push(g)
    }
    g.items.push(p)
  }
  return out
}

/**
 * Live pictures along the path of a service: the inputs and outputs of every stage where a vDCM can produce one
 * (`GET /services/{id}/thumbnails`). The vDCMs capture when asked, so a tile is only refreshed while it is on screen
 * in a visible tab and not paused, and many viewers share one capture on the server.
 */
export function ThumbnailsPanel({ serviceId, selectedId, onClearSelection }: ThumbnailsPanelProps) {
  const headingId = useId()
  const session = useSession()
  const query = useQuery(serviceThumbnailsQuery(serviceId))
  const now = useNow(1000)
  const [paused, setPaused] = useState(false)
  const [refreshToken, setRefreshToken] = useState(0)
  const [enableTarget, setEnableTarget] = useState<EnableTarget | undefined>(undefined)
  const canEnable = hasRole(session.role, 'engineer')
  // A block of the diagram that is not a position (a processing step) does not filter anything.
  const picked = (query.data?.positions ?? []).find((p) => p.entityId === selectedId)
  const positions = useMemo(
    () => (query.data?.positions ?? []).filter((p) => picked === undefined || p.entityId === picked.entityId),
    [query.data, picked],
  )
  const groups = useMemo(() => byStage(positions), [positions])

  let body
  if (query.isPending) {
    body = <SkeletonRows rows={3} label="Loading thumbnails" />
  } else if (query.isError) {
    body = <QueryError what="the thumbnails" error={query.error} onRetry={() => void query.refetch()} />
  } else if (!query.data.enabled) {
    body = (
      <EmptyState
        title="Thumbnails are switched off"
        description={
          <>
            An administrator has turned live thumbnails off, so no device is asked for a picture.
            {hasRole(session.role, 'admin') && (
              <>
                {' '}
                <Link to="/admin" search={{ tab: 'thumbnails' }} className="text-accent underline-offset-2 hover:underline">
                  Change this in Admin
                </Link>
                .
              </>
            )}
          </>
        }
        className="py-6"
      />
    )
  } else if (query.data.positions.length === 0) {
    body = (
      <EmptyState
        title="No place on this path to take a picture"
        description="The service has no input or output on a device yet, or its path has not been computed."
        className="py-6"
      />
    )
  } else {
    const intervalMs = Math.max(2, query.data.refreshSeconds) * 1000
    body = (
      <div className="flex flex-col gap-4">
        {groups.map((g) => (
          <section key={g.stage} aria-label={`Stage ${g.stage}`} className="flex flex-col gap-2">
            <h3 className="section-label uppercase">Stage {g.stage}</h3>
            <div className="grid grid-cols-[repeat(auto-fill,minmax(16rem,1fr))] gap-3">
              {g.items.map((p) => (
                <ThumbnailTile
                  key={p.id}
                  serviceId={serviceId}
                  position={p}
                  intervalMs={intervalMs}
                  now={now}
                  paused={paused}
                  refreshToken={refreshToken}
                  canOpenAudit={canEnable}
                  onEnableThumbnails={canEnable ? setEnableTarget : undefined}
                />
              ))}
            </div>
          </section>
        ))}
      </div>
    )
  }

  const live = query.data?.enabled === true && positions.some((p) => p.supported)
  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-3 rounded-card border border-line bg-surface p-3">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <div className="min-w-0 flex-1 basis-64">
          <h2 id={headingId} className="text-title font-semibold">
            Thumbnails
          </h2>
          <p className="text-fg-2">
            {query.data?.enabled === false
              ? 'Live pictures are switched off.'
              : `Each picture is captured by its device when you look and refreshes about every ${String(query.data?.refreshSeconds ?? 5)} s while this page is visible.`}
          </p>
        </div>
        {live && (
          <div className="flex items-center gap-2">
            <Button aria-pressed={paused} onClick={() => { setPaused((v) => !v) }}>
              {paused ? <Play className="size-4" aria-hidden="true" /> : <Pause className="size-4" aria-hidden="true" />}
              {paused ? 'Resume all' : 'Pause all'}
            </Button>
            <Button onClick={() => { setRefreshToken((t) => t + 1) }}>
              <RefreshCw className="size-4" aria-hidden="true" />
              Refresh all
            </Button>
          </div>
        )}
      </div>
      {picked !== undefined && (
        <p className="flex flex-wrap items-center gap-2 text-fg-2">
          Showing only {picked.label}, picked in the path diagram.
          {onClearSelection && (
            <Button variant="ghost" onClick={onClearSelection}>
              Show all
            </Button>
          )}
        </p>
      )}
      {body}
      {canEnable && (
        <EnableDialog
          targets={enableTarget === undefined ? undefined : [enableTarget]}
          initialItems={['thumbnails']}
          onClose={() => {
            setEnableTarget(undefined)
          }}
          onRan={() => {
            void query.refetch()
            setRefreshToken((t) => t + 1)
          }}
        />
      )}
    </section>
  )
}
