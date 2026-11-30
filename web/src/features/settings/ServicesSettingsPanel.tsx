import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import {
  GROUP_BY,
  NAME_FROM,
  saveServicesSetting,
  servicesSettingQuery,
  settingsKeys,
  type GroupByMode,
  type NameFromMode,
  type ServicesSetting,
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

const GROUP_BY_TEXT: Record<GroupByMode, { label: string; help: string }> = {
  channel_id: {
    label: 'Channel ID first, then the service name',
    help: 'Services with the same Channel ID are one channel. A service without a Channel ID is grouped with services of the same name.',
  },
  channel_id_only: {
    label: 'Channel ID only',
    help: 'Only services that have a Channel ID are grouped. The others stay on their own row.',
  },
  name: { label: 'Service name', help: 'Services of the same name are one channel, whatever their Channel ID.' },
  none: { label: 'Do not group', help: 'Every service has its own row.' },
}

const NAME_FROM_TEXT: Record<NameFromMode, { label: string; help: string }> = {
  service: { label: 'The service name', help: 'A group carries the name of its worst service.' },
  channel_id: {
    label: 'The Channel ID',
    help: 'A group is called by its Channel ID when it has one, otherwise by the service name.',
  },
}

/**
 * Admin: how the Services list groups services into channels and what it calls a group. The same
 * channel on separate gateways or outputs is shown once, with its instances inside.
 */
export function ServicesSettingsPanel() {
  const query = useQuery(servicesSettingQuery())
  if (query.isPending) return <SkeletonRows rows={4} label="Loading the setting" />
  if (query.isError) return <QueryError what="the setting" error={query.error} onRetry={() => void query.refetch()} />
  return <Form current={query.data} />
}

function Form({ current }: { current: ServicesSetting & { defaults: ServicesSetting; custom: boolean; updatedAt: string | null; updatedBy?: string } }) {
  const session = useSession()
  const toast = useToast()
  const queryClient = useQueryClient()
  const { preferences } = usePreferences()
  const now = useNow()
  const [draft, setDraft] = useState<ServicesSetting>({ groupBy: current.groupBy, nameFrom: current.nameFrom })
  const changed = draft.groupBy !== current.groupBy || draft.nameFrom !== current.nameFrom
  const save = useMutation({
    mutationFn: () => saveServicesSetting(draft, session.csrfToken),
    onSuccess: (res) => {
      queryClient.setQueryData(settingsKeys.services, res)
      void queryClient.invalidateQueries({ queryKey: ['services'] })
      toast.success('Saved. The Services list uses it now.')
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
        The same channel is often carried on several paths: on separate gateways, or on a main and a backup chain that are not
        in an HA group. The Services list shows such a channel as one row that opens into its instances. Correlating a service
        across devices already tries the Channel ID before any address; this setting is only about how the list groups and
        names them.
      </p>

      <fieldset className="flex flex-col gap-2">
        <legend className="section-label mb-1 uppercase">Group services by</legend>
        {GROUP_BY.map((m) => (
          <label key={m} className="flex items-start gap-2">
            <input
              type="radio"
              name="groupBy"
              className="mt-1"
              checked={draft.groupBy === m}
              onChange={() => { setDraft({ ...draft, groupBy: m }) }}
            />
            <span>
              <span className="font-medium">{GROUP_BY_TEXT[m].label}</span>
              {m === current.defaults.groupBy && <span className="text-fg-2"> (default)</span>}
              <span className="block text-fg-2">{GROUP_BY_TEXT[m].help}</span>
            </span>
          </label>
        ))}
      </fieldset>

      <fieldset className="flex flex-col gap-2" disabled={draft.groupBy === 'none'}>
        <legend className="section-label mb-1 uppercase">A group is called by</legend>
        {NAME_FROM.map((m) => (
          <label key={m} className="flex items-start gap-2">
            <input
              type="radio"
              name="nameFrom"
              className="mt-1"
              checked={draft.nameFrom === m}
              onChange={() => { setDraft({ ...draft, nameFrom: m }) }}
            />
            <span>
              <span className="font-medium">{NAME_FROM_TEXT[m].label}</span>
              {m === current.defaults.nameFrom && <span className="text-fg-2"> (default)</span>}
              <span className="block text-fg-2">{NAME_FROM_TEXT[m].help}</span>
            </span>
          </label>
        ))}
      </fieldset>

      <div className="flex flex-wrap items-center gap-3">
        <Button type="submit" variant="primary" disabled={!changed || save.isPending}>
          {save.isPending ? 'Saving…' : 'Save'}
        </Button>
        <Button
          disabled={!changed}
          onClick={() => { setDraft({ groupBy: current.groupBy, nameFrom: current.nameFrom }) }}
        >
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
