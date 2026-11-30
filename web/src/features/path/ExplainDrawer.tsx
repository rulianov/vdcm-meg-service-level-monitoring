import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { explainQuery, FATE_TEXT, type Explained } from '@/api/correlation'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { Drawer } from '@/components/ui/Drawer'

/*
 * "Why is this unresolved?" (docs/UI_DESIGN.md §4.3): how the correlation decided about one input, from
 * GET /correlation/explain: the keys it looked at, every output that shares one and what became of it, the sender
 * address, and what the service step did with the link. A button in the Unresolved stub opens it.
 */

export function WhyButton({ entityId, label = 'Why is this unresolved?' }: { entityId: string; label?: string }) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <button
        type="button"
        className="nodrag nopan self-start text-accent underline-offset-2 hover:underline"
        onClick={(e) => {
          e.stopPropagation()
          setOpen(true)
        }}
      >
        {label}
      </button>
      {open && <ExplainDrawer entityId={entityId} onClose={() => { setOpen(false) }} />}
    </>
  )
}

function ExplainDrawer({ entityId, onClose }: { entityId: string; onClose: () => void }) {
  const query = useQuery(explainQuery(entityId))
  return (
    <Drawer
      open
      onOpenChange={(o) => {
        if (!o) onClose()
      }}
      title="How this input was matched"
      description={query.data ? `${query.data.input.vdcmName}: ${query.data.input.name}` : undefined}
    >
      {query.isPending ? (
        <SkeletonRows rows={4} label="Loading the explanation" />
      ) : query.isError ? (
        <QueryError what="the explanation" error={query.error} onRetry={() => void query.refetch()} />
      ) : (
        <ExplainBody ex={query.data} />
      )}
    </Drawer>
  )
}

export function ExplainBody({ ex }: { ex: Explained }) {
  return (
    <div className="flex flex-col gap-4 text-data">
      <ul className="flex flex-col gap-1">
        {ex.summary.map((s) => (
          <li key={s}>{s}</li>
        ))}
      </ul>
      {ex.trace.keys.length > 0 && (
        <section aria-label="Keys">
          <h3 className="section-label mb-1">Keys of the input</h3>
          <ul className="num flex flex-col gap-0.5">
            {ex.trace.keys.map((k) => (
              <li key={`${k.type}${k.value}`} className={k.skipped ? 'text-fg-2' : undefined}>
                {k.value} <span className="text-fg-2">({k.type}{k.skipped ? `, not used: held by ${String(k.holders)} entities` : `, ${k.confidence.toFixed(2)}`})</span>
              </li>
            ))}
          </ul>
        </section>
      )}
      {ex.trace.candidates.length > 0 && (
        <section aria-label="Candidates">
          <h3 className="section-label mb-1">Outputs that share a key</h3>
          <ul className="flex flex-col gap-1.5">
            {ex.trace.candidates.map((c) => {
              const who = ex.candidates[c.output]
              return (
                <li key={c.output}>
                  <span className="font-semibold">{who?.vdcmName ?? c.vdcmId}</span> <span className="num">{who?.name}</span>
                  <div className="text-fg-2">
                    {FATE_TEXT[c.fate] ?? c.fate}
                    {c.fate === 'kept' && c.confidence !== undefined ? `, ${c.status ?? ''} ${c.confidence.toFixed(2)}` : ''}
                    {c.sender ? `; sender ${c.sender.state}${c.sender.address ? ` ${c.sender.address}` : ''}` : ''}
                  </div>
                </li>
              )
            })}
          </ul>
        </section>
      )}
      {ex.links.length > 0 && (
        <section aria-label="Services">
          <h3 className="section-label mb-1">What the service step did</h3>
          <ul className="flex flex-col gap-1.5">
            {ex.links.map((l) => (
              <li key={l.from.entityId}>
                <span className="font-semibold">{l.from.vdcmName}</span>: {l.result === 'joined' ? 'joined this service' : l.result === 'receiver' ? 'receive-only branch' : 'not part of this service'}
                {l.method === 'backup_group' ? ' (backup source: paired through the TS backup of the input)' : ''}
                {l.reason ? <div className="text-fg-2">{l.reason}</div> : null}
              </li>
            ))}
          </ul>
        </section>
      )}
    </div>
  )
}
