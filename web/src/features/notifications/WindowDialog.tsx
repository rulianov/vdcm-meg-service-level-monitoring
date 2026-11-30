import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useMemo, useState } from 'react'
import { createWindow, haGroupsQuery, notifyKeys, updateWindow, type Labels, type MaintenanceWindow } from '@/api/notifications'
import { useSession } from '@/api/session'
import { vdcmsQuery } from '@/api/vdcms'
import { CheckboxField, SelectField, TextField } from '@/features/vdcms/fields'
import type { FormErrors } from './channelForm'
import { ChipPicker, DAYS, FieldGroup, TagInput, serverFieldErrors, writeError } from './common'
import { FormDialog } from './FormDialog'
import { mergedLabel } from '@/features/services/mergedLabel'
import { ServicePicker } from './ServicePicker'
import { defaultWindowForm, formFromWindow, validateWindowForm, windowPayload, type WindowForm } from './windowForm'

interface WindowDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  window?: MaintenanceWindow
  labels: Labels
  onSaved: (w: MaintenanceWindow) => void
}

const zones = (() => {
  try {
    return Intl.supportedValuesOf('timeZone')
  } catch {
    return ['UTC']
  }
})()

export function WindowDialog(props: WindowDialogProps) {
  return <Editor {...props} key={props.window?.id ?? 'new'} />
}

function Editor({ open, onOpenChange, window: existing, labels, onSaved }: WindowDialogProps) {
  const session = useSession()
  const queryClient = useQueryClient()
  const vdcms = useQuery(vdcmsQuery())
  const groups = useQuery(haGroupsQuery)
  const [form, setForm] = useState<WindowForm>(() => (existing ? formFromWindow(existing) : defaultWindowForm(new Date())))
  const [serviceNames, setServiceNames] = useState<Record<string, string>>(() =>
    Object.fromEntries(Object.entries(labels).filter(([, l]) => l.kind === 'service').map(([id, l]) => [id, mergedLabel(l.name, l.memberCount)])),
  )
  const [errors, setErrors] = useState<FormErrors>({})
  const [failure, setFailure] = useState<string | null>(null)
  const editing = existing !== undefined
  const patch = (p: Partial<WindowForm>) => {
    setForm((f) => ({ ...f, ...p }))
  }

  const save = useMutation({
    mutationFn: (f: WindowForm) => {
      const body = windowPayload(f)
      return editing ? updateWindow(existing.id, body, session.csrfToken) : createWindow(body, session.csrfToken)
    },
    onSuccess: async (saved) => {
      await queryClient.invalidateQueries({ queryKey: notifyKeys.allWindows })
      onSaved(saved)
      onOpenChange(false)
    },
    onError: (error) => {
      const server = serverFieldErrors(error)
      setErrors({ ...server, ...(Object.keys(server).some((k) => k.startsWith('scope')) ? { scope: 'Check the scope: ' + Object.entries(server).filter(([k]) => k.startsWith('scope')).map(([, v]) => v).join('; ') } : {}) })
      setFailure(writeError(error, editing ? 'save the window' : 'create the window'))
    },
  })

  function submit() {
    const found = validateWindowForm(form)
    setErrors(found)
    setFailure(null)
    if (Object.keys(found).length === 0) save.mutate(form)
  }

  const vdcmOptions = useMemo(() => (vdcms.data?.items ?? []).map((v) => ({ value: v.id, label: v.name })), [vdcms.data])
  const groupOptions = useMemo(() => (groups.data?.items ?? []).map((g) => ({ value: g.id, label: g.name })), [groups.data])

  return (
    <FormDialog
      open={open}
      onOpenChange={onOpenChange}
      title={editing ? 'Edit maintenance window' : 'New maintenance window'}
      description="While a window is active the services it covers show MAINTENANCE, their alarms are still recorded, and nobody is notified."
      submitLabel={editing ? 'Save changes' : 'Create window'}
      pending={save.isPending}
      error={failure}
      onSubmit={submit}
      wide
    >
      <TextField label="Reason" value={form.reason} onChange={(reason) => { patch({ reason }) }} required error={errors.reason} placeholder="Core switch firmware upgrade, change CHG-1234" />

      <FieldGroup title="What it covers">
        <p className="text-fg-2">
          A service is covered when it is listed, carries a tag, or when every device it runs on is covered. A listed service that is shown with a number covers all of those services. Services outside the scope keep alarming.
        </p>
        {errors.scope !== undefined && <p role="alert" className="text-data text-state-alarm">{errors.scope}</p>}
        <ServicePicker
          selected={form.serviceIds}
          names={serviceNames}
          onChange={(serviceIds, names) => {
            setServiceNames(names)
            patch({ serviceIds })
          }}
        />
        <ChipPicker label="Devices" options={vdcmOptions} selected={form.vdcmIds} onChange={(vdcmIds) => { patch({ vdcmIds }) }} loading={vdcms.isPending} />
        <ChipPicker label="HA groups" options={groupOptions} selected={form.haGroupIds} onChange={(haGroupIds) => { patch({ haGroupIds }) }} loading={groups.isPending} emptyText="No HA groups" />
        <TagInput label="Service tags" tags={form.tags} onChange={(tags) => { patch({ tags }) }} placeholder="lab" hint="Press Enter to add a tag." suggestServiceTags />
      </FieldGroup>

      <FieldGroup title="When">
        <SelectField
          label="Time zone"
          value={form.tz}
          options={(zones.includes(form.tz) ? zones : [form.tz, ...zones]).map((z) => ({ value: z, label: z }))}
          onChange={(tz) => { patch({ tz }) }}
          hint="The times below are the wall clock of this zone, and so is a recurring window, also across a daylight-saving change."
        />
        <div className="grid grid-cols-2 gap-3">
          <TextField label="Starts" type="datetime-local" value={form.from} onChange={(from) => { patch({ from }) }} required error={errors.from} />
          <TextField label="Ends" type="datetime-local" value={form.to} onChange={(to) => { patch({ to }) }} required error={errors.to} />
        </div>
        <SelectField<'none' | 'daily' | 'weekly'>
          label="Repeats"
          value={form.repeat}
          options={[
            { value: 'none', label: 'Does not repeat' },
            { value: 'daily', label: 'Every day' },
            { value: 'weekly', label: 'Every week' },
          ]}
          onChange={(repeat) => { patch({ repeat }) }}
        />
        {form.repeat === 'weekly' && (
          <fieldset className="flex flex-wrap gap-x-4 gap-y-1">
            <legend className="font-medium">On</legend>
            {DAYS.map((d) => (
              <CheckboxField
                key={d.n}
                label={d.label}
                checked={form.days.includes(d.n)}
                onChange={(on) => { patch({ days: on ? [...form.days, d.n].sort() : form.days.filter((x) => x !== d.n) }) }}
              />
            ))}
            <p className="basis-full text-data text-fg-2">None ticked repeats on the weekday of the start.</p>
          </fieldset>
        )}
        {form.repeat !== 'none' && (
          <TextField label="Until (optional)" type="date" value={form.until} onChange={(until) => { patch({ until }) }} error={errors.until} hint="No occurrence starts after this date. Empty repeats until the window is deleted." />
        )}
      </FieldGroup>
    </FormDialog>
  )
}
