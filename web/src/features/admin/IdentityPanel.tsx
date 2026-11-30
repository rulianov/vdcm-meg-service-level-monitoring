import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useState } from 'react'
import { identityQuery, type ServiceIdentity } from '@/api/correlation'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'

const BASIS_LABEL: Record<ServiceIdentity['basis'], string> = {
  sync_id: 'Sync ID',
  channel_id: 'Channel ID',
  name: 'Name',
  generic_name: 'Generated name',
  anchor: 'No name',
}

/**
 * Services without a reliable identity (docs/DESIGN_PROGRAMME_LEVEL.md section 6): what makes the monitor believe the service is one
 * programme, how far to trust it, and what to configure to make it reliable (a name, a channel ID on the programme, a pin).
 */
export function IdentityPanel(): React.JSX.Element {
  const [all, setAll] = useState(false)
  const q = useQuery(identityQuery(!all))
  if (q.isPending) return <SkeletonRows rows={5} />
  if (q.isError) return <QueryError what="the service identities" error={q.error} onRetry={() => void q.refetch()} />
  const r = q.data
  return (
    <section aria-labelledby="identity-title" className="flex flex-col gap-3">
      <h2 id="identity-title" className="text-title font-semibold">
        Services without a reliable identity
      </h2>
      <p className="text-fg-2">
        {r.unreliable} of {r.services} services. A service is reliable when its programme is named by a channel ID on the programme, a sync ID or a name no other service has. A
        channel ID set on a whole transport stream that carries several services names the stream, not the programme. To make a service reliable give its programme a name or a
        channel ID on the device, pin the link in the review queue, or say with a programme override which entities are one programme and which are different.
      </p>
      <label className="inline-flex items-center gap-2">
        <input type="checkbox" checked={all} onChange={(e) => { setAll(e.target.checked) }} />
        Show every service
      </label>
      {r.items.length === 0 ? (
        <p role="status" className="text-fg-2">
          Every service has a reliable identity.
        </p>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full border-collapse text-left text-data">
            <caption className="sr-only">Identity basis and confidence of the services, least reliable first</caption>
            <thead>
              <tr className="text-fg-2">
                {['Service', 'Devices', 'Basis', 'Confidence', 'Why'].map((h) => (
                  <th key={h} scope="col" className="px-2 py-1 font-semibold">
                    {h}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {r.items.map((s) => (
                <tr key={s.anchor} data-identity-row={s.anchor} data-reliable={s.reliable} className="border-t border-line align-top">
                  <th scope="row" className="px-2 py-1 font-medium">
                    {s.name}
                    {s.generated && <span className="ml-1 text-fg-2">(generated name)</span>}
                  </th>
                  <td className="px-2 py-1">{s.vdcms.join(', ')}</td>
                  <td className="px-2 py-1">{BASIS_LABEL[s.basis]}</td>
                  <td className="px-2 py-1 num">{Math.round(s.confidence * 100)} %</td>
                  <td className="px-2 py-1 text-fg-2">
                    {s.reasons.join('. ')}
                    {s.serviceId && (
                      <Link
                        to="/admin"
                        search={{ tab: 'programmes', service: s.serviceId } as never}
                        className="ml-2 text-accent underline-offset-2 hover:underline"
                        aria-label={`Programme overrides for ${s.name}`}
                      >
                        Programme overrides
                      </Link>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}
