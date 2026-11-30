import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useMemo, useState } from 'react'
import { createRule, haGroupsQuery, notifyKeys, SEVERITIES, updateRule, type Channel, type NotificationRule, type NotifySeverity } from '@/api/notifications'
import { useSession } from '@/api/session'
import { vdcmsQuery } from '@/api/vdcms'
import { CheckboxField, SelectField, TextField } from '@/features/vdcms/fields'
import type { FormErrors } from './channelForm'
import { ChipPicker, DAYS, FieldGroup, TagInput, serverFieldErrors, writeError } from './common'
import { FormDialog } from './FormDialog'
import { CATEGORY_OPTIONS, emptyRuleForm, formFromRule, rulePayload, validateRuleForm, type RuleForm } from './ruleForm'

interface RuleDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  rule?: NotificationRule
  channels: readonly Channel[]
  onSaved: (rule: NotificationRule) => void
}

/** The form's name for a field the server reports. */
const SERVER_KEYS: Record<string, string> = {
  'match.alarmNamePattern': 'pattern',
  'match.schedule.tz': 'tz',
  'match.schedule.from': 'from',
  'match.schedule.to': 'to',
  groupWaitSeconds: 'groupWait',
  repeatSeconds: 'repeatMinutes',
}
const ruleFieldKey = (key: string): string => SERVER_KEYS[key] ?? key.replace(/^match\./, '')

const zones = (() => {
  try {
    return Intl.supportedValuesOf('timeZone')
  } catch {
    return ['UTC']
  }
})()

export function RuleDialog(props: RuleDialogProps) {
  return <Editor {...props} key={props.rule?.id ?? 'new'} />
}

function Editor({ open, onOpenChange, rule, channels, onSaved }: RuleDialogProps) {
  const session = useSession()
  const queryClient = useQueryClient()
  const vdcms = useQuery(vdcmsQuery())
  const groups = useQuery(haGroupsQuery)
  const [form, setForm] = useState<RuleForm>(() => (rule ? formFromRule(rule) : emptyRuleForm()))
  const [errors, setErrors] = useState<FormErrors>({})
  const [failure, setFailure] = useState<string | null>(null)
  const editing = rule !== undefined
  const patch = (p: Partial<RuleForm>) => {
    setForm((f) => ({ ...f, ...p }))
  }

  const save = useMutation({
    mutationFn: (f: RuleForm) => {
      const body = rulePayload(f)
      return editing ? updateRule(rule.id, body, session.csrfToken) : createRule(body, session.csrfToken)
    },
    onSuccess: async (saved) => {
      await queryClient.invalidateQueries({ queryKey: notifyKeys.rules })
      onSaved(saved)
      onOpenChange(false)
    },
    onError: (error) => {
      setErrors(Object.fromEntries(Object.entries(serverFieldErrors(error)).map(([k, v]) => [ruleFieldKey(k), v])))
      setFailure(writeError(error, editing ? 'save the rule' : 'create the rule'))
    },
  })

  function submit() {
    const found = validateRuleForm(form, channels)
    setErrors(found)
    setFailure(null)
    if (Object.keys(found).length === 0) save.mutate(form)
  }

  const vdcmOptions = useMemo(() => (vdcms.data?.items ?? []).map((v) => ({ value: v.id, label: v.name })), [vdcms.data])
  const groupOptions = useMemo(() => (groups.data?.items ?? []).map((g) => ({ value: g.id, label: g.name })), [groups.data])
  const channelOptions = channels.map((c) => ({ value: c.id, label: `${c.name}${c.enabled ? '' : ' (disabled)'}` }))

  return (
    <FormDialog
      open={open}
      onOpenChange={onOpenChange}
      title={editing ? `Edit rule “${rule.name}”` : 'New rule'}
      description="Rules are checked in order for every alarm. A rule notifies when every condition you set holds."
      submitLabel={editing ? 'Save changes' : 'Create rule'}
      pending={save.isPending}
      error={failure}
      onSubmit={submit}
      wide
    >
      <TextField label="Name" value={form.name} onChange={(name) => { patch({ name }) }} required error={errors.name} placeholder="Critical to the NOC" />

      <FieldGroup title="When">
        <fieldset className="flex flex-col gap-1">
          <legend className="font-medium">Notify when an alarm</legend>
          <CheckboxField label="Opens" checked={form.onOpen} onChange={(onOpen) => { patch({ onOpen }) }} hint="After its raise soak: a blip that clears first is never announced." />
          <CheckboxField label="Starts flapping" checked={form.onFlapping} onChange={(onFlapping) => { patch({ onFlapping }) }} hint="One message per flapping alarm, not one per toggle." />
          <CheckboxField label="Also notify when it resolves" checked={form.notifyOnResolve} onChange={(notifyOnResolve) => { patch({ notifyOnResolve }) }} hint="Only for alarms this rule announced." />
          {errors.events !== undefined && <p className="text-data text-state-alarm">{errors.events}</p>}
        </fieldset>
        <SelectField<'' | NotifySeverity>
          label="Severity at least"
          value={form.minSeverity}
          options={[{ value: '', label: 'Any severity' }, ...SEVERITIES.map((s) => ({ value: s, label: s }))]}
          onChange={(minSeverity) => { patch({ minSeverity }) }}
          error={errors.minSeverity}
        />
        <ChipPicker label="Category" options={CATEGORY_OPTIONS} selected={form.categories} onChange={(categories) => { patch({ categories }) }} error={errors.categories} hint="Empty means any category. P1, P2 and P3 are the ETR 290 priorities." />
        <TagInput label="Service tags" tags={form.serviceTags} onChange={(serviceTags) => { patch({ serviceTags }) }} error={errors.serviceTags} hint="An alarm matches when a service it affects carries one of these tags." placeholder="premium" suggestServiceTags />
        <ChipPicker label="Devices" options={vdcmOptions} selected={form.vdcmIds} onChange={(vdcmIds) => { patch({ vdcmIds }) }} loading={vdcms.isPending} error={errors.vdcmIds} hint="Empty means any device." />
        <ChipPicker label="HA groups" options={groupOptions} selected={form.haGroupIds} onChange={(haGroupIds) => { patch({ haGroupIds }) }} loading={groups.isPending} error={errors.haGroupIds} emptyText="No HA groups" />
        <TextField label="Alarm name matches" value={form.pattern} onChange={(pattern) => { patch({ pattern }) }} mono error={errors.pattern} placeholder="^SRT .* lost$" hint="A regular expression, not case-sensitive. Empty means any alarm." />
      </FieldGroup>

      <FieldGroup title="Time of day">
        <CheckboxField label="Only during these hours" checked={form.scheduleOn} onChange={(scheduleOn) => { patch({ scheduleOn }) }} hint="Outside them the rule does not match, and a later rule may." />
        {form.scheduleOn && (
          <>
            <SelectField
              label="Time zone"
              value={form.tz}
              options={(zones.includes(form.tz) ? zones : [form.tz, ...zones]).map((z) => ({ value: z, label: z }))}
              onChange={(tz) => { patch({ tz }) }}
              error={errors.tz}
            />
            <fieldset className="flex flex-wrap gap-x-4 gap-y-1">
              <legend className="font-medium">Days</legend>
              {DAYS.map((d) => (
                <CheckboxField
                  key={d.n}
                  label={d.label}
                  checked={form.days.includes(d.n)}
                  onChange={(on) => { patch({ days: on ? [...form.days, d.n].sort() : form.days.filter((x) => x !== d.n) }) }}
                />
              ))}
              <p className="basis-full text-data text-fg-2">None ticked means every day. A window past midnight belongs to the day it starts.</p>
            </fieldset>
            <div className="grid grid-cols-2 gap-3">
              <TextField label="From" value={form.from} onChange={(from) => { patch({ from }) }} mono error={errors.from} placeholder="08:00" />
              <TextField label="To" value={form.to} onChange={(to) => { patch({ to }) }} mono error={errors.to} placeholder="18:00" hint="24:00 is the end of the day; a time before “From” runs past midnight." />
            </div>
          </>
        )}
      </FieldGroup>

      <FieldGroup title="Send to">
        <ChipPicker label="Channels" options={channelOptions} selected={form.channelIds} onChange={(channelIds) => { patch({ channelIds }) }} error={errors.channelIds} emptyText={channels.length === 0 ? 'Create a channel first' : 'All channels added'} />
        <div className="grid grid-cols-2 gap-3">
          <TextField label="Group alarms for (seconds)" value={form.groupWait} onChange={(groupWait) => { patch({ groupWait }) }} inputMode="numeric" error={errors.groupWait} hint="Alarms that open within this time go out as one message. 0 sends at once." />
          <TextField label="Remind every (minutes)" value={form.repeatMinutes} onChange={(repeatMinutes) => { patch({ repeatMinutes }) }} inputMode="numeric" error={errors.repeatMinutes} hint="While the alarm is open and not acknowledged. 0 sends no reminders." />
        </div>
      </FieldGroup>

      <CheckboxField label="Stop at this rule" checked={form.stopOnMatch} onChange={(stopOnMatch) => { patch({ stopOnMatch }) }} hint="Rules below it are not checked for an alarm this rule matched." />
      <CheckboxField label="Enabled" checked={form.enabled} onChange={(enabled) => { patch({ enabled }) }} />
    </FormDialog>
  )
}
