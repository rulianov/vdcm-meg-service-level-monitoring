import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useSearch } from '@tanstack/react-router'
import { Pencil, Trash2 } from 'lucide-react'
import { useId, useState, type SubmitEvent } from 'react'
import {
  OVERRIDE_TYPE_LABEL,
  createOverride,
  deleteOverride,
  overrideKeys,
  overridesQuery,
  serviceNameProblem,
  updateOverrideName,
  SERVICE_NAME_MAX,
  type OverrideEntity,
  type OverrideItem,
  type OverrideResult,
  type OverrideType,
} from '@/api/correlation'
import { serviceQuery, serviceSearchQuery } from '@/api/services'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { ConfirmDialog } from '@/components/ui/ConfirmDialog'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { RelativeTime } from '@/components/ui/RelativeTime'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { useToast } from '@/components/ui/Toast'
import { cn } from '@/lib/cn'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { TextField } from '@/features/vdcms/fields'
import { errorText, fieldMessage, generalError } from './adminErrors'
import { Modal } from './Modal'

const RESULT_TEXT: Record<OverrideResult, { label: string; tone: string }> = {
  applied: { label: 'Applied', tone: 'text-state-ok border-state-ok' },
  already: { label: 'Nothing to do', tone: 'text-fg-2 border-line' },
  overridden: { label: 'Overridden by a newer one', tone: 'text-state-warning border-state-warning' },
  not_possible: { label: 'Cannot be applied', tone: 'text-state-warning border-state-warning' },
  no_entities: { label: 'Entities not found', tone: 'text-state-warning border-state-warning' },
}

/** The entity kinds an operator can name for a programme: what carries or delivers a programme. */
const PICKABLE = ['processing_service', 'output_service', 'input_service'] as const
const KIND_TEXT: Record<string, string> = {
  processing_service: 'processing service',
  output_service: 'output service',
  input_service: 'input service',
  profile: 'profile',
  decode_output: 'decode output',
  packager: 'packager',
  output_ts: 'output TS',
  source: 'source',
}

const entityLabel = (e: OverrideEntity): string => `${e.name || e.entityId} (${KIND_TEXT[e.kind] ?? e.kind}, ${e.vdcmName})${e.removed ? ', removed' : ''}`

/** The name of the service a one-programme override makes: what the operator typed, or a hint that the automatic name stands. */
function ServiceNameCell({ item }: { item: OverrideItem }) {
  if (item.type !== 'one_programme') return <span className="text-fg-muted">–</span>
  if (item.serviceName === undefined) return <span className="text-fg-2">Automatic</span>
  const unused = item.result !== undefined && item.named !== true
  return (
    <>
      <span className="font-medium wrap-anywhere">{item.serviceName}</span>
      {unused && (
        <span className="block text-data text-state-warning">
          Not used{item.nameNote !== undefined && item.nameNote !== '' ? `: ${item.nameNote}` : ''}
        </span>
      )}
    </>
  )
}

function ResultChip({ item }: { item: OverrideItem }) {
  if (!item.result) return <span className="text-fg-muted">–</span>
  const t = RESULT_TEXT[item.result]
  return <span className={cn('inline-flex rounded-chip border px-1.5 text-data', t.tone)}>{t.label}</span>
}

/**
 * Programme overrides (docs/DESIGN_PROGRAMME_LEVEL.md section 8, P4): where the automatic split of a device into programmes is wrong, the
 * operator says which entities are different programmes (separate services) and which are one programme (one service). The overrides are
 * decided before the automatic rule, are kept in the database, survive restarts, and removing one gives the automatic result back.
 */
export function ProgrammesPanel(): React.JSX.Element {
  const q = useQuery(overridesQuery())
  const now = useNow()
  const { preferences } = usePreferences()
  const [removing, setRemoving] = useState<OverrideItem | null>(null)
  const [naming, setNaming] = useState<OverrideItem | null>(null)
  if (q.isPending) return <SkeletonRows rows={4} label="Loading programme overrides" />
  if (q.isError) return <QueryError what="the programme overrides" error={q.error} onRetry={() => void q.refetch()} />
  const items = q.data.items
  return (
    <div className="flex flex-col gap-4">
      <section aria-labelledby="ovr-title" className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center gap-3">
          <h2 id="ovr-title" className="text-title font-semibold">
            Programme overrides
          </h2>
          <span className="text-fg-2">
            {items.length} {items.length === 1 ? 'override' : 'overrides'}
          </span>
        </div>
        <p className="max-w-prose text-fg-2">
          One device can feed one input into several processing services. The monitor splits them into separate services only when their outputs are named differently.
          Where that is wrong, say it here: <strong>different programmes</strong> keeps the entities in separate services, <strong>one programme</strong> makes them one
          service. An override is decided before the automatic rule and holds until you remove it; removing it gives the automatic result back. When two overrides
          contradict each other the newer one wins and the older one says so. Both entities of an override must be on the same device.
        </p>
        <p className="max-w-prose text-fg-2">
          A <strong>one programme</strong> override can also give the service a <strong>name</strong>: that name replaces the automatic one in the service list, on the
          service page, in search, alarms and reports. It holds through every later sync and the Rebuild, and wins over the automatic name. Edit it with the pencil;
          clearing it gives the automatic name back at the next run of the correlation engine (a few seconds after you save).
        </p>
        {items.length === 0 ? (
          <EmptyState title="No overrides" description="The automatic rule decides every programme. Add an override below, or from the Service identity page of a service." />
        ) : (
          <div className="overflow-x-auto rounded-card border border-line bg-surface">
            <table className="w-full text-left">
              <caption className="sr-only">Overrides of the services</caption>
              <thead>
                <tr className="border-b border-line">
                  {['Override', 'Entities', 'Service name', 'Result', 'Created', 'Actions'].map((h) => (
                    <th key={h} scope="col" className="section-label px-3 py-2 font-normal uppercase">
                      {h}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {items.map((o) => (
                  <tr key={o.id} data-override-row={o.id} data-result={o.result ?? ''} className="border-b border-line align-top last:border-b-0 hover:bg-raised">
                    <th scope="row" className="px-3 py-2 font-medium">
                      {OVERRIDE_TYPE_LABEL[o.type]}
                    </th>
                    <td className="px-3 py-2">
                      <ul>
                        {o.entities.map((e) => (
                          <li key={e.entityId}>{entityLabel(e)}</li>
                        ))}
                      </ul>
                    </td>
                    <td className="max-w-48 px-3 py-2" data-service-name={o.serviceName ?? ''}>
                      <ServiceNameCell item={o} />
                    </td>
                    <td className="max-w-md px-3 py-2">
                      <ResultChip item={o} />
                      {o.sentence && <span className="mt-1 block text-data text-fg-2">{o.sentence}</span>}
                    </td>
                    <td className="px-3 py-2 text-fg-2 wrap-anywhere">
                      {o.createdBy}
                      <span className="block text-data">
                        <RelativeTime iso={o.createdAt} now={now} zone={preferences.timeZone} />
                      </span>
                    </td>
                    <td className="px-3 py-1">
                      {o.type === 'one_programme' && (
                        <Button
                          variant="ghost"
                          className="px-1.5"
                          aria-label={`Edit the service name of the one programme override of ${o.entities.map((e) => e.name).join(' and ')}`}
                          title="Edit the service name"
                          onClick={() => { setNaming(o) }}
                        >
                          <Pencil className="size-4" aria-hidden="true" />
                        </Button>
                      )}
                      <Button
                        variant="ghost"
                        className="px-1.5"
                        aria-label={`Remove the ${OVERRIDE_TYPE_LABEL[o.type].toLowerCase()} override of ${o.entities.map((e) => e.name).join(' and ')}`}
                        title="Remove"
                        onClick={() => { setRemoving(o) }}
                      >
                        <Trash2 className="size-4" aria-hidden="true" />
                      </Button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
      <AddOverride />
      {removing !== null && <RemoveDialog item={removing} onClose={() => { setRemoving(null) }} />}
      {naming !== null && <NameDialog item={naming} onClose={() => { setNaming(null) }} />}
    </div>
  )
}

/** Edits the service name of a one-programme override; an empty name gives the automatic name back. */
function NameDialog({ item, onClose }: { item: OverrideItem; onClose: () => void }) {
  const session = useSession()
  const toast = useToast()
  const queryClient = useQueryClient()
  const [name, setName] = useState(item.serviceName ?? '')
  const trimmed = name.trim()
  const problem = serviceNameProblem(name)
  const unchanged = trimmed === (item.serviceName ?? '')
  const save = useMutation({
    mutationFn: () => updateOverrideName(item.id, trimmed === '' ? null : trimmed, session.csrfToken),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: overrideKeys.all })
      void queryClient.invalidateQueries({ queryKey: ['services'] })
      void queryClient.invalidateQueries({ queryKey: ['correlation', 'identity'] })
      toast.success(trimmed === '' ? 'The automatic name comes back at the next run of the correlation engine.' : 'Service name saved. The service list shows it after the next run of the correlation engine.')
      onClose()
    },
  })
  const submit = (event: SubmitEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (!unchanged && problem === undefined && !save.isPending) save.mutate()
  }
  const general = generalError(save.error, ['serviceName'], 'save the service name')
  return (
    <Modal
      open
      onOpenChange={(open) => { if (!open) onClose() }}
      busy={save.isPending}
      title="Service name"
      description={`The service that holds ${item.entities.map((e) => e.name).join(' and ')} gets this name everywhere. Leave it empty to use the automatic name.`}
    >
      <form onSubmit={submit} className="flex flex-col gap-3" noValidate>
        <TextField
          label="Service name"
          value={name}
          onChange={setName}
          placeholder="automatic name"
          hint={`Up to ${String(SERVICE_NAME_MAX)} characters. It replaces the automatic name at the next run of the correlation engine, which starts when you save.`}
          error={problem ?? fieldMessage(save.error, 'serviceName')}
        />
        {general !== null && (
          <p role="alert" className="rounded-chip border border-state-alarm px-2 py-1.5 text-state-alarm">
            {general}
          </p>
        )}
        <div className="flex justify-end gap-2">
          <Button type="button" onClick={onClose} disabled={save.isPending}>
            Cancel
          </Button>
          <Button type="submit" variant="primary" disabled={unchanged || problem !== undefined || save.isPending}>
            {trimmed === '' && item.serviceName !== undefined ? 'Use the automatic name' : 'Save name'}
          </Button>
        </div>
      </form>
    </Modal>
  )
}

function RemoveDialog({ item, onClose }: { item: OverrideItem; onClose: () => void }) {
  const session = useSession()
  const toast = useToast()
  const queryClient = useQueryClient()
  return (
    <ConfirmDialog
      open
      onOpenChange={(open) => { if (!open) onClose() }}
      title="Remove this override?"
      destructive
      confirmLabel="Remove override"
      description={
        <p>
          {OVERRIDE_TYPE_LABEL[item.type]}: {item.entities.map((e) => e.name).join(' and ')}. The next run of the correlation engine gives the automatic result back
          (or the result of an older override this one was hiding). Services that merge back keep their history: the merged-away service is forwarded to the one that stays,
          with its tags, masks, silences and maintenance windows.
          {item.type === 'one_programme' && (
            <>
              {' '}
              The part that was merged away comes back as a <strong>new service</strong> that starts with the tags of the merged service. Masks, silences and history that
              moved to the merged service stay with it.
            </>
          )}
        </p>
      }
      onConfirm={async () => {
        try {
          await deleteOverride(item.id, session.csrfToken)
        } catch (e) {
          toast.error(errorText(e, 'remove the override'))
          throw e
        }
        void queryClient.invalidateQueries({ queryKey: overrideKeys.all })
        void queryClient.invalidateQueries({ queryKey: ['services'] })
        toast.success('Override removed.')
      }}
    />
  )
}

/** The form: pick a service, tick the entities of it that the override is about, add. The entities may come from more than one service of one device. */
function AddOverride(): React.JSX.Element {
  const session = useSession()
  const toast = useToast()
  const queryClient = useQueryClient()
  const search: { service?: unknown } = useSearch({ strict: false })
  const [type, setType] = useState<OverrideType>('different_programme')
  const [text, setText] = useState('')
  const [picked, setPicked] = useState<string | undefined>(typeof search.service === 'string' && search.service !== '' ? search.service : undefined)
  const [selected, setSelected] = useState<OverrideEntity[]>([])
  const [serviceName, setServiceName] = useState('')
  const [error, setError] = useState<string | null>(null)
  const ids = { type: useId(), find: useId(), service: useId() }
  const found = useQuery({ ...serviceSearchQuery(text.trim()), enabled: text.trim().length >= 2 })
  const detail = useQuery({ ...serviceQuery(picked ?? ''), enabled: picked !== undefined })
  const entities: OverrideEntity[] = (detail.data?.members ?? [])
    .filter((m) => m.entityId !== undefined && (PICKABLE as readonly string[]).includes(m.kind ?? ''))
    .map((m) => ({ entityId: m.entityId ?? '', kind: m.kind ?? '', name: m.label, vdcmId: m.vdcmId, vdcmName: m.vdcmName }))
  const has = (id: string) => selected.some((s) => s.entityId === id)
  const toggle = (e: OverrideEntity) => {
    setSelected((cur) => (cur.some((s) => s.entityId === e.entityId) ? cur.filter((s) => s.entityId !== e.entityId) : [...cur, e]))
  }
  const oneDevice = new Set(selected.map((s) => s.vdcmId)).size <= 1
  // Only a one-programme override has a service to name.
  const chosenName = type === 'one_programme' ? serviceName.trim() : ''
  const nameProblem = type === 'one_programme' ? serviceNameProblem(serviceName) : undefined
  const create = useMutation({
    mutationFn: () =>
      createOverride({ type, entityIds: selected.map((s) => s.entityId), ...(chosenName !== '' ? { serviceName: chosenName } : {}) }, session.csrfToken),
    onSuccess: (res) => {
      void queryClient.invalidateQueries({ queryKey: overrideKeys.all })
      void queryClient.invalidateQueries({ queryKey: ['services'] })
      void queryClient.invalidateQueries({ queryKey: ['correlation', 'identity'] })
      setSelected([])
      setServiceName('')
      setError(null)
      const hidden = res.supersedes.length
      toast.success(
        res.existing
          ? 'That override exists already.'
          : `Override stored.${hidden > 0 ? ` It contradicts ${String(hidden)} older ${hidden === 1 ? 'override' : 'overrides'}: the newer one wins.` : ''} The services change at the next run of the correlation engine.`,
      )
    },
    onError: (e) => { setError(errorText(e, 'store the override')) },
  })
  return (
    <section aria-labelledby="add-ovr-title" className="flex max-w-3xl flex-col gap-3 rounded-card border border-line bg-surface p-3">
      <h3 id="add-ovr-title" className="font-semibold">
        Add an override
      </h3>
      <div className="flex flex-wrap items-center gap-2">
        <label htmlFor={ids.type} className="text-fg-2">
          These entities are
        </label>
        <select
          id={ids.type}
          value={type}
          onChange={(e) => { setType(e.target.value as OverrideType) }}
          className="max-w-full min-w-0 rounded-chip border border-line bg-surface px-2 py-0.5 text-fg"
        >
          <option value="different_programme">different programmes (separate services)</option>
          <option value="one_programme">one programme (one service)</option>
        </select>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <label htmlFor={ids.find} className="text-fg-2">
          Find a service
        </label>
        <input
          id={ids.find}
          value={text}
          onChange={(e) => { setText(e.target.value) }}
          placeholder="name or channel"
          className="rounded-chip border border-line bg-surface px-2 py-0.5 text-fg"
        />
        {(found.data?.length ?? 0) > 0 && (
          <>
            <label htmlFor={ids.service} className="text-fg-2">
              Service
            </label>
            <select
              id={ids.service}
              value={picked ?? ''}
              onChange={(e) => { setPicked(e.target.value === '' ? undefined : e.target.value) }}
              className="max-w-full min-w-0 truncate rounded-chip border border-line bg-surface px-2 py-0.5 text-fg"
            >
              <option value="">Choose…</option>
              {found.data?.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name} ({s.vdcms.map((v) => v.name).join(', ')})
                </option>
              ))}
            </select>
          </>
        )}
      </div>
      {picked !== undefined && detail.isPending && <SkeletonRows rows={2} label="Loading the service" />}
      {detail.isError && <QueryError what="the service" error={detail.error} onRetry={() => void detail.refetch()} />}
      {detail.data && (
        <fieldset className="flex flex-col gap-1">
          <legend className="text-fg-2">
            Entities of {detail.data.service.name}: tick the ones the override is about
          </legend>
          {entities.length === 0 && <p className="text-fg-2">This service has no processing, output or input service entities to name.</p>}
          {entities.map((e) => (
            <label key={e.entityId} className="inline-flex items-center gap-2">
              <input type="checkbox" checked={has(e.entityId)} onChange={() => { toggle(e) }} />
              {entityLabel(e)}
            </label>
          ))}
        </fieldset>
      )}
      <div>
        <p className="text-fg-2">Chosen ({selected.length})</p>
        {selected.length === 0 ? (
          <p className="text-fg-muted">Nothing chosen yet. Choose at least two entities of one device.</p>
        ) : (
          <ul aria-label="Chosen entities">
            {selected.map((s) => (
              <li key={s.entityId} className="flex items-center gap-2">
                {entityLabel(s)}
                <Button variant="ghost" className="px-1.5" aria-label={`Do not use ${s.name}`} onClick={() => { toggle(s) }}>
                  <Trash2 className="size-4" aria-hidden="true" />
                </Button>
              </li>
            ))}
          </ul>
        )}
        {!oneDevice && <p role="alert" className="text-state-warning">The entities are on different devices. An override of programmes is about one device.</p>}
      </div>
      {type === 'one_programme' && (
        <TextField
          label="Name of the service (optional)"
          value={serviceName}
          onChange={setServiceName}
          placeholder="automatic name"
          className="max-w-sm"
          hint="The service these entities make gets this name instead of the automatic one, everywhere it is shown. Edit or clear it later in the table above."
          error={nameProblem ?? fieldMessage(create.error, 'serviceName')}
        />
      )}
      {error !== null && (
        <p role="alert" className="text-state-alarm">
          {error}
        </p>
      )}
      <div>
        <Button
          variant="primary"
          disabled={selected.length < 2 || !oneDevice || nameProblem !== undefined || create.isPending}
          onClick={() => { create.mutate() }}
        >
          Add override
        </Button>
      </div>
    </section>
  )
}
