import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowDown, ArrowUp, Plus } from 'lucide-react'
import { useState } from 'react'
import {
  channelsQuery,
  deleteRule,
  haGroupsQuery,
  notifyKeys,
  orderRules,
  rulesQuery,
  testRule,
  updateRule,
  type NotificationRule,
} from '@/api/notifications'
import { useSession } from '@/api/session'
import { vdcmsQuery } from '@/api/vdcms'
import { Button } from '@/components/ui/Button'
import { ConfirmDialog } from '@/components/ui/ConfirmDialog'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { useToast } from '@/components/ui/Toast'
import { hasRole } from '@/domain/roles'
import { writeError } from './common'
import { RuleDialog } from './RuleDialog'
import { describeMatch, describeTiming } from './ruleForm'

export function RulesPanel({ onGoToChannels }: { onGoToChannels: () => void }) {
  const session = useSession()
  const canEdit = hasRole(session.role, 'engineer')
  const queryClient = useQueryClient()
  const toast = useToast()
  const rules = useQuery(rulesQuery)
  const channels = useQuery(channelsQuery)
  const vdcms = useQuery(vdcmsQuery())
  const groups = useQuery(haGroupsQuery)
  const [editing, setEditing] = useState<NotificationRule | 'new' | null>(null)
  const [deleting, setDeleting] = useState<NotificationRule | null>(null)
  const [testing, setTesting] = useState<string | null>(null)

  const refresh = () => queryClient.invalidateQueries({ queryKey: notifyKeys.rules })
  const move = useMutation({
    mutationFn: (ids: string[]) => orderRules(ids, session.csrfToken),
    onSuccess: refresh,
    onError: (e) => {
      toast.error(writeError(e, 'reorder the rules'))
    },
  })
  const toggle = useMutation({
    mutationFn: (r: NotificationRule) => updateRule(r.id, { enabled: !r.enabled }, session.csrfToken),
    onSuccess: async (r) => {
      await refresh()
      toast.success(`Rule “${r.name}” ${r.enabled ? 'enabled' : 'disabled'}.`)
    },
    onError: (e) => {
      toast.error(writeError(e, 'change the rule'))
    },
  })
  const remove = useMutation({
    mutationFn: (r: NotificationRule) => deleteRule(r.id, session.csrfToken),
    onSuccess: async (_, r) => {
      await refresh()
      toast.success(`Rule “${r.name}” deleted.`)
    },
    onError: (e) => {
      toast.error(writeError(e, 'delete the rule'))
      throw e
    },
  })

  async function runTest(r: NotificationRule) {
    setTesting(r.id)
    try {
      const { results } = await testRule(r.id, session.csrfToken)
      const failed = results.filter((x) => !x.ok)
      if (failed.length === 0) toast.success(`Test message sent through ${results.length} ${results.length === 1 ? 'channel' : 'channels'} of “${r.name}”.`)
      else toast.error(`Test of “${r.name}”: ${failed.map((x) => `${x.channelName || 'a channel'}: ${x.error ?? 'failed'}`).join('; ')}`)
      await queryClient.invalidateQueries({ queryKey: ['notify', 'deliveries'] })
    } catch (e) {
      toast.error(writeError(e, `test “${r.name}”`))
    } finally {
      setTesting(null)
    }
  }

  if (rules.isPending || channels.isPending) return <SkeletonRows label="Loading rules" rows={4} />
  if (rules.error) return <QueryError what="the rules" error={rules.error} onRetry={() => void rules.refetch()} />
  if (channels.error) return <QueryError what="the channels" error={channels.error} onRetry={() => void channels.refetch()} />

  const list = rules.data.items
  const channelList = channels.data.items
  const channelName = (id: string) => channelList.find((c) => c.id === id)?.name ?? 'deleted channel'
  const names = {
    vdcm: (id: string) => vdcms.data?.items.find((v) => v.id === id)?.name ?? id.slice(0, 8),
    haGroup: (id: string) => groups.data?.items.find((g) => g.id === id)?.name ?? id.slice(0, 8),
  }

  function swap(index: number, by: -1 | 1) {
    const ids = list.map((r) => r.id)
    const other = index + by
    const a = ids[index]
    const b = ids[other]
    if (a === undefined || b === undefined) return
    ids[index] = b
    ids[other] = a
    move.mutate(ids)
  }

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-3">
        <p className="min-w-0 flex-1 text-fg-2">
          Rules are checked in this order for every alarm. Alarms covered by a maintenance window or a silence are never sent; they appear in the delivery log as suppressed.
        </p>
        {canEdit && (
          <Button
            variant="primary"
            onClick={() => {
              setEditing('new')
            }}
          >
            <Plus className="size-4" aria-hidden="true" />
            New rule
          </Button>
        )}
      </div>

      {channelList.length === 0 && (
        <p role="status" className="rounded-chip border border-state-warning px-2 py-1.5">
          There are no channels, so no rule can notify anybody.{' '}
          <button type="button" onClick={onGoToChannels} className="text-accent underline-offset-2 hover:underline">
            Create a channel
          </button>
        </p>
      )}

      {list.length === 0 ? (
        <EmptyState
          title="No rules yet"
          description={
            canEdit
              ? 'Without a rule nobody is notified. A rule says which alarms go to which channels, how long to wait to group them and when to remind.'
              : 'An engineer has to create the first rule. Until then nobody is notified.'
          }
          action={
            canEdit && channelList.length > 0 ? (
              <Button
                variant="primary"
                onClick={() => {
                  setEditing('new')
                }}
              >
                New rule
              </Button>
            ) : undefined
          }
        />
      ) : (
        <ol aria-label="Notification rules in order" className="flex flex-col gap-2">
          {list.map((r, i) => {
            const missing = r.channelIds.filter((id) => !channelList.some((c) => c.id === id))
            const live = r.channelIds.filter((id) => channelList.find((c) => c.id === id)?.enabled === true)
            return (
              <li key={r.id} className="flex flex-wrap items-start gap-3 rounded-card border border-line bg-surface p-3">
                <span className="num w-6 shrink-0 pt-0.5 text-center text-fg-2" aria-label={`Position ${i + 1}`}>
                  {i + 1}
                </span>
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <h3 className="font-semibold">{r.name}</h3>
                    {!r.enabled && <span className="rounded-chip border border-line px-1.5 text-data text-fg-2">Disabled</span>}
                    {r.stopOnMatch && <span className="rounded-chip border border-line px-1.5 text-data text-fg-2">Stops here</span>}
                  </div>
                  <p className="mt-0.5">{describeMatch(r, names)}</p>
                  <p className="mt-0.5 text-fg-2">
                    To {r.channelIds.length > 0 ? r.channelIds.map(channelName).join(', ') : 'no channel'} · {describeTiming(r)}
                  </p>
                  {(live.length === 0 || missing.length > 0) && (
                    <p role="status" className="mt-1 text-state-warning">
                      {r.channelIds.length === 0 || missing.length === r.channelIds.length
                        ? 'This rule has no channel, so it notifies nobody.'
                        : live.length === 0
                          ? 'Every channel of this rule is disabled, so it notifies nobody.'
                          : 'A channel of this rule was deleted.'}
                    </p>
                  )}
                </div>
                {canEdit && (
                  <div className="flex flex-wrap items-center justify-end gap-1.5">
                    <Button aria-label={`Move ${r.name} up`} disabled={i === 0 || move.isPending} onClick={() => { swap(i, -1) }}>
                      <ArrowUp className="size-4" aria-hidden="true" />
                    </Button>
                    <Button aria-label={`Move ${r.name} down`} disabled={i === list.length - 1 || move.isPending} onClick={() => { swap(i, 1) }}>
                      <ArrowDown className="size-4" aria-hidden="true" />
                    </Button>
                    <Button
                      aria-label={`Send a test message through the channels of ${r.name}`}
                      disabled={testing === r.id || r.channelIds.length === 0}
                      onClick={() => {
                        void runTest(r)
                      }}
                    >
                      {testing === r.id ? 'Sending…' : 'Test'}
                    </Button>
                    <Button aria-label={`Edit ${r.name}`} onClick={() => { setEditing(r) }}>
                      Edit
                    </Button>
                    <Button aria-label={`${r.enabled ? 'Disable' : 'Enable'} ${r.name}`} disabled={toggle.isPending} onClick={() => { toggle.mutate(r) }}>
                      {r.enabled ? 'Disable' : 'Enable'}
                    </Button>
                    <Button variant="ghost" aria-label={`Delete ${r.name}`} onClick={() => { setDeleting(r) }}>
                      Delete
                    </Button>
                  </div>
                )}
              </li>
            )
          })}
        </ol>
      )}
      {!canEdit && list.length > 0 && <p className="text-fg-2">Rules are managed by engineers.</p>}

      {editing !== null && (
        <RuleDialog
          open
          onOpenChange={(open) => {
            if (!open) setEditing(null)
          }}
          rule={editing === 'new' ? undefined : editing}
          channels={channelList}
          onSaved={(saved) => {
            toast.success(`Rule “${saved.name}” saved.`)
          }}
        />
      )}
      <ConfirmDialog
        open={deleting !== null}
        onOpenChange={(open) => {
          if (!open) setDeleting(null)
        }}
        title={`Delete rule “${deleting?.name ?? ''}”?`}
        description="Alarms this rule matched are no longer sent by it. Reminders it scheduled stop. The delivery log keeps its history."
        confirmLabel="Delete rule"
        destructive
        onConfirm={async () => {
          if (deleting) await remove.mutateAsync(deleting)
        }}
      />
    </div>
  )
}
