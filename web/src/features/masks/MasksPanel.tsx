import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Pencil, Plus, Power, PowerOff, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { deleteMask, maskKeys, masksQuery, patchMask, type Mask } from '@/api/masks'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { ConfirmDialog } from '@/components/ui/ConfirmDialog'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { RelativeTime } from '@/components/ui/RelativeTime'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { useToast } from '@/components/ui/Toast'
import { errorText } from '@/features/admin/adminErrors'
import { cn } from '@/lib/cn'
import { formatCount } from '@/lib/format'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { MaskDialog } from './MaskDialog'
import { SCOPE_LABEL, describeScope, describeSelector } from './maskText'

const STATUS_TONE: Record<Mask['status'], string> = {
  active: 'text-state-ok border-state-ok',
  disabled: 'text-fg-2 border-line',
  expired: 'text-state-warning border-state-warning',
}

/**
 * Alarm masks section of the Admin page: the rules that stop a known alarm from being stored, with how
 * often each is still hit, and the dialog to add one.
 */
export function MasksPanel() {
  const session = useSession()
  const toast = useToast()
  const queryClient = useQueryClient()
  const now = useNow()
  const { preferences } = usePreferences()
  const masks = useQuery(masksQuery())
  const [creating, setCreating] = useState(false)
  const [editing, setEditing] = useState<Mask | null>(null)
  const [deleting, setDeleting] = useState<Mask | null>(null)

  const toggle = useMutation({
    mutationFn: (m: Mask) => patchMask(m.id, { enabled: !m.enabled }, session.csrfToken),
    onSuccess: (res) => {
      void queryClient.invalidateQueries({ queryKey: maskKeys.all })
      void queryClient.invalidateQueries({ queryKey: ['alarms'] })
      toast.success(
        res.mask.enabled
          ? `Mask enabled.${res.closedAlarms > 0 ? ` ${res.closedAlarms} open ${res.closedAlarms === 1 ? 'alarm was' : 'alarms were'} closed.` : ''}`
          : 'Mask disabled. The alarm is stored again from the next poll.',
      )
    },
    onError: (e) => { toast.error(errorText(e, 'change the mask')) },
  })

  if (masks.isPending) return <SkeletonRows rows={4} label="Loading alarm masks" />
  if (masks.isError) return <QueryError what="the alarm masks" error={masks.error} onRetry={() => void masks.refetch()} />

  const items = masks.data.items
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-3">
        <h2 className="text-title font-semibold">Alarm masks</h2>
        <span className="text-fg-2">
          {items.length} {items.length === 1 ? 'mask' : 'masks'}
        </span>
        <Button variant="primary" className="ml-auto" onClick={() => { setCreating(true) }}>
          <Plus className="size-4" aria-hidden="true" /> New mask
        </Button>
      </div>
      <p className="max-w-prose text-fg-2">
        A mask blocks an alarm you know about from being stored: no entry in the alarm list, no effect on service health, no
        notification. Open alarms it covers are closed with the reason “masked”. You can also create one from an alarm
        (“Mask this alarm…”). “Hits” counts the times the alarm was seen and dropped, so a mask that is no longer hit can be removed.
      </p>

      {items.length === 0 ? (
        <EmptyState title="No alarm masks" description="No alarm is being blocked. Create a mask here or from an alarm that you know about." />
      ) : (
        <div className="overflow-x-auto rounded-card border border-line bg-surface">
          <table className="w-full text-left">
            <caption className="sr-only">Alarm masks</caption>
            <thead>
              <tr className="border-b border-line">
                {['Status', 'Alarm', 'Applies to', 'Reason', 'Expires', 'Hits', 'Created', 'Actions'].map((h) => (
                  <th key={h} scope="col" className="section-label px-3 py-2 font-normal uppercase">
                    {h}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {items.map((m) => (
                <tr key={m.id} className="border-b border-line align-top last:border-b-0 hover:bg-raised">
                  <td className="px-3 py-2">
                    <span className={cn('inline-flex rounded-chip border px-1.5 text-data capitalize', STATUS_TONE[m.status])}>{m.status}</span>
                  </td>
                  <th scope="row" className="px-3 py-2 font-medium">
                    {describeSelector(m.selector)}
                  </th>
                  <td className="px-3 py-2">
                    <span className="block text-data text-fg-2">{SCOPE_LABEL[m.scope.kind]}</span>
                    {describeScope(m)}
                    {m.scopeRefs.gone && <span className="block text-data text-state-warning">The source or service no longer exists: this mask matches nothing.</span>}
                  </td>
                  <td className="max-w-xs px-3 py-2 break-words">{m.reason}</td>
                  <td className="px-3 py-2 text-fg-2">
                    {m.expiresAt === null ? 'Never' : <RelativeTime iso={m.expiresAt} now={now} zone={preferences.timeZone} />}
                  </td>
                  <td className="px-3 py-2">
                    <span className="num block">{formatCount(m.hits)}</span>
                    <span className="block text-data text-fg-2">
                      {m.lastHitAt === null ? 'never hit' : <>last <RelativeTime iso={m.lastHitAt} now={now} zone={preferences.timeZone} /></>}
                    </span>
                  </td>
                  <td className="px-3 py-2 text-fg-2">
                    {m.createdBy}
                    <span className="block text-data">
                      <RelativeTime iso={m.createdAt} now={now} zone={preferences.timeZone} />
                    </span>
                  </td>
                  <td className="px-3 py-1">
                    <div className="flex gap-0.5">
                      <Button
                        variant="ghost"
                        className="px-1.5"
                        aria-label={`${m.enabled ? 'Disable' : 'Enable'} mask for ${describeSelector(m.selector)}`}
                        title={m.enabled ? 'Disable' : 'Enable'}
                        disabled={toggle.isPending}
                        onClick={() => { toggle.mutate(m) }}
                      >
                        {m.enabled ? <PowerOff className="size-4" aria-hidden="true" /> : <Power className="size-4" aria-hidden="true" />}
                      </Button>
                      <Button
                        variant="ghost"
                        className="px-1.5"
                        aria-label={`Edit mask for ${describeSelector(m.selector)}`}
                        title="Edit"
                        onClick={() => { setEditing(m) }}
                      >
                        <Pencil className="size-4" aria-hidden="true" />
                      </Button>
                      <Button
                        variant="ghost"
                        className="px-1.5"
                        aria-label={`Delete mask for ${describeSelector(m.selector)}`}
                        title="Delete"
                        onClick={() => { setDeleting(m) }}
                      >
                        <Trash2 className="size-4" aria-hidden="true" />
                      </Button>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <MaskDialog open={creating} onOpenChange={setCreating} />
      {editing !== null && <MaskDialog key={editing.id} open mask={editing} onOpenChange={(open) => { if (!open) setEditing(null) }} />}
      {deleting !== null && <DeleteMaskDialog mask={deleting} onClose={() => { setDeleting(null) }} />}
    </div>
  )
}

function DeleteMaskDialog({ mask, onClose }: { mask: Mask; onClose: () => void }) {
  const session = useSession()
  const toast = useToast()
  const queryClient = useQueryClient()
  return (
    <ConfirmDialog
      open
      onOpenChange={(open) => { if (!open) onClose() }}
      title="Delete this mask?"
      destructive
      confirmLabel="Delete mask"
      description={
        <>
          <p>
            {describeSelector(mask.selector)} on {describeScope(mask).toLowerCase()} will be stored again, as soon as the device reports it.
            The alarms this mask already closed stay closed and keep their explanation.
          </p>
        </>
      }
      onConfirm={async () => {
        try {
          await deleteMask(mask.id, session.csrfToken)
        } catch (e) {
          toast.error(errorText(e, 'delete the mask'))
          throw e
        }
        void queryClient.invalidateQueries({ queryKey: maskKeys.all })
        toast.success('Mask deleted.')
      }}
    />
  )
}
