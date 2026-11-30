import { useInfiniteQuery, useMutation, useQueries, useQuery, useQueryClient } from '@tanstack/react-query'
import { EyeOff, Loader2, Plus, X } from 'lucide-react'
import { useId, useState, type SubmitEvent } from 'react'
import type { AlarmItem } from '@/api/alarms'
import { createMask, dryRunMask, maskKeys, patchMask, type Mask, type MaskInput, type MaskScopeKind, type MaskSelector } from '@/api/masks'
import { flatten } from '@/api/readApi'
import { serviceQuery, servicesQuery } from '@/api/services'
import { useSession } from '@/api/session'
import { vdcmsQuery } from '@/api/vdcms'
import { Button } from '@/components/ui/Button'
import { useToast } from '@/components/ui/Toast'
import { hasRole } from '@/domain/roles'
import { errorText, fieldMessage, generalError } from '@/features/admin/adminErrors'
import { Modal } from '@/features/admin/Modal'
import { mergedLabel } from '@/features/services/mergedLabel'
import { displayName } from '@/features/vdcms/display'
import { SelectField, TextField } from '@/features/vdcms/fields'
import { EXPIRY_PRESETS, SCOPE_HINT, SCOPE_LABEL, expiryFrom, sourceOwner, type ExpiryPreset } from './maskText'
import { DryRunPreview } from './DryRunPreview'
import { useDebounced } from './useDebounced'

/** Source entity kinds a service can offer as "the source" of a source mask. */
const SOURCE_KINDS = ['source', 'input_service']

interface Prefill {
  name: string
  pid: string
  /** Entity the alarm is bound to, with a label for it. */
  entity?: { id: string; label: string; vdcmName: string }
  vdcm: { id: string; name: string }
  services: { id: string; name: string }[]
}

/** What an alarm offers as the starting point of a mask. */
function prefillFrom(alarm: AlarmItem): Prefill {
  const detail = alarm.detail as { measureDetail?: Record<string, unknown> } | null
  const rawPid = detail?.measureDetail?.PID
  const pid = Array.isArray(rawPid) && rawPid.length === 1 && /^\d+$/.test(String(rawPid[0])) ? String(rawPid[0]) : ''
  return {
    name: alarm.name,
    pid,
    ...(alarm.subject.entityId ? { entity: { id: alarm.subject.entityId, label: alarm.subject.label, vdcmName: alarm.subject.vdcmName } } : {}),
    vdcm: { id: alarm.subject.vdcmId, name: alarm.subject.vdcmName },
    services: (alarm.services ?? []).map((s) => ({ id: s.id, name: s.name })),
  }
}

interface MaskDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  /** Start from this alarm (the alarm drawer); without it the dialog starts empty (the Admin tab). */
  alarm?: AlarmItem
  /** Edit this mask instead of creating one. */
  mask?: Mask
}

/** Create or edit an alarm mask, with a live preview of what it would close (`POST /alarm-masks/dry-run`). */
export function MaskDialog({ open, onOpenChange, alarm, mask }: MaskDialogProps) {
  return (
    <Modal
      open={open}
      onOpenChange={onOpenChange}
      title={mask ? 'Edit alarm mask' : alarm ? 'Mask this alarm' : 'New alarm mask'}
      description="A masked alarm is not stored: it is not listed, does not change service health and sends no notification. Alarms of this kind that are open now are closed with the reason “masked”."
    >
      {open && <MaskForm alarm={alarm} mask={mask} onClose={() => { onOpenChange(false) }} />}
    </Modal>
  )
}

interface ScopeState {
  kind: MaskScopeKind
  vdcmId: string
  serviceId: string
  entityId: string
  serviceSearch: string
}

function numberOrUndefined(text: string): number | undefined {
  const t = text.trim()
  return /^\d+$/.test(t) ? Number(t) : undefined
}

type ExpiryChoice = ExpiryPreset | 'keep'

function detailRows(d: Record<string, string> | undefined): { key: string; value: string }[] {
  return Object.entries(d ?? {}).map(([key, value]) => ({ key, value }))
}

function MaskForm({ alarm, mask, onClose }: { alarm: AlarmItem | undefined; mask: Mask | undefined; onClose: () => void }) {
  const session = useSession()
  const toast = useToast()
  const queryClient = useQueryClient()
  const prefill = alarm ? prefillFrom(alarm) : undefined

  const sel = mask?.selector
  const [name, setName] = useState(sel?.name ?? prefill?.name ?? '')
  const [alarmId, setAlarmId] = useState(sel?.alarmId !== undefined ? String(sel.alarmId) : '')
  const [pid, setPid] = useState(sel?.pid !== undefined ? String(sel.pid) : (prefill?.pid ?? ''))
  const [port, setPort] = useState(sel?.port !== undefined ? String(sel.port) : '')
  const [detail, setDetail] = useState<{ key: string; value: string }[]>(detailRows(sel?.detail))
  const [reason, setReason] = useState(mask?.reason ?? '')
  const [expiry, setExpiry] = useState<ExpiryChoice>(mask ? 'keep' : 'never')
  const [scope, setScope] = useState<ScopeState>({
    kind: mask ? mask.scope.kind : prefill ? (prefill.entity ? 'source' : 'vdcm') : 'source',
    vdcmId: mask?.scope.vdcmId ?? prefill?.vdcm.id ?? '',
    serviceId: mask?.scope.serviceId ?? prefill?.services[0]?.id ?? '',
    entityId: mask?.scope.entityId ?? prefill?.entity?.id ?? '',
    serviceSearch: '',
  })

  const selector: MaskSelector = {
    ...(numberOrUndefined(alarmId) !== undefined && { alarmId: numberOrUndefined(alarmId) }),
    ...(name.trim() !== '' && { name: name.trim() }),
    ...(numberOrUndefined(pid) !== undefined && { pid: numberOrUndefined(pid) }),
    ...(numberOrUndefined(port) !== undefined && { port: numberOrUndefined(port) }),
    ...(detail.some((d) => d.key.trim() !== '') && {
      detail: Object.fromEntries(detail.filter((d) => d.key.trim() !== '').map((d) => [d.key.trim(), d.value.trim()])),
    }),
  }
  const scopeBody = {
    kind: scope.kind,
    ...(scope.kind === 'source' && { entityId: scope.entityId }),
    // An edited mask that is limited to one entity of a vDCM keeps that limit.
    ...(scope.kind === 'vdcm' && { vdcmId: scope.vdcmId }),
    ...(scope.kind === 'vdcm' && mask !== undefined && scope.entityId !== '' && { entityId: scope.entityId }),
    ...(scope.kind === 'service' && { serviceId: scope.serviceId }),
  }
  const scopeReady =
    (scope.kind === 'source' && scope.entityId !== '') ||
    (scope.kind === 'vdcm' && scope.vdcmId !== '') ||
    (scope.kind === 'service' && scope.serviceId !== '')
  const selectorReady = selector.alarmId !== undefined || selector.name !== undefined
  const previewBody: MaskInput | null = selectorReady && scopeReady ? { selector, scope: scopeBody } : null
  const debounced = useDebounced(JSON.stringify(previewBody), 400)

  const preview = useQuery({
    queryKey: [...maskKeys.all, 'dry-run', debounced] as const,
    queryFn: ({ signal }) => dryRunMask(JSON.parse(debounced) as MaskInput, session.csrfToken, signal),
    enabled: previewBody !== null && debounced !== 'null',
    retry: false,
    staleTime: 0,
    gcTime: 0,
  })

  const create = useMutation({
    // The expiry is counted from the moment of saving, not from when the form was opened.
    mutationFn: (body: MaskInput) => {
      if (mask !== undefined) {
        return patchMask(
          mask.id,
          { selector: body.selector, scope: body.scope, reason: body.reason, ...(expiry !== 'keep' && { expiresAt: expiryFrom(expiry, Date.now()) }) },
          session.csrfToken,
        )
      }
      return createMask({ ...body, expiresAt: expiryFrom(expiry === 'keep' ? 'never' : expiry, Date.now()) }, session.csrfToken)
    },
    onSuccess: (res) => {
      void queryClient.invalidateQueries({ queryKey: maskKeys.all })
      void queryClient.invalidateQueries({ queryKey: ['alarms'] })
      void queryClient.invalidateQueries({ queryKey: ['services'] })
      const verb = mask ? 'updated' : 'created'
      toast.success(
        res.closedAlarms === 0
          ? `Mask ${verb}. No open alarm was covered. All masks: Admin → Alarm masks.`
          : `Mask ${verb}. ${res.closedAlarms} open ${res.closedAlarms === 1 ? 'alarm was' : 'alarms were'} closed. All masks: Admin → Alarm masks.`,
      )
      onClose()
    },
  })

  const ready = previewBody !== null && reason.trim().length > 0 && !create.isPending
  function submit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!ready) return
    create.mutate({ ...previewBody, reason: reason.trim() })
  }

  const shown = ['reason', 'selector', 'selector.alarmId', 'selector.name', 'selector.pid', 'selector.port', 'scope', 'scope.entityId', 'scope.vdcmId', 'scope.serviceId', 'expiresAt']
  return (
    <form onSubmit={submit} className="flex flex-col gap-4" noValidate aria-label={mask ? 'Edit alarm mask' : 'New alarm mask'}>
      <fieldset className="flex flex-col gap-3 border-0 p-0">
        <legend className="section-label mb-1">Which alarm</legend>
        <div className="grid grid-cols-2 gap-3">
          <TextField label="Alarm name" value={name} onChange={setName} placeholder="PID Error" error={fieldMessage(create.error, 'selector.name') ?? fieldMessage(create.error, 'selector')} />
          <TextField label="Alarm ID" value={alarmId} onChange={setAlarmId} inputMode="numeric" mono placeholder="9" hint="Optional. With a name, both must match." error={fieldMessage(create.error, 'selector.alarmId')} />
          <TextField label="Only PID" value={pid} onChange={setPid} inputMode="numeric" mono hint="Optional." error={fieldMessage(create.error, 'selector.pid')} />
          <TextField label="Only port" value={port} onChange={setPort} inputMode="numeric" mono hint="Optional: the port of the TS address." error={fieldMessage(create.error, 'selector.port')} />
        </div>
        <DetailRows rows={detail} onChange={setDetail} />
        {!selectorReady && <p className="text-data text-fg-2">Give the alarm name or its ID.</p>}
      </fieldset>

      <ScopeEditor scope={scope} onChange={setScope} prefill={prefill} current={mask} error={create.error} />

      <fieldset className="flex flex-col gap-3 border-0 p-0">
        <legend className="section-label mb-1">Why, and for how long</legend>
        <ReasonField value={reason} onChange={setReason} error={fieldMessage(create.error, 'reason')} />
        <SelectField
          label="Expires"
          value={expiry}
          options={[
            ...(mask ? [{ value: 'keep' as const, label: mask.expiresAt === null ? 'Keep: never' : 'Keep the current expiry' }] : []),
            ...EXPIRY_PRESETS.map((p) => ({ value: p.value, label: p.label })),
          ]}
          onChange={setExpiry}
          hint="After the expiry the alarm is stored again."
          error={fieldMessage(create.error, 'expiresAt')}
        />
      </fieldset>

      <section aria-label="What this mask would affect" className="rounded-card border border-line bg-surface p-3">
        <h3 className="mb-1 font-semibold">What this mask would affect</h3>
        {previewBody === null ? (
          <p className="text-fg-2">Choose the alarm and where it applies to see what would be closed.</p>
        ) : preview.isPending || debounced !== JSON.stringify(previewBody) ? (
          <p role="status" className="inline-flex items-center gap-2 text-fg-2">
            <Loader2 className="size-4 animate-spin" aria-hidden="true" /> Checking the open alarms…
          </p>
        ) : preview.isError ? (
          <p role="alert" className="text-state-alarm">
            {errorText(preview.error, 'preview the mask')}
          </p>
        ) : (
          <DryRunPreview result={preview.data} />
        )}
      </section>

      {generalError(create.error, shown, mask ? 'update the mask' : 'create the mask') !== null && (
        <p role="alert" className="rounded-chip border border-state-alarm px-2 py-1.5 text-state-alarm">
          {generalError(create.error, shown, mask ? 'update the mask' : 'create the mask')}
        </p>
      )}
      <div className="flex justify-end gap-2">
        <Button onClick={onClose} disabled={create.isPending}>
          Cancel
        </Button>
        <Button type="submit" variant="primary" disabled={!ready}>
          {create.isPending && <Loader2 className="size-4 animate-spin" aria-hidden="true" />} {mask ? 'Save changes' : 'Create mask'}
        </Button>
      </div>
    </form>
  )
}

function ReasonField({ value, onChange, error }: { value: string; onChange: (v: string) => void; error: string | undefined }) {
  const id = useId()
  return (
    <div className="flex flex-col gap-1">
      <label htmlFor={id} className="font-medium after:ml-0.5 after:text-state-alarm after:content-['*']">
        Reason
      </label>
      <textarea
        id={id}
        value={value}
        rows={2}
        maxLength={500}
        aria-required
        aria-invalid={error !== undefined}
        onChange={(e) => {
          onChange(e.target.value)
        }}
        placeholder="Why this alarm is known and acceptable, for the next person who wonders"
        className="w-full rounded-chip border border-line bg-canvas px-2 py-1.5 text-fg placeholder:text-fg-muted aria-[invalid=true]:border-state-alarm"
      />
      {error !== undefined && <p className="text-data text-state-alarm">{error}</p>}
    </div>
  )
}

function DetailRows({ rows, onChange }: { rows: { key: string; value: string }[]; onChange: (rows: { key: string; value: string }[]) => void }) {
  return (
    <div className="flex flex-col gap-2">
      {rows.map((row, i) => (
        <div key={i} className="flex items-end gap-2">
          <TextField
            label="Detail field"
            value={row.key}
            onChange={(v) => { onChange(rows.map((r, j) => (j === i ? { ...r, key: v } : r))) }}
            placeholder="Source IP"
            className="flex-1"
          />
          <TextField
            label="Must equal"
            value={row.value}
            onChange={(v) => { onChange(rows.map((r, j) => (j === i ? { ...r, value: v } : r))) }}
            mono
            className="flex-1"
          />
          <Button variant="ghost" aria-label="Remove this detail match" onClick={() => { onChange(rows.filter((_, j) => j !== i)) }}>
            <X className="size-4" aria-hidden="true" />
          </Button>
        </div>
      ))}
      {rows.length < 4 && (
        <div>
          <Button variant="ghost" onClick={() => { onChange([...rows, { key: '', value: '' }]) }}>
            <Plus className="size-4" aria-hidden="true" /> Match a detail field
          </Button>
        </div>
      )}
    </div>
  )
}

// ---- where ---------------------------------------------------------------------------------

function ScopeEditor({
  scope,
  onChange,
  prefill,
  current,
  error,
}: {
  scope: ScopeState
  onChange: (s: ScopeState) => void
  prefill: Prefill | undefined
  /** The mask being edited, so its present source or service is offered even when it is not in the search result. */
  current: Mask | undefined
  error: unknown
}) {
  const kinds: MaskScopeKind[] = prefill
    ? [...(prefill.entity ? (['source'] as const) : []), 'vdcm', ...(prefill.services.length > 0 ? (['service'] as const) : [])]
    : ['source', 'vdcm', 'service']
  const set = (patch: Partial<ScopeState>) => { onChange({ ...scope, ...patch }) }
  const name = useId()
  return (
    <fieldset className="flex flex-col gap-2 border-0 p-0">
      <legend className="section-label mb-1">Where it applies</legend>
      {kinds.map((k) => (
        <div key={k} className="flex flex-col gap-2">
          <div className="flex items-start gap-2">
            <input
              id={`${name}-${k}`}
              type="radio"
              name={name}
              checked={scope.kind === k}
              aria-describedby={`${name}-${k}-hint`}
              onChange={() => { set({ kind: k }) }}
              className="mt-1 size-4 accent-accent"
            />
            <div>
              <label htmlFor={`${name}-${k}`} className="font-medium">
                {k === 'source' && prefill?.entity ? `This source and everything correlated (${prefill.entity.label})` : k === 'vdcm' && prefill ? `This device only (${prefill.vdcm.name})` : k === 'service' && prefill ? 'This service' : SCOPE_LABEL[k]}
              </label>
              <p id={`${name}-${k}-hint`} className="text-data text-fg-2">{SCOPE_HINT[k]}</p>
            </div>
          </div>
          {scope.kind === k && (
            <div className="pl-6">
              {k === 'vdcm' && !prefill && <VdcmPicker value={scope.vdcmId} onChange={(vdcmId) => { set({ vdcmId, entityId: '' }) }} />}
              {k === 'service' && <ServicePicker scope={scope} set={set} fixed={prefill?.services} current={currentService(current)} />}
              {k === 'source' && !prefill && <SourcePicker scope={scope} set={set} current={currentSource(current)} />}
            </div>
          )}
        </div>
      ))}
      {['scope', 'scope.entityId', 'scope.vdcmId', 'scope.serviceId'].map((f) => {
        const msg = fieldMessage(error, f)
        return msg ? <p key={f} className="text-data text-state-alarm">{msg}</p> : null
      })}
    </fieldset>
  )
}

function VdcmPicker({ value, onChange }: { value: string; onChange: (id: string) => void }) {
  const vdcms = useQuery(vdcmsQuery())
  const options = [{ value: '', label: vdcms.isPending ? 'Loading…' : 'Choose a device' }, ...(vdcms.data?.items ?? []).map((v) => ({ value: v.id, label: displayName(v) }))]
  return <SelectField label="Device" value={value} options={options} onChange={onChange} error={vdcms.isError ? 'The device list could not be loaded.' : undefined} />
}

function currentService(m: Mask | undefined): { id: string; name: string } | undefined {
  return m?.scope.kind === 'service' && m.scope.serviceId
    ? { id: m.scope.serviceId, name: m.scopeRefs.serviceName !== undefined ? mergedLabel(m.scopeRefs.serviceName, m.scopeRefs.serviceMemberCount) : 'current service' }
    : undefined
}

function currentSource(m: Mask | undefined): { id: string; label: string } | undefined {
  if (m?.scope.kind !== 'source' || !m.scope.entityId) return undefined
  const where = m.scopeRefs.entityVdcmName ? `${m.scopeRefs.entityVdcmName} · ` : ''
  return { id: m.scope.entityId, label: `${where}${m.scopeRefs.entityName ?? 'current source'}` }
}

/**
 * A mask on a service covers every service of its merged service (the ones that read the same input service), so the
 * list is the normal service list and each entry says how many services it stands for. The mask stores the id picked;
 * the server expands it to the current group when it evaluates the mask.
 */
function ServicePicker({
  scope,
  set,
  fixed,
  current,
}: {
  scope: ScopeState
  set: (p: Partial<ScopeState>) => void
  fixed: { id: string; name: string }[] | undefined
  current?: { id: string; name: string } | undefined
}) {
  const q = useDebounced(scope.serviceSearch.trim(), 300)
  const list = useInfiniteQuery({ ...servicesQuery({ q }), enabled: fixed === undefined })
  // The services of the alarm may be members of one merged service: ask each for its merged name and count, list it once.
  const details = useQueries({ queries: (fixed ?? []).map((s) => serviceQuery(s.id)) })
  const fromAlarm: { id: string; name: string; group: string }[] = []
  ;(fixed ?? []).forEach((s, i) => {
    const d = details[i]?.data
    const group = d?.service.id ?? s.id
    if (!fromAlarm.some((x) => x.group === group)) fromAlarm.push({ id: s.id, name: d ? mergedLabel(d.service.name, d.service.memberCount) : s.name, group })
  })
  const rows = flatten(list.data)
  const found = fixed !== undefined ? fromAlarm : rows.map((s) => ({ id: s.id, name: mergedLabel(s.name, s.memberCount), group: s.id }))
  // The mask being edited may hold a member id, not the canonical id of its merged service: do not list the service twice.
  const present = current !== undefined && (found.some((s) => s.id === current.id) || rows.some((s) => s.members.some((m) => m.id === current.id)))
  const services = current && !present ? [{ ...current, group: current.id }, ...found] : found
  const options = [{ value: '', label: 'Choose a service' }, ...services.map((s) => ({ value: s.id, label: s.name }))]
  return (
    <div className="flex flex-col gap-2">
      {fixed === undefined && (
        <TextField label="Find a service" value={scope.serviceSearch} onChange={(v) => { set({ serviceSearch: v }) }} placeholder="Part of the name" />
      )}
      <SelectField
        label="Service"
        value={scope.serviceId}
        options={options}
        onChange={(serviceId) => { set({ serviceId, entityId: '' }) }}
        error={list.isError ? 'The service list could not be loaded.' : undefined}
      />
    </div>
  )
}

function SourcePicker({ scope, set, current }: { scope: ScopeState; set: (p: Partial<ScopeState>) => void; current?: { id: string; label: string } | undefined }) {
  const detail = useQuery({ ...serviceQuery(scope.serviceId), enabled: scope.serviceId !== '' })
  const members = (detail.data?.members ?? []).filter((m) => m.entityId !== undefined && SOURCE_KINDS.includes(m.kind ?? ''))
  const options = [
    { value: '', label: scope.serviceId === '' ? 'Choose a service first' : detail.isPending ? 'Loading…' : 'Choose the source' },
    ...(current && !members.some((m) => m.entityId === current.id) ? [{ value: current.id, label: `${current.label} (current)` }] : []),
    ...members.map((m) => {
      const owner = detail.data ? sourceOwner(m, detail.data.service) : ''
      return { value: m.entityId ?? '', label: `${m.vdcmName} · ${m.label} (${(m.kind ?? '').replaceAll('_', ' ')})${owner !== '' ? ` · ${owner}` : ''}` }
    }),
  ]
  return (
    <div className="flex flex-col gap-2">
      <ServicePicker scope={scope} set={set} fixed={undefined} />
      <SelectField
        label="Source"
        value={scope.entityId}
        options={options}
        onChange={(entityId) => { set({ entityId }) }}
        hint="The source or input of the service the alarm comes from. On a merged service the sources of all its services are listed, each with the service it belongs to."
      />
    </div>
  )
}

/** "Mask this alarm…" for the alarm drawer: engineers and above, and only for alarms that can be masked. */
export function MaskThisAlarm({ alarm }: { alarm: AlarmItem }) {
  const session = useSession()
  const [open, setOpen] = useState(false)
  if (!hasRole(session.role, 'engineer')) return null
  return (
    <>
      <Button
        onClick={() => {
          setOpen(true)
        }}
      >
        <EyeOff className="size-4" aria-hidden="true" /> Mask this alarm…
      </Button>
      <MaskDialog open={open} onOpenChange={setOpen} alarm={alarm} />
    </>
  )
}
