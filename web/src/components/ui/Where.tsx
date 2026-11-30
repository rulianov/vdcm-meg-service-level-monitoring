import type { EntityRef } from '@/api/readApi'
import { netText, netTitle } from '@/domain/netEndpoint'

/**
 * `vDCM › label`, with the entity kind in the tooltip. A node-level alarm belongs to the vDCM itself. An SRT or RIST stream also says its real
 * network port or destination after the label (`net :34004`, muted), which is not the internal port the label ends with; the tooltip has the sentence.
 */
export function Where({ where }: { where: EntityRef }) {
  const kind = where.kind?.replaceAll('_', ' ')
  if (!where.entityId) {
    return (
      <span title={`${where.vdcmName} (device-level)`}>
        {where.vdcmName} <span className="text-fg-2">(device)</span>
      </span>
    )
  }
  const ep = where.endpoint
  const title = [kind ? `${where.vdcmName} › ${kind} ${where.label}` : undefined, ep ? netTitle(ep) : undefined].filter((t) => t !== undefined).join('\n')
  return (
    <span title={title === '' ? undefined : title} className={ep ? 'flex min-w-0' : undefined}>
      {ep ? (
        // The name and the label give way first; the endpoint is the part that is not in the label, so it shrinks five times slower.
        <span className="min-w-0 truncate">
          {where.vdcmName} <span className="text-fg-2">›</span> {where.label}
        </span>
      ) : (
        <>
          {where.vdcmName} <span className="text-fg-2">›</span> {where.label}
        </>
      )}
      {ep && <span data-net className="num ml-2 min-w-0 shrink-[0.2] truncate text-fg-2">{netText(ep)}</span>}
    </span>
  )
}
