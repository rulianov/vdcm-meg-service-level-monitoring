import { BellOff } from 'lucide-react'
import { useState } from 'react'
import type { AlarmItem } from '@/api/alarms'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { useToast } from '@/components/ui/Toast'
import { hasRole } from '@/domain/roles'
import { SilenceDialog } from './SilenceDialog'

/**
 * "Silence…" for the alarm drawer (operators and above, UI_DESIGN §4.4): mutes the notifications of this alarm on this
 * vDCM for a while. Unlike "Mask this alarm" it does not stop the alarm from being stored.
 */
export function SilenceThisAlarm({ alarm }: { alarm: AlarmItem }) {
  const session = useSession()
  const toast = useToast()
  const [open, setOpen] = useState(false)
  if (!hasRole(session.role, 'operator') || alarm.state === 'cleared') return null
  return (
    <>
      <Button
        onClick={() => {
          setOpen(true)
        }}
      >
        <BellOff className="size-4" aria-hidden="true" /> Silence…
      </Button>
      <SilenceDialog
        open={open}
        onOpenChange={setOpen}
        preset={{ alarmId: alarm.id, alarmName: alarm.name, vdcmId: alarm.subject.vdcmId }}
        onSaved={() => {
          toast.success('Notifications for this alarm are silenced. All silences: Notifications → Maintenance and silences.')
        }}
      />
    </>
  )
}
