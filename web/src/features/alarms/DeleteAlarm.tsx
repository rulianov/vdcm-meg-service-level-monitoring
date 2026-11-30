import { Trash2 } from 'lucide-react'
import { useId, useRef, useState } from 'react'
import { useDeleteAlarm, type AlarmItem, type Reraise } from '@/api/alarms'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { ConfirmDialog } from '@/components/ui/ConfirmDialog'
import { useToast } from '@/components/ui/Toast'
import { hasRole } from '@/domain/roles'
import { actionError } from '@/features/incidents/actions'
import { alarmName } from './parts'

/** States in which the condition is still raised: the choice of what happens when it holds at the next poll matters. */
const RAISED_STATES = ['open', 'soaking', 'flapping']

const stateText = (state: string) => state.charAt(0).toUpperCase() + state.slice(1)

/**
 * "Delete alarm" for the alarm drawer (engineers and above): removes one alarm in any state. Deliberately a quiet,
 * separate control away from Acknowledge, with a confirmation that says what is lost. No reason is asked for.
 * `onDeleted` runs after the delete succeeded (or the alarm was already gone), to close the drawer.
 */
export function DeleteAlarm({ alarm, onDeleted }: { alarm: AlarmItem; onDeleted: () => void }) {
  const session = useSession()
  const toast = useToast()
  const del = useDeleteAlarm()
  const [open, setOpen] = useState(false)
  const [hold, setHold] = useState(true)
  const trigger = useRef<HTMLButtonElement>(null)
  const checkboxId = useId()
  const helperId = useId()
  if (!hasRole(session.role, 'engineer')) return null
  const raised = RAISED_STATES.includes(alarm.state)
  const error = actionError(del.error)

  return (
    <section aria-labelledby="alarm-delete" className="flex flex-col items-start gap-1.5 border-t border-line pt-3">
      <h3 id="alarm-delete" className="section-label">
        Remove this alarm
      </h3>
      <Button
        ref={trigger}
        variant="ghost"
        className="text-state-alarm hover:text-state-alarm"
        onClick={() => {
          del.reset()
          setHold(true)
          setOpen(true)
        }}
      >
        <Trash2 className="size-4" aria-hidden="true" /> Delete alarm
      </Button>
      <ConfirmDialog
        open={open}
        onOpenChange={(next) => {
          setOpen(next)
          // The alert dialog has no Radix trigger to return focus to, so put it back on the button that opened it.
          if (!next) window.setTimeout(() => trigger.current?.focus(), 0)
        }}
        title="Delete this alarm?"
        destructive
        confirmLabel="Delete alarm"
        description={
          <div className="flex flex-col gap-3">
            <dl className="grid grid-cols-[max-content_1fr] gap-x-3 gap-y-0.5 text-fg">
              <dt className="text-fg-2">Alarm</dt>
              <dd className="font-medium break-words">{alarmName(alarm.name)}</dd>
              <dt className="text-fg-2">Device</dt>
              <dd className="break-words">{alarm.subject.vdcmName}</dd>
              <dt className="text-fg-2">State</dt>
              <dd>{stateText(alarm.state)}</dd>
            </dl>
            <p>This removes the alarm with its history, comments and acknowledgement. It cannot be undone.</p>
            {raised && (
              <div className="flex items-start gap-2">
                <input
                  id={checkboxId}
                  type="checkbox"
                  checked={hold}
                  aria-describedby={helperId}
                  onChange={(e) => {
                    setHold(e.target.checked)
                  }}
                  className="mt-1 size-4 accent-accent"
                />
                <div>
                  <label htmlFor={checkboxId} className="font-medium text-fg">
                    Keep it away until the device stops reporting it
                  </label>
                  <p id={helperId} className="text-data text-fg-2">
                    Unchecked: if the condition still holds, the alarm comes back at the next poll as a new alarm and notifications fire again.
                  </p>
                </div>
              </div>
            )}
            {error !== undefined && (
              <p role="alert" className="rounded-chip border border-state-alarm px-2 py-1.5 text-state-alarm">
                {error}
              </p>
            )}
          </div>
        }
        onConfirm={async () => {
          const reraise: Reraise | undefined = raised ? (hold ? 'hold' : 'allow') : undefined
          const result = await del.mutateAsync({ id: alarm.id, reraise })
          toast.success(result.held ? 'Alarm deleted and held until the device clears it' : 'Alarm deleted')
          onDeleted()
        }}
      />
    </section>
  )
}
