import { useMutation, useQueryClient } from '@tanstack/react-query'
import { AlertTriangle, CheckCircle2, Download, Loader2, Minus, Pencil, Plus } from 'lucide-react'
import { useId, useState, type ChangeEvent } from 'react'
import { useSession } from '@/api/session'
import { vdcmKeys } from '@/api/vdcms'
import {
  columnLabel,
  downloadImportTemplate,
  importVdcms,
  ImportError,
  type ImportAction,
  type ImportPlan,
  type ImportRow,
} from '@/api/vdcmImport'
import { Button } from '@/components/ui/Button'
import { useToast } from '@/components/ui/Toast'
import { errorText } from '@/features/admin/adminErrors'
import { Modal } from '@/features/admin/Modal'
import { cn } from '@/lib/cn'
import { CheckboxField } from './fields'

/** Rows shown before "Show all": a 2000-row file would otherwise be a very long table. */
const ROW_CAP = 200

interface VdcmImportDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
}

/**
 * Import the device list from an Excel or CSV file: choosing the file runs a dry run that shows what would happen
 * to every row; nothing is stored until an administrator confirms (internal/vdcmxlsx, API_SPEC §3.5).
 */
export function VdcmImportDialog({ open, onOpenChange }: VdcmImportDialogProps) {
  const [busy, setBusy] = useState(false)
  return (
    <Modal
      open={open}
      onOpenChange={onOpenChange}
      busy={busy}
      size="wide"
      title="Import devices from Excel"
      description="Export the list, edit it in Excel and import it here. Rows are matched to registered devices by management host and REST port."
    >
      {open && (
        <ImportBody
          onBusy={setBusy}
          onClose={() => {
            onOpenChange(false)
          }}
        />
      )}
    </Modal>
  )
}

const ACTION_META: Record<ImportAction, { label: string; tone: string; Icon: typeof Plus }> = {
  create: { label: 'Create', tone: 'tone-ok', Icon: Plus },
  update: { label: 'Update', tone: 'tone-warning', Icon: Pencil },
  unchanged: { label: 'Unchanged', tone: 'tone-unknown', Icon: Minus },
  error: { label: 'Error', tone: 'tone-alarm', Icon: AlertTriangle },
}

function ActionChip({ action }: { action: ImportAction }) {
  const { label, tone, Icon } = ACTION_META[action]
  return (
    <span className={cn('chip-tone inline-flex items-center gap-1 rounded-chip px-1.5 text-data font-medium', tone)}>
      <Icon className={cn('tone-fg size-3.5', tone)} aria-hidden="true" />
      {label}
    </span>
  )
}

function ImportBody({ onBusy, onClose }: { onBusy: (busy: boolean) => void; onClose: () => void }) {
  const session = useSession()
  const toast = useToast()
  const queryClient = useQueryClient()
  const fileId = useId()
  const [file, setFile] = useState<File | null>(null)
  const [plan, setPlan] = useState<ImportPlan | null>(null)
  const [result, setResult] = useState<ImportPlan | null>(null)
  const [confirmed, setConfirmed] = useState(false)

  const check = useMutation({
    mutationFn: (f: File) => importVdcms(f, session.csrfToken),
    onMutate: () => {
      onBusy(true)
      setPlan(null)
      setResult(null)
      setConfirmed(false)
    },
    onSuccess: setPlan,
    onSettled: () => {
      onBusy(false)
    },
  })

  const apply = useMutation({
    mutationFn: ({ f, planId }: { f: File; planId: string }) => importVdcms(f, session.csrfToken, { apply: { planId } }),
    onMutate: () => {
      onBusy(true)
    },
    onSuccess: (done) => {
      setResult(done)
      void queryClient.invalidateQueries({ queryKey: vdcmKeys.all })
      toast.success(`Import applied: ${done.totals.create} created, ${done.totals.update} updated.`)
    },
    onError: (error) => {
      // The registry changed since the preview, or a row clashed: show the plan as it is now.
      if (error instanceof ImportError && error.plan) {
        setPlan(error.plan)
        setConfirmed(false)
      }
    },
    onSettled: () => {
      onBusy(false)
    },
  })

  const template = useMutation({
    mutationFn: downloadImportTemplate,
    onError: (error) => {
      toast.error(errorText(error, 'download the template'))
    },
  })

  function choose(event: ChangeEvent<HTMLInputElement>) {
    const chosen = event.target.files?.[0] ?? null
    apply.reset()
    setFile(chosen)
    if (chosen) check.mutate(chosen)
    else {
      setPlan(null)
      setResult(null)
    }
  }

  const changes = plan ? plan.totals.create + plan.totals.update : 0
  const canApply = plan !== null && result === null && plan.canApply && file !== null

  return (
    <div className="flex flex-col gap-4">
      <p className="rounded-chip border border-line bg-surface px-2 py-1.5">
        An import never deletes or disables a device: <strong>devices that are not in the file are not changed.</strong>{' '}
        Passwords in the file are write only and are never shown; a blank password keeps the stored one.
      </p>
      <p className="text-fg-2">
        <strong className="text-fg">Tags</strong> are separated by commas; a tag is created by the first device that carries it.{' '}
        <strong className="text-fg">Product</strong> is <code className="num">vdcm</code> or <code className="num">meg</code>. For both columns a
        blank cell keeps the stored value (a new device gets no tags and <code className="num">vdcm</code>).
      </p>

      <div className="flex flex-wrap items-end gap-3">
        <div className="flex min-w-0 flex-col gap-1">
          <label htmlFor={fileId} className="font-medium">
            Excel (.xlsx) or CSV file
          </label>
          <input
            id={fileId}
            type="file"
            accept=".xlsx,.csv,application/vnd.openxmlformats-officedocument.spreadsheetml.sheet,text/csv"
            onChange={choose}
            disabled={apply.isPending || check.isPending || result !== null}
            className="max-w-full rounded-chip border border-line bg-surface px-2 py-1 text-fg file:mr-3 file:rounded-chip file:border-0 file:bg-raised file:px-2 file:py-0.5 file:font-medium file:text-fg disabled:opacity-50"
          />
        </div>
        <Button
          onClick={() => {
            template.mutate()
          }}
          disabled={template.isPending}
        >
          {template.isPending ? <Loader2 className="size-4 animate-spin" aria-hidden="true" /> : <Download className="size-4" aria-hidden="true" />}
          Download template
        </Button>
      </div>

      {check.isPending && (
        <p role="status" className="inline-flex items-center gap-2 text-fg-2">
          <Loader2 className="size-4 animate-spin" aria-hidden="true" /> Checking {file?.name ?? 'the file'}…
        </p>
      )}
      {check.isError && (
        <p role="alert" className="rounded-chip border border-state-alarm px-2 py-1.5 text-state-alarm">
          {errorText(check.error, 'check the file')}
        </p>
      )}

      {plan && result === null && <PlanView plan={plan} />}
      {result && <ResultView plan={result} />}

      {apply.isError && (
        <p role="alert" className="rounded-chip border border-state-alarm px-2 py-1.5 text-state-alarm">
          {errorText(apply.error, 'apply the import')}
        </p>
      )}

      {canApply && (
        <CheckboxField
          label="I understand that devices not in the file are not changed or removed."
          checked={confirmed}
          onChange={setConfirmed}
          disabled={apply.isPending}
          hint={`Applying stores all ${changes} ${changes === 1 ? 'change' : 'changes'} together, or none if any of them fails.`}
        />
      )}

      <div className="flex justify-end gap-2">
        <Button onClick={onClose} disabled={apply.isPending}>
          {result ? 'Done' : 'Cancel'}
        </Button>
        {result === null && (
          <Button
            variant="primary"
            disabled={!canApply || !confirmed || apply.isPending}
            onClick={() => {
              if (file && plan) apply.mutate({ f: file, planId: plan.planId })
            }}
          >
            {apply.isPending && <Loader2 className="size-4 animate-spin" aria-hidden="true" />}
            {changes > 0 ? `Apply ${changes} ${changes === 1 ? 'change' : 'changes'}` : 'Apply'}
          </Button>
        )}
      </div>
    </div>
  )
}

function Counts({ plan }: { plan: ImportPlan }) {
  const t = plan.totals
  return (
    <ul aria-label="Summary" className="flex flex-wrap gap-2">
      {(
        [
          ['create', t.create],
          ['update', t.update],
          ['unchanged', t.unchanged],
          ['error', t.error],
        ] as const
      ).map(([action, n]) => (
        <li key={action} className="inline-flex items-center gap-1.5">
          <ActionChip action={action} />
          <span className="num">{n}</span>
        </li>
      ))}
    </ul>
  )
}

function ResultView({ plan }: { plan: ImportPlan }) {
  return (
    <section aria-label="Import result" className="flex flex-col gap-2 rounded-card border border-state-ok bg-surface p-3">
      <h3 className="inline-flex items-center gap-2 font-semibold">
        <CheckCircle2 className="size-4 text-state-ok" aria-hidden="true" /> Import applied
      </h3>
      <p>
        {plan.totals.create} created, {plan.totals.update} updated, {plan.totals.unchanged} unchanged. Devices that were not in the file
        were left as they are. The list has been refreshed.
      </p>
    </section>
  )
}

function PlanView({ plan }: { plan: ImportPlan }) {
  const [showAll, setShowAll] = useState(false)
  const [onlyChanges, setOnlyChanges] = useState(false)
  const rows = onlyChanges ? plan.rows.filter((r) => r.action !== 'unchanged') : plan.rows
  const shown = showAll ? rows : rows.slice(0, ROW_CAP)
  const nothing = plan.totals.error === 0 && plan.totals.create + plan.totals.update === 0

  return (
    <section aria-label="Preview" className="flex min-h-0 flex-col gap-3">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <h3 className="font-semibold">
          {plan.file.name} <span className="font-normal text-fg-2">({plan.totals.rows} {plan.totals.rows === 1 ? 'row' : 'rows'})</span>
        </h3>
        <Counts plan={plan} />
      </div>

      {plan.totals.error > 0 && (
        <p role="alert" className="rounded-chip border border-state-alarm px-2 py-1.5">
          {plan.totals.error} {plan.totals.error === 1 ? 'row has' : 'rows have'} errors. Nothing can be imported until every row is valid: fix
          the file and choose it again.
        </p>
      )}
      {nothing && (
        <p role="status" className="rounded-chip border border-line px-2 py-1.5">
          Nothing to import: every row matches a device that is already up to date.
        </p>
      )}
      {plan.warnings.length > 0 && (
        <ul aria-label="Warnings" className="list-disc pl-5 text-fg-2">
          {plan.warnings.map((w) => (
            <li key={w}>{w}</li>
          ))}
        </ul>
      )}

      <CheckboxField label="Hide unchanged rows" checked={onlyChanges} onChange={setOnlyChanges} />
      <div className="max-h-[40vh] overflow-auto rounded-card border border-line">
        <table aria-label="Import plan" className="w-full border-collapse text-left">
          <thead className="sticky top-0 bg-raised">
            <tr className="border-b border-line">
              <th scope="col" className="px-2 py-1 font-medium">Row</th>
              <th scope="col" className="px-2 py-1 font-medium">Action</th>
              <th scope="col" className="px-2 py-1 font-medium">Device</th>
              <th scope="col" className="px-2 py-1 font-medium">Details</th>
            </tr>
          </thead>
          <tbody>
            {shown.map((r) => (
              <PlanRow key={r.row} row={r} />
            ))}
            {shown.length === 0 && (
              <tr>
                <td colSpan={4} className="px-2 py-3 text-fg-2">
                  No rows to show.
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
      {rows.length > shown.length && (
        <div>
          <Button
            onClick={() => {
              setShowAll(true)
            }}
          >
            Show all {rows.length} rows
          </Button>
        </div>
      )}
    </section>
  )
}

function PlanRow({ row }: { row: ImportRow }) {
  const details = row.errors.length + row.changes.length + row.warnings.length
  return (
    <tr className="border-b border-line align-top last:border-b-0">
      <td className="num px-2 py-1">{row.row}</td>
      <td className="px-2 py-1">
        <ActionChip action={row.action} />
      </td>
      <td className="min-w-0 px-2 py-1">
        <div className="truncate font-medium">{row.name === '' ? '–' : row.name}</div>
        <div className="num text-fg-2">
          {row.mgmtHost === '' ? '–' : row.mgmtHost}:{row.restPort}
        </div>
      </td>
      <td className="px-2 py-1">
        {details === 0 ? (
          <span className="text-fg-2">{row.action === 'create' ? 'New device with the values in the file' : 'No differences'}</span>
        ) : (
          <ul className="flex flex-col gap-0.5">
            {row.errors.map((e) => (
              <li key={`e-${e.field}-${e.message}`} className="text-state-alarm">
                <strong>{columnLabel(e.field)}:</strong> {e.message}
              </li>
            ))}
            {row.changes.map((c) => (
              <li key={`c-${c.field}`}>
                <strong>{columnLabel(c.field)}:</strong>{' '}
                {c.secret === true ? (
                  <span>will be replaced (value not shown)</span>
                ) : (
                  <>
                    <del className="text-fg-2">{c.from === '' ? 'empty' : c.from}</del> → <ins className="no-underline">{c.to === '' ? 'empty' : c.to}</ins>
                  </>
                )}
              </li>
            ))}
            {row.warnings.map((w) => (
              <li key={`w-${w}`} className="text-fg-2">
                {w}
              </li>
            ))}
          </ul>
        )}
      </td>
    </tr>
  )
}
