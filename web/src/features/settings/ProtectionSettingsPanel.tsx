import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import {
  PROTECTION_MODES,
  protectionSettingQuery,
  saveProtectionSetting,
  settingsKeys,
  type ProtectionMode,
  type ProtectionSettingResponse,
} from '@/api/settings'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { QueryError } from '@/components/ui/QueryError'
import { RelativeTime } from '@/components/ui/RelativeTime'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { useToast } from '@/components/ui/Toast'
import { errorText } from '@/features/admin/adminErrors'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'

const MODE_TEXT: Record<ProtectionMode, { label: string; help: string; example: string }> = {
  failover: {
    label: 'Only when the backup actually carries the service',
    help: 'A service is PROTECTED (a warning) when the path that carries it is on a backup: the main leg is not carrying and the backup leg is, or the carrying device uses its backup input. A backup device that is powered and receiving next to a working main device is a hot standby and is ignored, including which input it uses.',
    example:
      'Example: MUX 01 (main) carries the service while MUX 02 (backup) is a hot standby on its backup input: not protected. If MUX 01 takes its backup input, or stops and MUX 02 carries, the service is protected.',
  },
  any_backup: {
    label: 'Whenever any backup leg or backup input is active',
    help: 'The strict rule: a service is PROTECTED as soon as any active device is on a backup leg or on a backup input, even when the main leg carries the service.',
    example: 'Example: MUX 01 carries on its main input, and the hot standby MUX 02 is on its backup input: protected.',
  },
  off: {
    label: 'Never from the path',
    help: 'Services are never marked PROTECTED because of which leg or input is active, and no "running on backup" alarm is raised. Lost redundancy (a standby that is not healthy) is still reported, and the redundancy actions still work.',
    example: 'Example: MUX 01 stops and MUX 02 carries the service: the service stays OK unless an alarm says otherwise.',
  },
}

/**
 * Admin: the rule that decides when a service counts as running on its backup. It sets the PROTECTED
 * badge and the warning that goes with it, the notes on the service and the info alarm
 * `running_on_backup`; the engine applies a change within about half a minute.
 */
export function ProtectionSettingsPanel() {
  const query = useQuery(protectionSettingQuery())
  if (query.isPending) return <SkeletonRows rows={4} label="Loading the setting" />
  if (query.isError) return <QueryError what="the setting" error={query.error} onRetry={() => void query.refetch()} />
  return <Form current={query.data} />
}

function Form({ current }: { current: ProtectionSettingResponse }) {
  const session = useSession()
  const toast = useToast()
  const queryClient = useQueryClient()
  const { preferences } = usePreferences()
  const now = useNow()
  const [draft, setDraft] = useState<ProtectionMode>(current.mode)
  const changed = draft !== current.mode
  const save = useMutation({
    mutationFn: () => saveProtectionSetting({ mode: draft }, session.csrfToken),
    onSuccess: (res) => {
      queryClient.setQueryData(settingsKeys.protection, res)
      void queryClient.invalidateQueries({ queryKey: ['services'] })
      void queryClient.invalidateQueries({ queryKey: ['overview'] })
      toast.success('Saved. Services follow the new rule within about half a minute.')
    },
    onError: (e) => { toast.error(errorText(e, 'save the setting')) },
  })

  return (
    <form
      className="flex max-w-prose flex-col gap-6"
      onSubmit={(e) => {
        e.preventDefault()
        if (changed && !save.isPending) save.mutate()
      }}
    >
      <p className="text-fg-2">
        A redundant pair often keeps its backup device powered and receiving at all times (a hot standby), with its inputs
        opposite to the main device on purpose. This rule says when such a service counts as running on its backup, which
        makes it a PROTECTED warning even though no alarm is open.
      </p>

      <fieldset className="flex flex-col gap-3">
        <legend className="section-label mb-1 uppercase">A service is PROTECTED</legend>
        {PROTECTION_MODES.map((m) => (
          <label key={m} className="flex items-start gap-2">
            <input
              type="radio"
              name="protection-mode"
              className="mt-1"
              checked={draft === m}
              onChange={() => { setDraft(m) }}
            />
            <span>
              <span className="font-medium">{MODE_TEXT[m].label}</span>
              {m === current.defaults.mode && <span className="text-fg-2"> (default)</span>}
              <span className="block text-fg-2">{MODE_TEXT[m].help}</span>
              <span className="block text-fg-2">{MODE_TEXT[m].example}</span>
            </span>
          </label>
        ))}
      </fieldset>

      <div className="flex flex-wrap items-center gap-3">
        <Button type="submit" variant="primary" disabled={!changed || save.isPending}>
          {save.isPending ? 'Saving…' : 'Save'}
        </Button>
        <Button disabled={!changed} onClick={() => { setDraft(current.mode) }}>
          Discard changes
        </Button>
        {current.custom && current.updatedAt && (
          <span className="text-fg-2">
            Changed <RelativeTime iso={current.updatedAt} now={now} zone={preferences.timeZone} />
            {current.updatedBy ? ` by ${current.updatedBy}` : ''}
          </span>
        )}
      </div>
    </form>
  )
}
