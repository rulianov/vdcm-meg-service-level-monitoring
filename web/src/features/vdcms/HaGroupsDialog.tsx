import * as Dialog from '@radix-ui/react-dialog'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { AlertTriangle, Loader2, Plus, X } from 'lucide-react'
import { useId, useRef, useState, type SubmitEvent } from 'react'
import {
  confirmHaSuggestion,
  createHaGroup,
  deleteHaGroup,
  dismissHaSuggestion,
  HA_DISMISS_NOTE_MAX,
  haDismissedQuery,
  haGroupKeys,
  haGroupsQuery,
  haSuggestionsQuery,
  modeOf,
  restoreHaSuggestion,
  updateHaGroup,
  type HaGroup,
  type HaGroupCreateRequest,
  type HaDismissedSuggestion,
  type HaGroupUpdateRequest,
  type HaMemberRole,
  type HaMemberSpec,
  type HaSuggestion,
} from '@/api/haGroups'
import { notifyKeys } from '@/api/notifications'
import { useSession } from '@/api/session'
import { vdcmKeys, vdcmsQuery, type Vdcm } from '@/api/vdcms'
import { Button } from '@/components/ui/Button'
import { ConfirmDialog } from '@/components/ui/ConfirmDialog'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { useToast } from '@/components/ui/Toast'
import { HA_MODES, HA_MODE_HELP, HA_MODE_LABEL, type HaMode } from '@/domain/haMode'
import { hasRole } from '@/domain/roles'
import { HA_ROLE_LABEL, type HaGroupType } from '@/domain/vdcm'
import { cn } from '@/lib/cn'
import { formatDateTime } from '@/lib/format'
import { usePreferences } from '@/preferences/PreferencesProvider'
import { displayName } from './display'
import { control, TextField } from './fields'
import { groupTypeOfRole, haStateOf } from './ha'
import { HaModeBadge } from './HaModeBadge'
import { serverMessage } from './serverMessage'

/**
 * The operating mode of a pair as two radio options, each with its own line of help. Real radios underneath, so arrows,
 * Tab and screen readers work natively.
 */
export function HaModeField({ value, onChange, disabled }: { value: HaMode; onChange: (mode: HaMode) => void; disabled?: boolean }) {
  const name = useId()
  return (
    <fieldset className="flex min-w-0 flex-col gap-2" disabled={disabled}>
      <legend className="mb-1 font-medium">Operating mode</legend>
      {HA_MODES.map((mode) => (
        <div
          key={mode}
          className={cn(
            'flex items-start gap-2 rounded-card border px-3 py-2 has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-accent',
            value === mode ? 'border-accent bg-surface' : 'border-line',
            disabled && 'opacity-60',
          )}
        >
          <input
            id={`${name}-${mode}`}
            type="radio"
            name={name}
            value={mode}
            checked={value === mode}
            aria-describedby={`${name}-${mode}-help`}
            onChange={() => {
              onChange(mode)
            }}
            className="mt-1 size-4 accent-accent"
          />
          <div className="min-w-0">
            <label htmlFor={`${name}-${mode}`} className="font-medium">
              {HA_MODE_LABEL[mode]}
            </label>
            <p className="text-data text-fg-2" id={`${name}-${mode}-help`}>
              {HA_MODE_HELP[mode]}
            </p>
          </div>
        </div>
      ))}
    </fieldset>
  )
}

const TYPE_LABEL = { pair: 'Pair (1:1)', pool: 'Pool (N:M)' } as const

/** The two role words of each group type, in the order the member editor offers them. */
const ROLES_OF: Record<HaGroupType, readonly HaMemberRole[]> = {
  pair: ['main', 'backup'],
  pool: ['member', 'spare'],
}

const JOIN_SPLIT_WARNING =
  'Changing the devices of a group can join or split services: the services that pass through the two devices of a pair can be joined by name, and the services of a device that leaves the group are separated again.'

function membersText(g: HaGroup): string {
  return g.members.length === 0 ? 'no devices' : g.members.map((m) => `${m.name} (${m.role})`).join(', ')
}

/** "MUX 01 + MUX 02": the name proposed for a group made of these devices (main or member first). */
function proposeName(names: readonly string[]): string {
  return names.join(' + ')
}

/** What the group form starts with: from "Make a pair with…", a declared role, a detected suggestion or the New buttons. */
export interface GroupPrefill {
  name?: string
  type?: HaGroupType
  members?: HaMemberSpec[]
}

/** Where the dialog opens. */
export type GroupsIntent = { kind: 'list' } | { kind: 'create'; prefill?: GroupPrefill } | { kind: 'edit'; groupId: string }

type View = GroupsIntent

interface HaGroupsDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  /** The view to open on; the list when absent. The dialog is mounted for one opening, like the other forms. */
  intent?: GroupsIntent
}

/**
 * HA groups: the only place where the members of a pair or pool are edited. The list shows the groups with their
 * warnings, what the monitor detected from the devices (to confirm), and the pairs declared by a device role only (to
 * turn into a group). The form creates and edits a pair or a pool, with a member editor, and deletes a group.
 */
export function HaGroupsDialog({ open, onOpenChange, intent = { kind: 'list' } }: HaGroupsDialogProps) {
  const [view, setView] = useState<View>(intent)
  const contentRef = useRef<HTMLDivElement>(null)
  const toList = () => {
    setView({ kind: 'list' })
  }
  const title = view.kind === 'create' ? `New HA ${view.prefill?.type ?? 'pair'}` : view.kind === 'edit' ? 'Edit HA group' : 'HA groups'
  return (
    <Dialog.Root
      open={open}
      onOpenChange={(next) => {
        if (!next) toList()
        onOpenChange(next)
      }}
    >
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-40 bg-scrim data-[state=open]:animate-[fade-in_150ms_ease-out]" />
        <Dialog.Content
          ref={contentRef}
          onInteractOutside={(event) => {
            event.preventDefault()
          }}
          className="fixed top-1/2 left-1/2 z-50 flex max-h-[calc(100dvh-2rem)] w-[min(44rem,calc(100vw-2rem))] -translate-x-1/2 -translate-y-1/2 flex-col rounded-card border border-line bg-raised text-fg shadow-raised data-[state=open]:animate-[fade-in_150ms_ease-out]"
        >
          {view.kind === 'edit' ? (
            <EditById groupId={view.groupId} onDone={toList} />
          ) : (
            <>
              <DialogHeader title={title} view={view} />
              {view.kind === 'list' ? (
                <GroupList
                  onCreate={(prefill) => {
                    setView({ kind: 'create', prefill })
                  }}
                  onEdit={(group) => {
                    setView({ kind: 'edit', groupId: group.id })
                  }}
                />
              ) : (
                <GroupForm key="create" group={undefined} prefill={view.prefill} onDone={toList} />
              )}
            </>
          )}
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}

function DialogHeader({ title, view }: { title: string; view: View }) {
  return (
    <header className="flex items-start gap-3 border-b border-line px-4 py-3">
      <div className="min-w-0 flex-1">
        <Dialog.Title className="text-title font-semibold">{title}</Dialog.Title>
        <Dialog.Description className="mt-0.5 text-fg-2">
          {view.kind === 'list'
            ? 'Devices that back each other up: a pair (1:1) or a pool (N:M). This is the only place where the devices of a group are changed.'
            : 'The mode decides what the monitor calls normal: with Active / Active, a backup that carries the service is not a warning.'}
        </Dialog.Description>
      </div>
      <Dialog.Close aria-label="Close" className="rounded-chip p-1 text-fg-2 hover:bg-surface hover:text-fg">
        <X className="size-4" aria-hidden="true" />
      </Dialog.Close>
    </header>
  )
}

/** The edit view of one group, looked up by id so that it also opens from a device. */
function EditById({ groupId, onDone }: { groupId: string; onDone: () => void }) {
  const query = useQuery(haGroupsQuery)
  const group = query.data?.items.find((g) => g.id === groupId)
  return (
    <>
      <DialogHeader title={group ? `Edit ${group.name}` : 'Edit HA group'} view={{ kind: 'edit', groupId }} />
      {query.isPending ? (
        <div className="px-4 py-3">
          <SkeletonRows rows={3} label="Loading the HA group" />
        </div>
      ) : query.isError ? (
        <div className="px-4 py-3">
          <QueryError what="the HA group" error={query.error} onRetry={() => void query.refetch()} />
        </div>
      ) : group === undefined ? (
        <div className="flex flex-col gap-3 px-4 py-3">
          <p>This HA group no longer exists.</p>
          <div>
            <Button onClick={onDone}>Back</Button>
          </div>
        </div>
      ) : (
        <GroupForm key={group.id} group={group} prefill={undefined} onDone={onDone} />
      )}
    </>
  )
}

function useInvalidateGroups() {
  const queryClient = useQueryClient()
  return () => {
    void queryClient.invalidateQueries({ queryKey: haGroupKeys.all })
    void queryClient.invalidateQueries({ queryKey: vdcmKeys.all })
    void queryClient.invalidateQueries({ queryKey: notifyKeys.haGroups })
  }
}

function GroupWarnings({ group }: { group: HaGroup }) {
  const all = [...(group.warnings ?? [])]
  if (group.warning !== undefined && !all.includes(group.warning)) all.push(group.warning)
  if (all.length === 0) return null
  return (
    <ul aria-label={`Warnings of ${group.name}`} className="flex flex-col gap-1">
      {all.map((w) => (
        <li key={w} className="flex items-start gap-1.5 rounded-chip border border-state-warning px-2 py-1">
          <AlertTriangle className="mt-0.5 size-4 shrink-0 text-state-warning" aria-hidden="true" />
          <span>{w}</span>
        </li>
      ))}
    </ul>
  )
}

interface DeclaredRow {
  key: string
  /** The suggestion the row comes from (it can be dismissed); a lone declared device has none. */
  suggestion?: HaSuggestion
  type: HaGroupType
  members: { vdcmId: string; name: string; role: HaMemberRole }[]
}

/**
 * Devices that declare a role but are in no group (implicit pairs). A `declared_roles` suggestion groups them with the
 * partner the monitor found; a declared device that no suggestion covers is a row of its own.
 */
function declaredRows(devices: Vdcm[], suggestions: HaSuggestion[]): DeclaredRow[] {
  const byId = new Map(devices.map((v) => [v.id, v]))
  const rows: DeclaredRow[] = []
  const covered = new Set<string>()
  for (const s of suggestions) {
    if (!s.reasons.includes('declared_roles')) continue
    rows.push({
      key: `s-${s.id}`,
      suggestion: s,
      type: s.type,
      members: s.members.map((m, i) => {
        const declared = byId.get(m.vdcmId)?.ha.role
        const role =
          m.role !== undefined && m.role !== ''
            ? m.role
            : declared !== undefined && declared !== 'standalone'
              ? declared
              : (ROLES_OF[s.type][i === 0 ? 0 : 1] ?? 'main')
        covered.add(m.vdcmId)
        return { vdcmId: m.vdcmId, name: m.name, role }
      }),
    })
  }
  for (const v of devices) {
    if (haStateOf(v.ha) !== 'declared' || covered.has(v.id)) continue
    const role = v.ha.role === 'standalone' ? 'main' : v.ha.role
    rows.push({
      key: `d-${v.id}`,
      type: groupTypeOfRole(role),
      members: [{ vdcmId: v.id, name: displayName(v), role }],
    })
  }
  return rows
}

function GroupList({ onCreate, onEdit }: { onCreate: (prefill?: GroupPrefill) => void; onEdit: (g: HaGroup) => void }) {
  const session = useSession()
  const canEdit = hasRole(session.role, 'engineer')
  const toast = useToast()
  const invalidate = useInvalidateGroups()
  const query = useQuery(haGroupsQuery)
  // The suggestions are the engineers' (GET /ha-groups/suggestions needs the role); the devices tell who declared a role.
  const suggestionsQuery = useQuery({
    ...haSuggestionsQuery,
    enabled: canEdit,
  })
  const devices = useQuery(vdcmsQuery({}))
  const suggestions = suggestionsQuery.data?.items ?? []
  // Shared outputs alone never make a suggestion (two setups fed by the same sources share them too): a device report
  // (backup_role) is what is detected; the evidence lines show the shared outputs next to it.
  const detected = suggestions.filter((s) => s.reasons.includes('backup_role'))
  const declared = declaredRows(devices.data?.items ?? [], suggestions)
  const dismissedQuery = useQuery({ ...haDismissedQuery, enabled: canEdit })
  const dismissed = dismissedQuery.data?.items ?? []
  const [dismissing, setDismissing] = useState<{
    id: string
    label: string
  } | null>(null)
  const [note, setNote] = useState('')
  const dismiss = useMutation({
    mutationFn: (v: { id: string; note: string }) => dismissHaSuggestion(v.id, v.note, session.csrfToken),
    onSuccess: () => {
      invalidate()
    },
    onError: (error) => {
      toast.error(serverMessage(error, 'dismiss the suggestion'))
    },
  })
  const restore = useMutation({
    mutationFn: (id: string) => restoreHaSuggestion(id, session.csrfToken),
    onSuccess: () => {
      invalidate()
      toast.success('Restored. The monitor may propose these devices again.')
    },
    onError: (error) => {
      toast.error(serverMessage(error, 'restore the suggestion'))
    },
  })
  const askDismiss = (s: HaSuggestion) => {
    setNote('')
    setDismissing({
      id: s.id,
      label: proposeName(s.members.map((m) => m.name)),
    })
  }
  const accept = useMutation({
    mutationFn: (g: HaGroup) => updateHaGroup(g.id, { mode: 'active_active' }, session.csrfToken),
    onSuccess: (saved) => {
      invalidate()
      toast.success(`${saved.name} now runs Active / Active.`)
    },
    onError: (error) => {
      toast.error(serverMessage(error, 'change the mode'))
    },
  })
  const confirm = useMutation({
    mutationFn: (s: HaSuggestion) => confirmHaSuggestion(s.id, { name: proposeName(s.members.map((m) => m.name)) }, session.csrfToken),
    onSuccess: (saved) => {
      invalidate()
      toast.success(`Confirmed ${saved.name}.`)
    },
    onError: (error) => {
      toast.error(serverMessage(error, 'confirm the group'))
    },
  })
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 py-3">
      {canEdit && (
        <div className="flex flex-wrap gap-2">
          <Button
            onClick={() => {
              onCreate({ type: 'pair' })
            }}
          >
            <Plus className="size-4" aria-hidden="true" />
            New pair
          </Button>
          <Button
            onClick={() => {
              onCreate({ type: 'pool' })
            }}
          >
            <Plus className="size-4" aria-hidden="true" />
            New pool
          </Button>
        </div>
      )}
      {query.isPending ? (
        <SkeletonRows rows={3} label="Loading HA groups" />
      ) : query.isError ? (
        <QueryError what="the HA groups" error={query.error} onRetry={() => void query.refetch()} />
      ) : query.data.items.length === 0 ? (
        <EmptyState
          title="No HA groups"
          description="Devices that back each other up are put in a group so that the monitor knows which one is the standby."
          className="py-6"
        />
      ) : (
        <ul aria-label="HA groups" className="flex flex-col divide-y divide-line rounded-card border border-line">
          {query.data.items.map((g) => (
            <li key={g.id} className="flex flex-col gap-1 px-3 py-2">
              <div className="flex flex-wrap items-center gap-2">
                <span className="font-semibold">{g.name}</span>
                <span className="rounded-chip border border-line px-1.5 py-px text-data text-fg-2">{TYPE_LABEL[g.type]}</span>
                {g.type === 'pair' &&
                  (modeOf(g) === 'active_active' ? (
                    <HaModeBadge />
                  ) : (
                    <span className="text-data text-fg-2">{HA_MODE_LABEL.active_standby}</span>
                  ))}
                {canEdit && (
                  <Button
                    className="ml-auto"
                    aria-label={`Edit ${g.name}`}
                    onClick={() => {
                      onEdit(g)
                    }}
                  >
                    Edit
                  </Button>
                )}
              </div>
              <p className="text-data text-fg-2">{membersText(g)}</p>
              <GroupWarnings group={g} />
              {g.modeHint === 'active_active' && (
                <p role="status" className="flex flex-wrap items-center gap-2 rounded-chip border border-state-warning px-2 py-1">
                  <span>
                    {g.modeHintReason ?? 'Both devices look active.'} Is this pair {HA_MODE_LABEL.active_active}? The monitor does not
                    change the mode by itself.
                  </span>
                  {canEdit && (
                    <Button
                      onClick={() => {
                        accept.mutate(g)
                      }}
                      disabled={accept.isPending}
                      aria-label={`Set ${g.name} to Active / Active`}
                    >
                      Set Active / Active
                    </Button>
                  )}
                </p>
              )}
            </li>
          ))}
        </ul>
      )}

      {detected.length > 0 && (
        <section aria-labelledby="ha-detected" className="flex flex-col gap-2">
          <h3 id="ha-detected" className="font-semibold">
            Detected, not confirmed
          </h3>
          <p className="text-data text-fg-2">
            The monitor found these from what the devices report. Nothing is a group until you confirm it, and confirming can join services
            by name.
          </p>
          <ul aria-label="Detected groups" className="flex flex-col divide-y divide-line rounded-card border border-line">
            {detected.map((s) => {
              const label = proposeName(s.members.map((m) => m.name))
              return (
                <li key={s.id} className="flex flex-col gap-1 px-3 py-2">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="font-semibold">{label}</span>
                    <span className="rounded-chip border border-line px-1.5 py-px text-data text-fg-2">{TYPE_LABEL[s.type]}</span>
                    {canEdit && (
                      <Button
                        className="ml-auto"
                        aria-label={`Confirm ${label}`}
                        disabled={confirm.isPending}
                        onClick={() => {
                          confirm.mutate(s)
                        }}
                      >
                        Confirm
                      </Button>
                    )}
                    {canEdit && (
                      <Button
                        aria-label={`Not a pair: ${label}`}
                        disabled={confirm.isPending}
                        onClick={() => {
                          askDismiss(s)
                        }}
                      >
                        Not a pair
                      </Button>
                    )}
                  </div>
                  <p className="text-data text-fg-2">{s.members.map((m) => (m.role ? `${m.name} (${m.role})` : m.name)).join(', ')}</p>
                  <ul aria-label={`Evidence for ${label}`} className="list-disc pl-5 text-data text-fg-2">
                    {s.detail.map((d) => (
                      <li key={d}>{d}</li>
                    ))}
                  </ul>
                </li>
              )
            })}
          </ul>
        </section>
      )}

      {declared.length > 0 && (
        <section aria-labelledby="ha-declared" className="flex flex-col gap-2">
          <h3 id="ha-declared" className="font-semibold">
            Declared, not confirmed
          </h3>
          <p className="text-data text-fg-2">
            These devices carry an HA role but are in no group. The name, the mode, notifications and joining services by name only work for
            a group.
          </p>
          <ul aria-label="Declared groups" className="flex flex-col divide-y divide-line rounded-card border border-line">
            {declared.map((row) => {
              const label = proposeName(row.members.map((m) => m.name))
              return (
                <li key={row.key} className="flex flex-wrap items-center gap-2 px-3 py-2">
                  <span>{row.members.map((m) => `${m.name} (${m.role})`).join(', ')}</span>
                  {canEdit && (
                    <Button
                      className="ml-auto"
                      aria-label={`Make a group: ${label}`}
                      onClick={() => {
                        onCreate({
                          name: label,
                          type: row.type,
                          members: row.members.map((m) => ({
                            vdcmId: m.vdcmId,
                            role: m.role,
                          })),
                        })
                      }}
                    >
                      Make a group
                    </Button>
                  )}
                  {canEdit && row.suggestion !== undefined && (
                    <Button
                      aria-label={`Not a pair: ${label}`}
                      onClick={() => {
                        if (row.suggestion !== undefined) askDismiss(row.suggestion)
                      }}
                    >
                      Not a pair
                    </Button>
                  )}
                </li>
              )
            })}
          </ul>
        </section>
      )}

      {canEdit && dismissed.length > 0 && (
        <DismissedList
          items={dismissed}
          onRestore={(id) => {
            restore.mutate(id)
          }}
          pending={restore.isPending}
        />
      )}

      <ConfirmDialog
        open={dismissing !== null}
        onOpenChange={(next) => {
          if (!next) setDismissing(null)
        }}
        title={`Not a pair: ${dismissing?.label ?? ''}?`}
        description={
          <div className="flex flex-col gap-3">
            <p>
              The monitor stops proposing these devices as an HA group, even if they keep sharing the same sources and their evidence
              changes. Nothing else changes: no group is made, no services are joined or split. You can undo it under Dismissed suggestions.
            </p>
            <TextField
              label="Note (optional)"
              value={note}
              onChange={setNote}
              placeholder="For example: two sites, same sources"
              hint="Kept with the dismissal and in the audit log."
            />
          </div>
        }
        confirmLabel="Dismiss suggestion"
        onConfirm={() => {
          if (dismissing === null) return
          if (note.length > HA_DISMISS_NOTE_MAX) {
            toast.error(`The note is at most ${String(HA_DISMISS_NOTE_MAX)} characters.`)
            throw new Error('note too long')
          }
          return dismiss.mutateAsync({ id: dismissing.id, note }).then(() => {
            toast.success(`Dismissed ${dismissing.label}. It is not proposed again.`)
          })
        }}
      />
    </div>
  )
}

/** Suggestions an engineer dismissed: collapsed, each with the note and an Undo that lets the monitor propose it again. */
function DismissedList({
  items,
  onRestore,
  pending,
}: {
  items: HaDismissedSuggestion[]
  onRestore: (id: string) => void
  pending: boolean
}) {
  const { preferences } = usePreferences()
  return (
    <details className="group rounded-card border border-line">
      <summary className="cursor-pointer px-3 py-2 font-semibold focus-visible:outline-2 focus-visible:outline-accent">
        Dismissed suggestions ({items.length})
      </summary>
      <div className="flex flex-col gap-2 border-t border-line px-3 py-2">
        <p className="text-data text-fg-2">Marked “Not a pair”. The monitor does not propose these again until you undo it.</p>
        <ul aria-label="Dismissed suggestions" className="flex flex-col divide-y divide-line">
          {items.map((d) => {
            const label = proposeName(d.members.map((m) => m.name))
            return (
              <li key={d.id} className="flex flex-wrap items-center gap-2 py-2">
                <div className="flex min-w-0 flex-1 flex-col gap-0.5">
                  <span className="font-medium">{label}</span>
                  <span className="text-data text-fg-2">
                    {d.dismissedBy !== '' ? `${d.dismissedBy}, ` : ''}
                    <time dateTime={d.dismissedAt}>{formatDateTime(new Date(d.dismissedAt), preferences.timeZone)}</time>
                  </span>
                  {d.note !== '' && <span className="text-data text-fg-2">{d.note}</span>}
                </div>
                <Button
                  aria-label={`Undo: ${label}`}
                  disabled={pending}
                  onClick={() => {
                    onRestore(d.id)
                  }}
                >
                  Undo
                </Button>
              </li>
            )
          })}
        </ul>
      </div>
    </details>
  )
}

// ---- member editor ------------------------------------------------------------------------------------------------

const sameMembers = (a: readonly HaMemberSpec[], b: readonly HaMemberSpec[]) =>
  a.length === b.length && a.every((m) => b.find((x) => x.vdcmId === m.vdcmId)?.role === m.role)

/** What stops the member list from being saved; empty when it is fine. */
export function memberIssues(type: HaGroupType, members: readonly HaMemberSpec[], creating: boolean): string[] {
  const count = (role: HaMemberRole) => members.filter((m) => m.role === role).length
  const issues: string[] = []
  if (type === 'pair') {
    if (count('main') > 1) issues.push('A pair has one main device.')
    if (count('backup') > 1) issues.push('A pair has one backup device.')
    if (creating && (count('main') === 0 || count('backup') === 0)) issues.push('A pair needs a main and a backup device.')
    if (!creating && members.length === 0) issues.push('A pair needs at least one device. To remove the pair, delete the group.')
  } else if (count('member') === 0) {
    issues.push('A pool needs at least one member.')
  }
  return issues
}

interface MemberEditorProps {
  type: HaGroupType
  members: HaMemberSpec[]
  onChange: (members: HaMemberSpec[]) => void
  devices: Vdcm[]
  /** Names from the stored group, for a member the device list does not carry. */
  knownNames: Record<string, string>
}

function MemberEditor({ type, members, onChange, devices, knownNames }: MemberEditorProps) {
  const roles = ROLES_OF[type]
  const byId = new Map(devices.map((v) => [v.id, v]))
  const nameOf = (id: string) => {
    const v = byId.get(id)
    return v ? displayName(v) : (knownNames[id] ?? id)
  }
  const inGroup = new Set(members.map((m) => m.vdcmId))
  // Devices that are in no group, which includes a device that only declares a role.
  const free = devices.filter((v) => v.ha.groupId === null && !inGroup.has(v.id))
  const vacant = type === 'pair' ? roles.filter((r) => !members.some((m) => m.role === r)) : roles
  const [pick, setPick] = useState('')
  const [addRole, setAddRole] = useState<HaMemberRole | ''>('')
  const role: HaMemberRole = addRole !== '' && vacant.includes(addRole) ? addRole : (vacant[0] ?? roles[0] ?? 'main')

  function add() {
    if (pick === '' || vacant.length === 0) return
    onChange([...members, { vdcmId: pick, role }])
    setPick('')
    setAddRole('')
  }

  const swap = () => {
    onChange(
      members.map((m) => ({
        ...m,
        role: m.role === 'main' ? 'backup' : 'main',
      })),
    )
  }
  const setRole = (id: string, next: HaMemberRole) => {
    onChange(members.map((m) => (m.vdcmId === id ? { ...m, role: next } : m)))
  }
  const remove = (id: string) => {
    onChange(members.filter((m) => m.vdcmId !== id))
  }

  // A device that declares another role than the one it gets here: say so, the declared role is replaced.
  const announcements = members.flatMap((m) => {
    const v = byId.get(m.vdcmId)
    if (!v || haStateOf(v.ha) !== 'declared' || v.ha.role === m.role) return []
    return [
      `${nameOf(m.vdcmId)} is declared ${HA_ROLE_LABEL[v.ha.role]}; in this group it is ${HA_ROLE_LABEL[m.role]}. The declared role is replaced.`,
    ]
  })

  const rowClass = 'flex flex-wrap items-center gap-2 px-3 py-1.5'
  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="font-medium">Devices</h3>
        {type === 'pair' && (
          <Button className="ml-auto" onClick={swap} disabled={members.length === 0}>
            Swap main and backup
          </Button>
        )}
      </div>
      <ul aria-label="Members" className="flex flex-col divide-y divide-line rounded-card border border-line">
        {type === 'pair'
          ? roles.map((r) => {
              const m = members.find((x) => x.role === r)
              return (
                <li key={r} className={rowClass}>
                  <span className="w-16 font-medium">{HA_ROLE_LABEL[r]}</span>
                  {m ? (
                    <>
                      <span>{nameOf(m.vdcmId)}</span>
                      <Button
                        className="ml-auto"
                        aria-label={`Remove ${nameOf(m.vdcmId)}`}
                        onClick={() => {
                          remove(m.vdcmId)
                        }}
                      >
                        Remove
                      </Button>
                    </>
                  ) : (
                    <span className="text-fg-2">empty</span>
                  )}
                </li>
              )
            })
          : members.length === 0
            ? [
                <li key="none" className={cn(rowClass, 'text-fg-2')}>
                  No devices yet.
                </li>,
              ]
            : members.map((m) => (
                <li key={m.vdcmId} className={rowClass}>
                  <span className="min-w-0 flex-1">{nameOf(m.vdcmId)}</span>
                  <select
                    aria-label={`Role of ${nameOf(m.vdcmId)}`}
                    value={m.role}
                    onChange={(e) => {
                      setRole(m.vdcmId, e.target.value as HaMemberRole)
                    }}
                    className={cn(control, 'w-auto')}
                  >
                    {roles.map((r) => (
                      <option key={r} value={r}>
                        {HA_ROLE_LABEL[r]}
                      </option>
                    ))}
                  </select>
                  <Button
                    aria-label={`Remove ${nameOf(m.vdcmId)}`}
                    onClick={() => {
                      remove(m.vdcmId)
                    }}
                  >
                    Remove
                  </Button>
                </li>
              ))}
      </ul>
      {type === 'pool' && members.length > 0 && !members.some((m) => m.role === 'spare') && (
        <p className="text-data text-fg-2">This pool has no spare: nothing can take over when a member fails.</p>
      )}
      {announcements.map((a) => (
        <p key={a} role="status" className="rounded-chip border border-state-warning px-2 py-1">
          {a}
        </p>
      ))}
      <div className="grid grid-cols-1 items-end gap-2 sm:grid-cols-[1fr_auto_auto]">
        <label className="flex min-w-0 flex-col gap-1">
          <span className="font-medium">Add a device</span>
          <select
            value={pick}
            onChange={(e) => {
              setPick(e.target.value)
            }}
            className={control}
          >
            <option value="">Choose a device</option>
            {free.map((v) => (
              <option key={v.id} value={v.id}>
                {displayName(v)}
              </option>
            ))}
          </select>
        </label>
        <label className="flex flex-col gap-1">
          <span className="font-medium">Role of the added device</span>
          <select
            value={role}
            disabled={vacant.length === 0}
            onChange={(e) => {
              setAddRole(e.target.value as HaMemberRole)
            }}
            className={control}
          >
            {(vacant.length === 0 ? roles : vacant).map((r) => (
              <option key={r} value={r}>
                {HA_ROLE_LABEL[r]}
              </option>
            ))}
          </select>
        </label>
        <Button onClick={add} disabled={pick === '' || vacant.length === 0}>
          Add
        </Button>
      </div>
      {type === 'pair' && vacant.length === 0 && (
        <p className="text-data text-fg-2">A pair has one main and one backup. Remove one to add another device.</p>
      )}
      {free.length === 0 && <p className="text-data text-fg-2">Only devices that are in no group can be added: none available.</p>}
    </div>
  )
}

// ---- form ---------------------------------------------------------------------------------------------------------

interface GroupFormProps {
  group: HaGroup | undefined
  prefill: GroupPrefill | undefined
  onDone: () => void
}

function GroupForm({ group, prefill, onDone }: GroupFormProps) {
  const session = useSession()
  const toast = useToast()
  const invalidate = useInvalidateGroups()
  const editing = group !== undefined
  const type: HaGroupType = group?.type ?? prefill?.type ?? 'pair'
  const isPair = type === 'pair'
  const initialMembers: HaMemberSpec[] = group
    ? group.members.filter((m) => m.role !== 'standalone').map((m) => ({ vdcmId: m.vdcmId, role: m.role as HaMemberRole }))
    : (prefill?.members ?? [])
  const [members, setMembers] = useState<HaMemberSpec[]>(initialMembers)
  const [typedName, setTypedName] = useState<string | undefined>(group?.name)
  const [mode, setMode] = useState<HaMode>(group ? modeOf(group) : 'active_standby')
  const [problem, setProblem] = useState<string | undefined>(undefined)
  const [nameError, setNameError] = useState<string | undefined>(undefined)
  const [deleteOpen, setDeleteOpen] = useState(false)
  const devices = useQuery(vdcmsQuery({}))
  const all = devices.data?.items ?? []
  const knownNames = Object.fromEntries((group?.members ?? []).map((m) => [m.vdcmId, m.name]))
  const nameOf = (id: string) => {
    const v = all.find((x) => x.id === id)
    return v ? displayName(v) : (knownNames[id] ?? id)
  }
  const ordered = [...members].sort((a, b) => ROLES_OF[type].indexOf(a.role) - ROLES_OF[type].indexOf(b.role))
  // Until the operator types a name, the proposal follows the members; a prefilled name (a declared pair) is the start.
  const name =
    typedName ??
    (prefill?.name !== undefined && sameMembers(members, prefill.members ?? [])
      ? prefill.name
      : proposeName(ordered.map((m) => nameOf(m.vdcmId))))

  const membersChanged = !sameMembers(members, initialMembers)
  const issues = !editing || membersChanged ? memberIssues(type, members, !editing) : []
  const nameChanged = editing && name.trim() !== group.name
  const modeChanged = editing && isPair && mode !== modeOf(group)
  const unchanged = editing && !nameChanged && !modeChanged && !membersChanged

  const save = useMutation({
    mutationFn: () => {
      if (group) {
        const body: HaGroupUpdateRequest = {}
        if (nameChanged) body.name = name.trim()
        if (modeChanged) body.mode = mode
        if (membersChanged) body.members = members
        return updateHaGroup(group.id, body, session.csrfToken)
      }
      const body: HaGroupCreateRequest = {
        name: name.trim(),
        type,
        ...(isPair && { mode }),
        members,
      }
      return createHaGroup(body, session.csrfToken)
    },
    onSuccess: (saved) => {
      invalidate()
      toast.success(editing ? `Saved ${saved.name}.` : `Created ${type} ${saved.name}.`)
      onDone()
    },
    onError: (error) => {
      setProblem(serverMessage(error, 'save the HA group'))
    },
  })

  const remove = useMutation({
    mutationFn: (g: HaGroup) => deleteHaGroup(g.id, session.csrfToken),
    onSuccess: (_void, g) => {
      invalidate()
      toast.success(`Deleted ${g.name}. Its devices are standalone now.`)
      onDone()
    },
    onError: (error) => {
      toast.error(serverMessage(error, 'delete the HA group'))
    },
  })

  function onSubmit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault()
    if (save.isPending) return
    setProblem(undefined)
    if (name.trim() === '') {
      setNameError('Give the group a name')
      return
    }
    setNameError(undefined)
    if (unchanged || issues.length > 0) return
    save.mutate()
  }

  return (
    <>
      <form noValidate onSubmit={onSubmit} className="flex min-h-0 flex-1 flex-col">
        <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 py-3">
          {group && <GroupWarnings group={group} />}
          <TextField
            label="Name"
            value={name}
            onChange={(v) => {
              setTypedName(v)
            }}
            error={nameError}
            required
            hint={`${TYPE_LABEL[type]}.`}
          />
          <MemberEditor type={type} members={members} onChange={setMembers} devices={all} knownNames={knownNames} />
          {issues.length > 0 && (
            <ul aria-label="Problems with the devices" className="flex flex-col gap-1">
              {issues.map((i) => (
                <li key={i} className="text-data text-state-alarm">
                  {i}
                </li>
              ))}
            </ul>
          )}
          {isPair ? (
            <HaModeField value={mode} onChange={setMode} />
          ) : (
            <p className="text-fg-2">A pool has no operating mode: its spares are standby and its behaviour does not change.</p>
          )}
          {(!editing || membersChanged) && members.length > 0 && (
            <p role="status" className="flex items-start gap-1.5 rounded-chip border border-state-warning px-2 py-1">
              <AlertTriangle className="mt-0.5 size-4 shrink-0 text-state-warning" aria-hidden="true" />
              <span>{JOIN_SPLIT_WARNING}</span>
            </p>
          )}
          {problem !== undefined && (
            <p role="alert" className="rounded-chip border border-state-alarm px-2 py-1 text-state-alarm">
              {problem}
            </p>
          )}
        </div>
        <footer className="flex items-center justify-end gap-2 border-t border-line px-4 py-3">
          {group && (
            <Button
              variant="danger"
              className="mr-auto"
              disabled={save.isPending}
              onClick={() => {
                setDeleteOpen(true)
              }}
            >
              Delete group
            </Button>
          )}
          <Button onClick={onDone} disabled={save.isPending}>
            Back
          </Button>
          <Button variant="primary" type="submit" disabled={save.isPending || unchanged || issues.length > 0}>
            {save.isPending && <Loader2 className="size-4 animate-spin motion-reduce:animate-none" aria-hidden="true" />}
            {editing ? 'Save' : `Create ${type}`}
          </Button>
        </footer>
      </form>
      {group && (
        <ConfirmDialog
          open={deleteOpen}
          onOpenChange={setDeleteOpen}
          title={`Delete ${group.name}?`}
          description={
            <>
              <p>The devices become standalone.</p>
              {group.type === 'pair' && <p className="mt-1">Services of this pair that were joined by name are separated again.</p>}
            </>
          }
          confirmLabel="Delete group"
          destructive
          onConfirm={() => remove.mutateAsync(group).then(() => undefined)}
        />
      )}
    </>
  )
}
