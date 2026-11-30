import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useId, useState } from 'react'
import {
  policyKeys,
  putOverride,
  resetOverride,
  getEntry,
  type PolicyBounds,
  type PolicyEntry,
  type PolicyList,
  type PolicyWrite,
} from '@/api/alarmPolicy'
import { ApiError } from '@/api/client'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { ConfirmDialog } from '@/components/ui/ConfirmDialog'
import { useToast } from '@/components/ui/Toast'
import { errorText, fieldMessage } from '@/features/admin/adminErrors'
import { Modal } from '@/features/admin/Modal'
import { alarmName, categoryLabel } from '@/features/alarms/parts'
import { cn } from '@/lib/cn'
import { bodyOf, diffRows, draftOf, FIELD_LABEL, isEmpty, NUMERIC_FIELDS, sameDraft, validate, warnings, type Draft, type NumericField } from './policyDraft'

interface OverrideDialogProps {
  entry: PolicyEntry
  bounds: PolicyBounds
  categories: readonly string[]
  severities: readonly string[]
  canEdit: boolean
  onClose: () => void
}

const SEVERITY_WORD: Record<string, string> = { critical: 'Critical', major: 'Major', minor: 'Minor', warning: 'Warning', info: 'Info' }

/**
 * Edit, or reset, the override of one alarm kind. The form shows the default beside each field (an empty field
 * inherits it), the diff against the default with what saving would change, and sends the entry's ETag so that
 * an edit never overwrites somebody else's.
 */
export function OverrideDialog({ entry: shownEntry, bounds, categories, severities, canEdit, onClose }: OverrideDialogProps) {
  const session = useSession()
  const toast = useToast()
  const queryClient = useQueryClient()
  const formId = useId()
  // The entry the form is based on: replaced by the server's current one after a conflict.
  const [entry, setEntry] = useState(shownEntry)
  const [draft, setDraft] = useState<Draft>(() => draftOf(shownEntry))
  const [confirmReset, setConfirmReset] = useState(false)
  const [conflict, setConflict] = useState(false)

  const base = draftOf(entry)
  const errors = validate(draft, bounds)
  const invalid = Object.keys(errors).length > 0
  const dirty = !sameDraft(draft, base)
  const empty = isEmpty(draft)
  const diff = diffRows(entry, draft)
  const notes = warnings(entry, draft)
  const set = (patch: Partial<Draft>) => {
    setDraft((d) => ({ ...d, ...patch }))
  }

  const afterWrite = (res: PolicyWrite, message: string) => {
    queryClient.setQueryData<PolicyList>(policyKeys.list, (old) =>
      old ? { ...old, items: old.items.map((e) => (e.key === res.entry.key ? res.entry : e)) } : old,
    )
    // Health, incidents and the alarm lists follow the new classification.
    for (const key of [['alarms'], ['incidents'], ['services'], ['overview']]) void queryClient.invalidateQueries({ queryKey: key })
    toast.success(res.reclassified > 0 ? `${message} ${res.reclassified} open ${res.reclassified === 1 ? 'alarm was' : 'alarms were'} reclassified.` : message)
    onClose()
  }
  const onConflict = (e: unknown) => {
    if (e instanceof ApiError && e.status === 412) setConflict(true)
  }

  const save = useMutation({
    mutationFn: () => putOverride(entry.key, bodyOf(draft), entry.etag, session.csrfToken),
    onSuccess: (res) => {
      afterWrite(res, res.changed ? 'Override saved.' : 'Nothing to change: the override is as it was.')
    },
    onError: onConflict,
  })
  const reset = useMutation({
    mutationFn: () => resetOverride(entry.key, entry.etag, session.csrfToken),
    onSuccess: (res) => {
      afterWrite(res, 'Back to the default.')
    },
    onError: onConflict,
  })
  const reload = useMutation({
    mutationFn: () => getEntry(entry.key),
    onSuccess: (res) => {
      setEntry(res.entry)
      setDraft(draftOf(res.entry))
      setConflict(false)
      save.reset()
      reset.reset()
      queryClient.setQueryData<PolicyList>(policyKeys.list, (old) =>
        old ? { ...old, items: old.items.map((e) => (e.key === res.entry.key ? res.entry : e)) } : old,
      )
    },
  })
  const busy = save.isPending || reset.isPending
  const failure = conflict ? null : (save.error ?? reset.error)
  const field = (name: NumericField | 'severity' | 'category' | 'note') => errors[name as NumericField | 'note'] ?? fieldMessage(save.error, name)

  const title = alarmName(entry.name)
  return (
    <Modal
      open
      onOpenChange={(open) => {
        if (!open) onClose()
      }}
      busy={busy}
      size="wide"
      title={`${title}${entry.typeId !== undefined ? ` (#${entry.typeId})` : ''}`}
      description={
        entry.mapped
          ? `Built-in: ${categoryLabel(entry.default.category)}, ${entry.default.severity}.`
          : 'Not in the built-in table: classified from the severity the device reports until you classify it here.'
      }
    >
      <form
        id={formId}
        className="grid gap-4 md:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]"
        onSubmit={(e) => {
          e.preventDefault()
          if (canEdit && dirty && !invalid && !empty) save.mutate()
        }}
      >
        <div className="flex flex-col gap-3">
          <div className="flex flex-col gap-1">
            <label htmlFor={`${formId}-severity`} className="text-fg-2">
              Severity
            </label>
            <select
              id={`${formId}-severity`}
              value={draft.severity}
              disabled={!canEdit}
              onChange={(e) => { set({ severity: e.target.value }) }}
              className="rounded-chip border border-line bg-canvas px-2 py-1"
            >
              <option value="">Default ({SEVERITY_WORD[entry.default.severity] ?? entry.default.severity})</option>
              {severities.map((s) => (
                <option key={s} value={s}>
                  {SEVERITY_WORD[s] ?? s}
                </option>
              ))}
            </select>
            {field('severity') && <span role="alert" className="text-state-alarm">{field('severity')}</span>}
          </div>
          <div className="flex flex-col gap-1">
            <label htmlFor={`${formId}-category`} className="text-fg-2">
              Category
            </label>
            <select
              id={`${formId}-category`}
              value={draft.category}
              disabled={!canEdit}
              onChange={(e) => { set({ category: e.target.value }) }}
              className="rounded-chip border border-line bg-canvas px-2 py-1"
            >
              <option value="">Default ({categoryLabel(entry.default.category)})</option>
              {categories.map((c) => (
                <option key={c} value={c}>
                  {categoryLabel(c)}
                </option>
              ))}
            </select>
            {field('category') && <span role="alert" className="text-state-alarm">{field('category')}</span>}
          </div>
          {NUMERIC_FIELDS.map((name) => {
            const b = bounds[name]
            const message = field(name)
            return (
              <div key={name} className="flex flex-col gap-1">
                <label htmlFor={`${formId}-${name}`} className="text-fg-2">
                  {FIELD_LABEL[name]}
                </label>
                <input
                  id={`${formId}-${name}`}
                  aria-describedby={`${formId}-${name}-hint`}
                  inputMode="numeric"
                  value={draft[name]}
                  disabled={!canEdit}
                  placeholder={`Default ${entry.default[name]}`}
                  aria-invalid={message ? true : undefined}
                  onChange={(e) => { set({ [name]: e.target.value }) }}
                  className={cn('rounded-chip border bg-canvas px-2 py-1', message ? 'border-state-alarm' : 'border-line')}
                />
                <span id={`${formId}-${name}-hint`} className={message ? 'text-state-alarm' : 'text-fg-muted'} role={message ? 'alert' : undefined}>
                  {message ?? `Empty inherits the default. ${b.min} to ${b.max}.`}
                </span>
              </div>
            )
          })}
          <label className="flex items-center gap-2">
            <input type="checkbox" checked={draft.enabled} disabled={!canEdit} onChange={(e) => { set({ enabled: e.target.checked }) }} />
            <span>Override active</span>
          </label>
          <p className="-mt-2 text-fg-muted">Switched off, the override is kept but the defaults apply. The alarm is recorded either way.</p>
          <div className="flex flex-col gap-1">
            <label htmlFor={`${formId}-note`} className="text-fg-2">
              Note (why)
            </label>
            <textarea
              id={`${formId}-note`}
              value={draft.note}
              disabled={!canEdit}
              rows={2}
              onChange={(e) => { set({ note: e.target.value }) }}
              className="rounded-chip border border-line bg-canvas px-2 py-1"
            />
            {field('note') && <span role="alert" className="text-state-alarm">{field('note')}</span>}
          </div>
        </div>

        <div className="flex min-w-0 flex-col gap-3">
          <section aria-label="Compared with the default">
            <h3 className="font-semibold">Compared with the default</h3>
            <table className="mt-1 w-full text-left">
              <thead>
                <tr className="text-fg-2">
                  <th scope="col" className="py-0.5 pr-2 font-normal">Setting</th>
                  <th scope="col" className="py-0.5 pr-2 font-normal">Default</th>
                  <th scope="col" className="py-0.5 font-normal">With this override</th>
                </tr>
              </thead>
              <tbody>
                {diff.map((r) => (
                  <tr key={r.field} data-changed={r.changed} className={cn('border-t border-line', r.changed && 'font-medium')}>
                    <th scope="row" className="py-0.5 pr-2 font-normal">{r.label}</th>
                    <td className="py-0.5 pr-2 text-fg-2">{r.from}</td>
                    <td className="py-0.5">
                      {r.to}
                      {r.changed && <span className="sr-only"> (changed)</span>}
                      {r.changed && <span aria-hidden="true" className="ml-1 text-accent">●</span>}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </section>
          {notes.length > 0 && (
            <ul role="status" aria-label="What this changes" className="flex flex-col gap-1 rounded-chip border border-state-warning px-3 py-2">
              {notes.map((n) => (
                <li key={n}>{n}</li>
              ))}
            </ul>
          )}
          {entry.seen && (
            <p className="text-fg-2">
              Seen {entry.seen.total} {entry.seen.total === 1 ? 'time' : 'times'} on the fleet, {entry.seen.open} open now. Saving reclassifies the open ones at once.
            </p>
          )}
          {entry.override && (
            <p className="text-fg-muted">
              Last changed by {entry.override.updatedBy}, {new Date(entry.override.updatedAt).toISOString().slice(0, 16).replace('T', ' ')} UTC.
            </p>
          )}
          {conflict && (
            <div role="alert" className="flex flex-col gap-2 rounded-chip border border-state-alarm px-3 py-2">
              <p>Somebody else changed this override since you opened it. Your edit was not saved.</p>
              <div>
                <Button onClick={() => { reload.mutate() }} disabled={reload.isPending}>
                  Load the current values
                </Button>
              </div>
            </div>
          )}
          {failure !== null && failure !== undefined && (
            <p role="alert" className="text-state-alarm">
              {failure instanceof ApiError && failure.status === 422 && failure.problem?.errors?.some((e) => e.field === '')
                ? failure.problem.errors.find((e) => e.field === '')?.message
                : errorText(failure, 'save the override')}
            </p>
          )}
        </div>
      </form>
      <div className="mt-4 flex flex-wrap items-center justify-end gap-2 border-t border-line pt-3">
        {canEdit && entry.override && (
          <Button
            variant="danger"
            className="mr-auto"
            disabled={busy}
            onClick={() => { setConfirmReset(true) }}
          >
            Reset to default
          </Button>
        )}
        {canEdit && empty && dirty && <span className="text-fg-2">Set at least one value, or reset to the default.</span>}
        <Button onClick={onClose} disabled={busy}>
          {canEdit ? 'Cancel' : 'Close'}
        </Button>
        {canEdit && (
          <Button type="submit" form={formId} variant="primary" disabled={busy || !dirty || invalid || empty}>
            {save.isPending ? 'Saving…' : 'Save override'}
          </Button>
        )}
      </div>
      <ConfirmDialog
        open={confirmReset}
        onOpenChange={setConfirmReset}
        title="Reset to the default?"
        description={
          <>
            The override of <strong>{title}</strong> is removed. Its open alarms go back to {entry.default.severity}, {categoryLabel(entry.default.category)} at once. The change is audited.
          </>
        }
        confirmLabel="Reset"
        destructive
        // A failure is shown in the dialog behind (a conflict has its own button), so this one closes either way.
        onConfirm={() => reset.mutateAsync().then(
          () => undefined,
          () => { setConfirmReset(false) },
        )}
      />
    </Modal>
  )
}
