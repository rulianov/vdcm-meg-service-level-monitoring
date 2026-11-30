import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useSession } from '@/api/session'
import { saveThumbnailSettings, thumbKeys, thumbnailSettingsQuery, type ThumbSettings, type ThumbSettingsResponse } from '@/api/thumbnails'
import { Button } from '@/components/ui/Button'
import { QueryError } from '@/components/ui/QueryError'
import { RelativeTime } from '@/components/ui/RelativeTime'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { useToast } from '@/components/ui/Toast'
import { errorText } from '@/features/admin/adminErrors'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'

/** Admin: the kill switch and the load limits of the live thumbnails. */
export function ThumbnailsSettingsPanel() {
  const query = useQuery(thumbnailSettingsQuery())
  if (query.isPending) return <SkeletonRows rows={4} label="Loading the setting" />
  if (query.isError) return <QueryError what="the setting" error={query.error} onRetry={() => void query.refetch()} />
  return <Form current={query.data} />
}

const ENABLED_LABEL = 'Live thumbnails are on'
const REFRESH_MIN = 2
const REFRESH_MAX = 300
const PER_DEVICE_MAX = 8

function Form({ current }: { current: ThumbSettingsResponse }) {
  const session = useSession()
  const toast = useToast()
  const queryClient = useQueryClient()
  const { preferences } = usePreferences()
  const now = useNow()
  const [enabled, setEnabled] = useState(current.enabled)
  const [refresh, setRefresh] = useState(String(current.refreshSeconds))
  const [perDevice, setPerDevice] = useState(String(current.maxPerDevice))

  const refreshN = Number(refresh)
  const perDeviceN = Number(perDevice)
  const refreshOk = Number.isInteger(refreshN) && refreshN >= REFRESH_MIN && refreshN <= REFRESH_MAX
  const perDeviceOk = Number.isInteger(perDeviceN) && perDeviceN >= 1 && perDeviceN <= PER_DEVICE_MAX
  const draft: ThumbSettings = { enabled, refreshSeconds: refreshN, maxPerDevice: perDeviceN }
  const changed = enabled !== current.enabled || refreshN !== current.refreshSeconds || perDeviceN !== current.maxPerDevice

  const save = useMutation({
    mutationFn: () => saveThumbnailSettings(draft, session.csrfToken),
    onSuccess: (res) => {
      queryClient.setQueryData(thumbKeys.settings, res)
      void queryClient.invalidateQueries({ queryKey: ['services', 'thumbnails'] })
      toast.success('Saved. Pages pick it up within seconds.')
    },
    onError: (e) => { toast.error(errorText(e, 'save the setting')) },
  })

  return (
    <form
      className="flex max-w-prose flex-col gap-6"
      onSubmit={(e) => {
        e.preventDefault()
        if (changed && refreshOk && perDeviceOk && !save.isPending) save.mutate()
      }}
    >
      <p className="text-fg-2">
        The Thumbnails tab of a service shows pictures that the devices capture when they are asked. A device can capture only a few at a
        time, so the monitor shares one capture between all viewers and limits what each device is asked. Switch thumbnails off to
        stop every request to the devices at once.
      </p>

      <div className="flex flex-col gap-1">
        <label className="flex items-center gap-2">
          <input
            type="checkbox"
            checked={enabled}
            aria-describedby="thumb-enabled-help"
            onChange={(e) => { setEnabled(e.target.checked) }}
          />
          <span className="font-medium">{ENABLED_LABEL}</span>
        </label>
        <span id="thumb-enabled-help" className="pl-6 text-fg-2">Off, no device is asked for a picture and the tab says so.</span>
      </div>

      <div className="flex flex-col gap-1">
        <label htmlFor="thumb-refresh" className="font-medium">
          Refresh every (seconds)
        </label>
        <input
          id="thumb-refresh"
          type="number"
          inputMode="numeric"
          min={REFRESH_MIN}
          max={REFRESH_MAX}
          value={refresh}
          disabled={!enabled}
          aria-invalid={!refreshOk}
          aria-describedby="thumb-refresh-help"
          onChange={(e) => { setRefresh(e.target.value) }}
          className="h-8 w-28 rounded-chip border border-line bg-canvas px-2 text-fg disabled:opacity-50"
        />
        <span id="thumb-refresh-help" className={refreshOk ? 'text-fg-2' : 'text-state-alarm'}>
          How long a picture is shared by all viewers, and how often an open page asks for a new one. {REFRESH_MIN} to {REFRESH_MAX}; default {current.defaults.refreshSeconds}.
        </span>
      </div>

      <div className="flex flex-col gap-1">
        <label htmlFor="thumb-device" className="font-medium">
          Captures at the same time per device
        </label>
        <input
          id="thumb-device"
          type="number"
          inputMode="numeric"
          min={1}
          max={PER_DEVICE_MAX}
          value={perDevice}
          disabled={!enabled}
          aria-invalid={!perDeviceOk}
          aria-describedby="thumb-device-help"
          onChange={(e) => { setPerDevice(e.target.value) }}
          className="h-8 w-28 rounded-chip border border-line bg-canvas px-2 text-fg disabled:opacity-50"
        />
        <span id="thumb-device-help" className={perDeviceOk ? 'text-fg-2' : 'text-state-alarm'}>
          A device allows ten parallel real-time captures; keep room for its other users. 1 to {PER_DEVICE_MAX}; default {current.defaults.maxPerDevice}.
        </span>
      </div>

      <div className="flex flex-wrap items-center gap-3">
        <Button type="submit" variant="primary" disabled={!changed || !refreshOk || !perDeviceOk || save.isPending}>
          {save.isPending ? 'Saving…' : 'Save'}
        </Button>
        <Button
          disabled={!changed}
          onClick={() => {
            setEnabled(current.enabled)
            setRefresh(String(current.refreshSeconds))
            setPerDevice(String(current.maxPerDevice))
          }}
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
