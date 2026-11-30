import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useMemo, useState } from 'react'
import { createSilence, notifyKeys, patchSilence, type Labels, type Silence, type SilenceIn, type SilenceMatcher } from '@/api/notifications'
import { useSession } from '@/api/session'
import { vdcmsQuery } from '@/api/vdcms'
import { CheckboxField, SelectField, TextField } from '@/features/vdcms/fields'
import type { FormErrors } from './channelForm'
import { serverFieldErrors, writeError } from './common'
import { FormDialog } from './FormDialog'
import { mergedLabel } from '@/features/services/mergedLabel'
import { ServicePicker } from './ServicePicker'

/** What a silence is prefilled with, for example from the alarm it was opened on. */
export interface SilencePreset {
  alarmId?: string
  alarmName?: string
  vdcmId?: string
  serviceId?: string
  serviceName?: string
}

export const SILENCE_DURATIONS = [
  { value: '1800', label: '30 minutes' },
  { value: '3600', label: '1 hour' },
  { value: '14400', label: '4 hours' },
  { value: '28800', label: '8 hours' },
  { value: '86400', label: '24 hours' },
  { value: '259200', label: '3 days' },
  { value: '604800', label: '7 days' },
] as const

/** In edit mode the end is kept unless one of the durations is chosen, counted from now. */
export const KEEP_END = 'keep'

interface SilenceForm {
  alarmName: string
  onlyThisAlarm: boolean
  vdcmId: string
  serviceId: string
  duration: string
  reason: string
}

export function validateSilenceForm(f: SilenceForm, preset: SilencePreset | undefined): FormErrors {
  const e: FormErrors = {}
  const any = f.alarmName.trim() !== '' || f.vdcmId !== '' || f.serviceId !== '' || (f.onlyThisAlarm && preset?.alarmId !== undefined)
  if (!any) e.matcher = 'Say what to silence: an alarm name, a device, a service, or this alarm'
  if (f.alarmName.length > 200) e.alarmName = 'At most 200 characters'
  if (f.reason.trim() === '' || f.reason.trim().length > 500) e.reason = 'Say why, in at most 500 characters'
  return e
}

export function silencePayload(f: SilenceForm, preset: SilencePreset | undefined): SilenceIn {
  const matcher: SilenceMatcher = {}
  if (f.alarmName.trim() !== '') matcher.alarmName = f.alarmName.trim()
  if (f.vdcmId !== '') matcher.vdcmId = f.vdcmId
  if (f.serviceId !== '') matcher.serviceId = f.serviceId
  if (f.onlyThisAlarm && preset?.alarmId !== undefined) matcher.alarmId = preset.alarmId
  return { matcher, durationSeconds: Number(f.duration), reason: f.reason.trim() }
}

interface SilenceDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  preset?: SilencePreset
  onSaved?: (s: Silence) => void
  /** Edit this silence instead of creating one. */
  silence?: Silence
  /** Names for the IDs in the silence being edited. */
  labels?: Labels
}

/** The sentence that keeps a silence apart from an alarm mask. */
export function SilenceHelp() {
  return (
    <p className="text-fg-2">
      A silence only stops <em>notifications</em> for the alarms it matches, for a while. The alarms are still recorded, still count towards health and still show in the lists. To stop an
      alarm from being stored at all, use an alarm mask under Admin.
    </p>
  )
}

export function SilenceDialog({ open, onOpenChange, preset, onSaved, silence, labels }: SilenceDialogProps) {
  return open ? <Editor open onOpenChange={onOpenChange} preset={preset} onSaved={onSaved} silence={silence} labels={labels} /> : null
}

function Editor({ open, onOpenChange, preset, onSaved, silence, labels }: SilenceDialogProps) {
  const session = useSession()
  const queryClient = useQueryClient()
  const vdcms = useQuery(vdcmsQuery())
  const m = silence?.matcher
  const [form, setForm] = useState<SilenceForm>({
    alarmName: m?.alarmName ?? preset?.alarmName ?? '',
    onlyThisAlarm: false,
    vdcmId: m?.vdcmId ?? preset?.vdcmId ?? '',
    serviceId: m?.serviceId ?? preset?.serviceId ?? '',
    duration: silence ? KEEP_END : '3600',
    reason: silence?.reason ?? '',
  })
  const [serviceNames, setServiceNames] = useState<Record<string, string>>(
    m?.serviceId !== undefined
      ? { [m.serviceId]: labels?.[m.serviceId] ? mergedLabel(labels[m.serviceId]?.name ?? '', labels[m.serviceId]?.memberCount) : 'current service' }
      : preset?.serviceId !== undefined && preset.serviceName !== undefined
        ? { [preset.serviceId]: preset.serviceName }
        : {},
  )
  const [errors, setErrors] = useState<FormErrors>({})
  const [failure, setFailure] = useState<string | null>(null)
  const patch = (p: Partial<SilenceForm>) => {
    setForm((f) => ({ ...f, ...p }))
  }

  const save = useMutation({
    mutationFn: (f: SilenceForm) => {
      if (silence === undefined) return createSilence(silencePayload(f, preset), session.csrfToken)
      const { matcher, reason } = silencePayload(f, undefined)
      // The one alarm a silence was made for cannot be changed here, but it is not dropped by an edit.
      if (silence.matcher.alarmId !== undefined) matcher.alarmId = silence.matcher.alarmId
      if (silence.matcher.entityId !== undefined) matcher.entityId = silence.matcher.entityId
      return patchSilence(
        silence.id,
        { matcher, reason, ...(f.duration !== KEEP_END && { to: new Date(Date.now() + Number(f.duration) * 1000).toISOString() }) },
        session.csrfToken,
      )
    },
    onSuccess: async (saved) => {
      await queryClient.invalidateQueries({ queryKey: notifyKeys.allSilences })
      onSaved?.(saved)
      onOpenChange(false)
    },
    onError: (error) => {
      setErrors(Object.fromEntries(Object.entries(serverFieldErrors(error)).map(([k, v]) => [k.replace(/^matcher\./, ''), v])))
      setFailure(writeError(error, silence ? 'update the silence' : 'create the silence'))
    },
  })

  function submit() {
    const found = validateSilenceForm(form, preset)
    setErrors(found)
    setFailure(null)
    if (Object.keys(found).length === 0) save.mutate(form)
  }

  const vdcmOptions = useMemo(() => [{ value: '', label: 'Any device' }, ...(vdcms.data?.items ?? []).map((v) => ({ value: v.id, label: v.name }))], [vdcms.data])

  return (
    <FormDialog
      open={open}
      onOpenChange={onOpenChange}
      title={silence ? 'Edit silence' : 'Silence notifications'}
      description={<SilenceHelp />}
      submitLabel={silence ? 'Save changes' : 'Silence'}
      pending={save.isPending}
      error={failure}
      onSubmit={submit}
    >
      {errors.matcher !== undefined && <p role="alert" className="text-state-alarm">{errors.matcher}</p>}
      <TextField
        label="Alarm name"
        value={form.alarmName}
        onChange={(alarmName) => { patch({ alarmName }) }}
        error={errors.alarmName}
        hint="Exact name, or with * as a wildcard: “SRT*”. Not case-sensitive."
      />
      {preset?.alarmId !== undefined && (
        <CheckboxField label="Only this alarm" checked={form.onlyThisAlarm} onChange={(onlyThisAlarm) => { patch({ onlyThisAlarm }) }} hint="Not the next alarm of the same name." />
      )}
      <SelectField label="Device" value={form.vdcmId} options={vdcmOptions} onChange={(vdcmId) => { patch({ vdcmId }) }} error={errors.vdcmId} />
      <ServicePicker
        selected={form.serviceId === '' ? [] : [form.serviceId]}
        names={serviceNames}
        onChange={(ids, names) => {
          setServiceNames(names)
          patch({ serviceId: ids[ids.length - 1] ?? '' })
        }}
        error={errors.serviceId}
      />
      <p className="text-data text-fg-2">Everything you fill in must match: a name on a device silences only that name on that device.</p>
      {silence?.matcher.alarmId !== undefined && <p className="text-data text-fg-2">This silence was made for one alarm. That stays as it is.</p>}
      <SelectField
        label={silence ? 'Ends' : 'For'}
        value={form.duration}
        options={silence ? [{ value: KEEP_END, label: 'Keep the current end' }, ...SILENCE_DURATIONS.map((d) => ({ value: d.value, label: `${d.label} from now` }))] : SILENCE_DURATIONS}
        onChange={(duration) => { patch({ duration }) }}
        hint="The silence ends by itself. You can end it earlier."
      />
      <TextField label="Reason" value={form.reason} onChange={(reason) => { patch({ reason }) }} required error={errors.reason} placeholder="Known issue, vendor ticket 4711" />
    </FormDialog>
  )
}
