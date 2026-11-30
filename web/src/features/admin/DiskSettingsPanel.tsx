import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Loader2 } from 'lucide-react'
import { useMemo, useState } from 'react'
import { ApiError } from '@/api/client'
import {
  cleanupQuery,
  runCleanup,
  saveStorageSettings,
  storageKeys,
  storageSettingsQuery,
  type CleanupAction,
  type StageInfo,
  type StorageReport,
  type StorageSettings,
  type StorageSettingsResponse,
} from '@/api/storage'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { ConfirmDialog } from '@/components/ui/ConfirmDialog'
import { QueryError } from '@/components/ui/QueryError'
import { RelativeTime } from '@/components/ui/RelativeTime'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { useToast } from '@/components/ui/Toast'
import { cn } from '@/lib/cn'
import { formatCount } from '@/lib/format'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { errorText } from './adminErrors'
import { STAGE_STATUS_LABEL } from './diskFormat'
import { formatBytes } from './systemFormat'

type FieldErrors = Record<string, string>

function fieldErrors(e: unknown): FieldErrors {
  const out: FieldErrors = {}
  if (e instanceof ApiError) for (const f of e.problem?.errors ?? []) out[f.field] = f.message
  return out
}

function NumberField({
  id,
  label,
  value,
  onChange,
  unit,
  error,
  disabled,
  step,
}: {
  id: string
  label: string
  value: number
  onChange: (v: number) => void
  unit: string
  error?: string
  disabled: boolean
  step?: number
}) {
  return (
    <div className="flex flex-col gap-0.5">
      <label htmlFor={id} className="font-medium">
        {label}
      </label>
      <span className="flex items-center gap-1.5">
        <input
          id={id}
          type="number"
          inputMode="decimal"
          step={step ?? 1}
          min={0}
          value={Number.isNaN(value) ? '' : value}
          disabled={disabled}
          aria-invalid={error !== undefined}
          aria-describedby={error !== undefined ? `${id}-err` : undefined}
          onChange={(e) => { onChange(e.target.value === '' ? NaN : Number(e.target.value)) }}
          className="num w-24 rounded-chip border border-line bg-canvas px-2 py-1.5 text-fg disabled:opacity-60 aria-[invalid=true]:border-state-alarm"
        />
        <span className="text-fg-2">{unit}</span>
      </span>
      {error !== undefined && <span id={`${id}-err`} className="max-w-56 text-data text-state-alarm">{error}</span>}
    </div>
  )
}

function Switch({ id, label, hint, checked, onChange, disabled }: { id: string; label: string; hint?: string; checked: boolean; onChange: (v: boolean) => void; disabled: boolean }) {
  return (
    <div className="flex items-start gap-2">
      <input id={id} type="checkbox" checked={checked} disabled={disabled} onChange={(e) => { onChange(e.target.checked) }} className="mt-1 size-4" />
      <label htmlFor={id}>
        <span className="font-medium">{label}</span>
        {hint !== undefined && <span className="block text-data text-fg-2">{hint}</span>}
      </label>
    </div>
  )
}

/** The settings form (administrator) of thresholds and cleanup. */
function SettingsForm({ data, canChange }: { data: StorageSettingsResponse; canChange: boolean }) {
  const session = useSession()
  const toast = useToast()
  const qc = useQueryClient()
  // What the user typed; null shows the stored settings.
  const [edit, setEdit] = useState<StorageSettings | null>(null)
  const draft = edit ?? data.settings
  const setDraft = (next: StorageSettings) => { setEdit(next) }
  const [conflict, setConflict] = useState(false)
  const changed = useMemo(() => JSON.stringify(draft) !== JSON.stringify(data.settings), [draft, data.settings])
  const save = useMutation({
    mutationFn: () => saveStorageSettings(draft, data.etag, session.csrfToken),
    onSuccess: (res) => {
      qc.setQueryData(storageKeys.settings, res)
      setEdit(null)
      void qc.invalidateQueries({ queryKey: storageKeys.report })
      void qc.invalidateQueries({ queryKey: storageKeys.cleanup })
      setConflict(false)
      toast.success('Disk space settings saved. They apply at the next measurement.')
    },
    onError: (e) => {
      if (e instanceof ApiError && e.status === 412) {
        setConflict(true)
        setEdit(null)
        void qc.invalidateQueries({ queryKey: storageKeys.settings })
      }
    },
  })
  const errs = fieldErrors(save.error)
  const th = draft.thresholds
  const c = draft.cleanup
  const setTh = (k: keyof typeof th, v: number) => { setDraft({ ...draft, thresholds: { ...th, [k]: v } }) }
  const setC = (patch: Partial<typeof c>) => { setDraft({ ...draft, cleanup: { ...c, ...patch } }) }
  const off = !canChange
  return (
    <form
      aria-label="Disk space settings"
      noValidate
      onSubmit={(e) => {
        e.preventDefault()
        if (changed && !save.isPending) save.mutate()
      }}
      className="flex flex-col gap-4"
    >
      <fieldset className="flex flex-col gap-2" disabled={off}>
        <legend className="mb-1 font-semibold">When to raise an alarm</legend>
        <p className="max-w-prose text-fg-2">
          A disk is low when its free space is below the percentage <em>or</em> below the size, whichever is reached first. A big disk
          at 9 % may still have room; a small one at 30 % may not.
        </p>
        <div className="flex flex-wrap gap-x-6 gap-y-3">
          <NumberField id="ds-warn-pct" label="Warning below" unit="% free" value={th.warnPercentFree} onChange={(v) => { setTh('warnPercentFree', v) }} error={errs['thresholds.warnPercentFree']} disabled={off} />
          <NumberField id="ds-warn-gib" label="or below" unit="GiB free" value={th.warnFreeGiB} onChange={(v) => { setTh('warnFreeGiB', v) }} error={errs['thresholds.warnFreeGiB']} disabled={off} step={0.5} />
          <NumberField id="ds-crit-pct" label="Critical below" unit="% free" value={th.criticalPercentFree} onChange={(v) => { setTh('criticalPercentFree', v) }} error={errs['thresholds.criticalPercentFree']} disabled={off} />
          <NumberField id="ds-crit-gib" label="or below" unit="GiB free" value={th.criticalFreeGiB} onChange={(v) => { setTh('criticalFreeGiB', v) }} error={errs['thresholds.criticalFreeGiB']} disabled={off} step={0.5} />
          <NumberField id="ds-unknown" label="Cannot measure for" unit="minutes, then warn" value={draft.unknownMinutes} onChange={(v) => { setDraft({ ...draft, unknownMinutes: v }) }} error={errs.unknownMinutes} disabled={off} />
        </div>
      </fieldset>

      <fieldset className="flex flex-col gap-2" disabled={off}>
        <legend className="mb-1 font-semibold">Cleanup while the disk is critical</legend>
        <Switch id="ds-enabled" label="Clean up automatically" hint="The master switch. Off: the monitor never deletes anything on its own; you can still clean by hand." checked={c.enabled} onChange={(v) => { setC({ enabled: v }) }} disabled={off} />
        <Switch id="ds-dry" label="Dry run: only report what would be deleted" hint="The automatic runs write what they would do in the history and delete nothing." checked={c.dryRun} onChange={(v) => { setC({ dryRun: v }) }} disabled={off || !c.enabled} />
        <div className="flex flex-col gap-1" role="group" aria-label="Stages used automatically">
          {data.stages.map((s) => (
            <Switch key={s.id} id={`ds-stage-${s.id}`} label={s.title} hint={s.defaultOn ? 'On by default.' : 'Off by default.'} checked={c.stages[s.id] === true}
              onChange={(v) => { setC({ stages: { ...c.stages, [s.id]: v } }) }} disabled={off || !c.enabled} />
          ))}
        </div>
        <div className="flex flex-wrap gap-x-6 gap-y-3">
          <NumberField id="ds-gap" label="Wait between stages" unit="minutes" value={c.minMinutesBetweenStages} onChange={(v) => { setC({ minMinutesBetweenStages: v }) }} error={errs['cleanup.minMinutesBetweenStages']} disabled={off} />
          <NumberField id="ds-pathdays" label="Keep path versions of the last" unit="days" value={c.pathKeepDays} onChange={(v) => { setC({ pathKeepDays: v }) }} error={errs['cleanup.pathKeepDays']} disabled={off} />
          <NumberField id="ds-pathver" label="and the newest" unit="versions per service" value={c.pathKeepVersions} onChange={(v) => { setC({ pathKeepVersions: v }) }} error={errs['cleanup.pathKeepVersions']} disabled={off} />
          <NumberField id="ds-logsdays" label="Keep delivery logs for" unit="days" value={c.logsDays} onChange={(v) => { setC({ logsDays: v }) }} error={errs['cleanup.logsDays']} disabled={off} />
          <NumberField id="ds-histdays" label="Keep alarm history for" unit="days (history stage)" value={c.historyDays} onChange={(v) => { setC({ historyDays: v }) }} error={errs['cleanup.historyDays']} disabled={off} />
          <NumberField id="ds-vac" label="Rewrite tables up to" unit="MiB (vacuum stage)" value={c.vacuumMaxTableMiB} onChange={(v) => { setC({ vacuumMaxTableMiB: v }) }} error={errs['cleanup.vacuumMaxTableMiB']} disabled={off} />
        </div>
      </fieldset>

      {conflict && (
        <p role="alert" className="rounded-chip border border-state-warning px-2 py-1.5 text-state-warning">
          Someone else changed these settings while you were editing. The current values are shown; check your entries and save again.
        </p>
      )}
      {save.isError && !conflict && (
        <p role="alert" className="rounded-chip border border-state-alarm px-2 py-1.5 text-state-alarm">
          {errorText(save.error, 'save the disk space settings')}
        </p>
      )}
      {canChange ? (
        <div className="flex flex-wrap items-center gap-2">
          <Button type="submit" variant="primary" disabled={!changed || save.isPending}>
            {save.isPending && <Loader2 className="size-4 animate-spin" aria-hidden="true" />} Save disk space settings
          </Button>
          <Button disabled={!changed || save.isPending} onClick={() => { setEdit(null); setConflict(false) }}>
            Discard changes
          </Button>
          {data.meta.custom && data.meta.updatedBy !== undefined && <span className="text-fg-2">Last changed by {data.meta.updatedBy}</span>}
        </div>
      ) : (
        <p className="text-fg-2">An administrator can change these settings.</p>
      )}
    </form>
  )
}

/** What a preview or a run found, in words and a short table. */
export function ActionResult({ action }: { action: CleanupAction }) {
  const tables = Object.entries(action.result.tables).filter(([, n]) => n > 0)
  return (
    <div className="flex flex-col gap-1" role="region" aria-label={`Result of ${action.dryRun ? 'the preview' : 'the run'} of ${action.stage}`}>
      <p>
        <strong>{action.dryRun ? 'Preview, nothing was deleted: ' : ''}</strong>
        {action.status === 'error'
          ? `failed: ${action.error ?? 'unknown error'}`
          : action.dryRun
            ? tables.length > 0 ? 'this would remove' : 'there is nothing to remove'
            : action.status === 'running' ? 'running…' : tables.length > 0 || (action.result.bytes ?? 0) > 0 ? 'removed' : 'nothing to remove'}
        {(action.result.bytes ?? 0) > 0 && <span> {formatBytes(action.result.bytes ?? 0)} returned to the disk</span>}
      </p>
      {tables.length > 0 && (
        <ul className="num">
          {tables.map(([t, n]) => (
            <li key={t}>
              {t}: {formatCount(n)} {n === 1 ? 'row' : 'rows'}
            </li>
          ))}
        </ul>
      )}
      {action.result.notes.map((n) => (
        <p key={n} className="text-data text-fg-2">{n}</p>
      ))}
    </div>
  )
}

function Stage({ stage, canChange, preview, onPreview, previewing, onClean, busy }: {
  stage: StageInfo
  canChange: boolean
  preview?: CleanupAction
  onPreview: () => void
  previewing: boolean
  onClean: () => void
  busy: boolean
}) {
  return (
    <li className="flex flex-col gap-1.5 rounded-card border border-line bg-surface p-3">
      <div className="flex flex-wrap items-center gap-2">
        <h4 className="font-semibold">{stage.title}</h4>
        <span className={cn('rounded-chip border px-1.5 text-data', stage.enabled ? 'border-state-ok text-state-ok' : 'border-line text-fg-2')}>
          {stage.enabled ? 'used automatically' : 'not used automatically'}
        </span>
        <span className="ml-auto flex gap-2">
          <Button onClick={onPreview} disabled={previewing || busy} aria-label={`Preview: ${stage.title}`}>
            {previewing && <Loader2 className="size-4 animate-spin" aria-hidden="true" />} Preview
          </Button>
          {canChange && (
            <Button variant="danger" onClick={onClean} disabled={busy} aria-label={`Clean now: ${stage.title}`}>
              Clean now
            </Button>
          )}
        </span>
      </div>
      <p className="max-w-prose">{stage.description}</p>
      <p className="max-w-prose text-data text-fg-2">Never touched: {stage.keeps}</p>
      <p className="max-w-prose text-data text-fg-2">{stage.effect}</p>
      {preview && <ActionResult action={preview} />}
    </li>
  )
}

function History({ actions, titles }: { actions: CleanupAction[]; titles: Map<string, string> }) {
  const now = useNow()
  const { preferences } = usePreferences()
  if (actions.length === 0) return <p className="text-fg-2">No cleanup has run yet.</p>
  return (
    <div className="overflow-x-auto rounded-card border border-line bg-surface">
      <table className="w-full text-left">
        <caption className="sr-only">Cleanup history</caption>
        <thead>
          <tr className="border-b border-line">
            {['When', 'Stage', 'Started by', 'Outcome', 'Why'].map((h) => (
              <th key={h} scope="col" className="section-label px-3 py-2 font-normal uppercase">{h}</th>
            ))}
          </tr>
        </thead>
        <tbody>
          {actions.map((a) => (
            <tr key={a.id} className="border-b border-line align-top last:border-b-0">
              <td className="px-3 py-1.5 text-fg-2"><RelativeTime iso={a.startedAt} now={now} zone={preferences.timeZone} /></td>
              <th scope="row" className="px-3 py-1.5 font-medium">
                {a.stage === '-' ? 'All stages done' : (titles.get(a.stage) ?? a.stage)}
                {a.dryRun && <span className="ml-1.5 text-data font-normal text-fg-2">(preview)</span>}
              </th>
              <td className="px-3 py-1.5">{a.trigger === 'auto' ? 'the monitor' : a.actor}</td>
              <td className="px-3 py-1.5">
                <span className={cn(a.status === 'error' && 'text-state-alarm')}>{STAGE_STATUS_LABEL[a.status] ?? a.status}</span>
                {a.status !== 'running' && a.status !== 'skipped' && a.status !== 'error' && (
                  <span className="num text-fg-2"> · {formatCount(a.rows)} {a.dryRun ? 'would go' : 'removed'}{(a.result.bytes ?? 0) > 0 ? `, ${formatBytes(a.result.bytes ?? 0)} returned` : ''}</span>
                )}
                {a.error !== undefined && a.error !== '' && <span className="block text-data text-state-alarm">{a.error}</span>}
                {a.result.notes.map((n) => <span key={n} className="block text-data text-fg-2">{n}</span>)}
              </td>
              <td className="max-w-80 px-3 py-1.5 text-fg-2">{a.reason}{a.freeBeforeBytes !== null && ` · ${formatBytes(a.freeBeforeBytes)} free then`}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

/** Settings, cleanup stages with preview and "clean now", and the history. */
export function DiskSettingsPanel({ report, canChange }: { report: StorageReport; canChange: boolean }) {
  const session = useSession()
  const toast = useToast()
  const qc = useQueryClient()
  const settings = useQuery(storageSettingsQuery())
  const cleanup = useQuery(cleanupQuery())
  const [previews, setPreviews] = useState<Record<string, CleanupAction>>({})
  const [pendingStage, setPendingStage] = useState<string | null>(null)
  const [confirm, setConfirm] = useState<StageInfo | null>(null)

  const preview = useMutation({
    mutationFn: (stage: string) => runCleanup(stage, true, session.csrfToken),
    onMutate: (stage) => { setPendingStage(stage) },
    onSuccess: (a) => {
      setPreviews((p) => ({ ...p, [a.stage]: a }))
      void qc.invalidateQueries({ queryKey: storageKeys.cleanup })
    },
    onError: (e) => { toast.error(errorText(e, 'preview the cleanup')) },
    onSettled: () => { setPendingStage(null) },
  })
  const clean = useMutation({
    mutationFn: (stage: string) => runCleanup(stage, false, session.csrfToken),
    onSuccess: () => {
      toast.success('Cleanup started. The history below shows how it goes.')
      void qc.invalidateQueries({ queryKey: storageKeys.cleanup })
    },
    onError: (e) => { toast.error(errorText(e, 'start the cleanup')) },
  })
  const running = cleanup.data?.actions.some((a) => a.status === 'running') ?? false

  return (
    <section aria-labelledby="disk-settings-title" className="flex flex-col gap-4">
      <h2 id="disk-settings-title" className="text-title font-semibold">
        Disk space settings and cleanup
      </h2>
      {report.cleanup.dryRun && report.cleanup.enabled && (
        <p className="rounded-chip border border-state-warning px-2 py-1.5 text-state-warning">
          The automatic cleanup is in dry-run mode: it only reports what it would delete.
        </p>
      )}
      {settings.isPending ? (
        <SkeletonRows rows={3} label="Loading disk space settings" />
      ) : settings.isError ? (
        <QueryError what="the disk space settings" error={settings.error} onRetry={() => void settings.refetch()} />
      ) : (
        <SettingsForm data={settings.data} canChange={canChange} />
      )}

      <div className="flex flex-col gap-2">
        <h3 className="font-semibold">Clean up now</h3>
        <p className="max-w-prose text-fg-2">
          The stages run in this order when the disk is critical, one at a time. Preview counts what a stage would delete and changes
          nothing. Deleted rows leave space that PostgreSQL reuses, which stops the growth; only dropped partitions and the vacuum stage
          return disk space to the filesystem.
        </p>
        {cleanup.isPending ? (
          <SkeletonRows rows={3} label="Loading cleanup stages" />
        ) : cleanup.isError ? (
          <QueryError what="the cleanup stages" error={cleanup.error} onRetry={() => void cleanup.refetch()} />
        ) : (
          <ol className="flex flex-col gap-2" aria-label="Cleanup stages">
            {cleanup.data.stages.map((s) => (
              <Stage key={s.id} stage={s} canChange={canChange} preview={previews[s.id]} previewing={pendingStage === s.id}
                onPreview={() => { preview.mutate(s.id) }} onClean={() => { setConfirm(s) }} busy={running || clean.isPending || pendingStage !== null} />
            ))}
          </ol>
        )}
      </div>

      <div className="flex flex-col gap-2">
        <h3 className="font-semibold">History of cleanup actions</h3>
        {cleanup.data && <History actions={cleanup.data.actions} titles={new Map(cleanup.data.stages.map((s) => [s.id, s.title]))} />}
      </div>

      <ConfirmDialog
        open={confirm !== null}
        onOpenChange={(o) => { if (!o) setConfirm(null) }}
        title={`Clean now: ${confirm?.title ?? ''}`}
        destructive
        confirmLabel="Delete now"
        description={
          <>
            <p>{confirm?.description}</p>
            <p className="mt-2">Never touched: {confirm?.keeps}</p>
            <p className="mt-2 font-medium">The deleted rows cannot be restored. Run Preview first to see how many there are.</p>
          </>
        }
        onConfirm={async () => { if (confirm) await clean.mutateAsync(confirm.id) }}
      />
    </section>
  )
}
