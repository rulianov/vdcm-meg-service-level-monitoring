import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { KeyRound, Plus } from 'lucide-react'
import { Fragment, useState } from 'react'
import {
  CHANNEL_TYPE_LABEL,
  channelsQuery,
  deleteChannel,
  notifyKeys,
  testChannel,
  updateChannel,
  type Channel,
  type TestResult,
} from '@/api/notifications'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { ConfirmDialog } from '@/components/ui/ConfirmDialog'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { useToast } from '@/components/ui/Toast'
import { hasRole } from '@/domain/roles'
import { cn } from '@/lib/cn'
import { writeError } from './common'
import { ChannelDialog } from './ChannelDialog'
import { SecretExpiryBanner, TestResultPanel } from './ChannelStatus'
import { secretExpiry } from './secretExpiry'

/** Where a channel sends to, in a few words and without any secret. */
export function channelTarget(c: Channel): string {
  const cfg = c.config
  switch (c.type) {
    case 'email':
      if (cfg.transport === 'graph') return `Microsoft 365 as ${cfg.from ?? '?'} → ${(cfg.to ?? []).join(', ')}`
      return `${cfg.host ?? '?'}:${cfg.port ?? '?'} → ${(cfg.to ?? []).join(', ')}`
    case 'telegram':
      return `Chat ${cfg.chatId ?? '?'}`
    case 'webhook':
      return cfg.url ?? '?'
    case 'slack':
    case 'teams':
      return c.secretsSet.webhookUrl === true ? 'Incoming webhook' : 'No webhook URL'
  }
}

/** The type column: an email channel says which transport it uses. */
const typeLabel = (c: Channel) => (c.type === 'email' && c.config.transport === 'graph' ? 'Email (Microsoft 365 / Exchange Online)' : CHANNEL_TYPE_LABEL[c.type])

const SECRET_LABEL: Record<string, string> = { password: 'password', clientSecret: 'client secret', webhookUrl: 'webhook URL', botToken: 'bot token', hmacSecret: 'signing secret', headers: 'headers' }

/** Which secrets are set, by name; never a value. */
function SecretsCell({ channel }: { channel: Channel }) {
  const names = Object.entries(channel.secretsSet)
    .filter(([key, on]) => on && key !== 'unreadable')
    .map(([key]) => SECRET_LABEL[key] ?? key)
  if (channel.secretsSet.unreadable === true) {
    return <span className="text-state-warning">Cannot be read with this master key</span>
  }
  if (names.length === 0) return <span className="text-fg-2">none</span>
  return (
    <span className="inline-flex items-center gap-1">
      <KeyRound className="size-3.5 text-fg-2" aria-hidden="true" />
      {names.join(', ')} set
    </span>
  )
}

export function ChannelsPanel() {
  const session = useSession()
  const canEdit = hasRole(session.role, 'engineer')
  const queryClient = useQueryClient()
  const toast = useToast()
  const { data, error, isPending, refetch } = useQuery(channelsQuery)
  const [editing, setEditing] = useState<Channel | 'new' | null>(null)
  const [deleting, setDeleting] = useState<Channel | null>(null)
  const [testing, setTesting] = useState<string | null>(null)
  /** The latest test result of each channel, shown under its row until dismissed. */
  const [results, setResults] = useState<Record<string, TestResult>>({})

  const remove = useMutation({
    mutationFn: (c: Channel) => deleteChannel(c.id, session.csrfToken),
    onSuccess: async (_, c) => {
      await queryClient.invalidateQueries({ queryKey: notifyKeys.channels })
      await queryClient.invalidateQueries({ queryKey: notifyKeys.rules })
      toast.success(`Channel “${c.name}” deleted.`)
    },
    onError: (e) => {
      toast.error(writeError(e, 'delete the channel'))
      throw e
    },
  })
  const toggle = useMutation({
    mutationFn: (c: Channel) => updateChannel(c.id, { enabled: !c.enabled }, session.csrfToken),
    onSuccess: async (c) => {
      await queryClient.invalidateQueries({ queryKey: notifyKeys.channels })
      toast.success(`Channel “${c.name}” ${c.enabled ? 'enabled' : 'disabled'}.`)
    },
    onError: (e) => {
      toast.error(writeError(e, 'change the channel'))
    },
  })

  async function runTest(c: Channel) {
    setTesting(c.id)
    try {
      const r = await testChannel(c.id, session.csrfToken)
      setResults((all) => ({ ...all, [c.id]: { ...r, channelName: c.name } }))
      await queryClient.invalidateQueries({ queryKey: ['notify', 'deliveries'] })
    } catch (e) {
      toast.error(writeError(e, `test “${c.name}”`))
    } finally {
      setTesting(null)
    }
  }

  if (isPending) return <SkeletonRows label="Loading channels" rows={4} />
  if (error) return <QueryError what="the channels" error={error} onRetry={() => void refetch()} />
  const channels = data.items
  const now = new Date()

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-3">
        <p className="min-w-0 flex-1 text-fg-2">
          Where notifications go. Secrets (passwords, tokens, webhook URLs) are write-only: they are stored encrypted and never shown again.
        </p>
        {canEdit && (
          <Button
            variant="primary"
            onClick={() => {
              setEditing('new')
            }}
          >
            <Plus className="size-4" aria-hidden="true" />
            New channel
          </Button>
        )}
      </div>

      {channels.length === 0 ? (
        <EmptyState
          title="No channels yet"
          description={
            canEdit
              ? 'A channel is a mailbox, a chat room or a webhook. Create one, send a test message, then point a rule at it.'
              : 'An engineer has to create the first channel. Until then nobody is notified.'
          }
          action={
            canEdit ? (
              <Button
                variant="primary"
                onClick={() => {
                  setEditing('new')
                }}
              >
                New channel
              </Button>
            ) : undefined
          }
        />
      ) : (
        <div className="overflow-x-auto rounded-card border border-line">
          <table className="w-full min-w-[40rem] text-left">
            <caption className="sr-only">Notification channels</caption>
            <thead className="border-b border-line bg-surface text-fg-2">
              <tr>
                <th scope="col" className="px-3 py-1.5 font-medium">Name</th>
                <th scope="col" className="px-3 py-1.5 font-medium">Type</th>
                <th scope="col" className="px-3 py-1.5 font-medium">Sends to</th>
                <th scope="col" className="px-3 py-1.5 font-medium">Secrets</th>
                <th scope="col" className="px-3 py-1.5 font-medium">State</th>
                {canEdit && <th scope="col" className="px-3 py-1.5 text-right font-medium">Actions</th>}
              </tr>
            </thead>
            <tbody>
              {channels.map((c) => (
                <Fragment key={c.id}>
                <tr className={cn('border-b border-line last:border-b-0', (results[c.id] !== undefined || secretExpiry(c.config.secretExpiresAt, now) !== undefined) && 'border-b-0')}>
                  <th scope="row" className="px-3 py-1.5 font-medium">{c.name}</th>
                  <td className="px-3 py-1.5">{typeLabel(c)}</td>
                  <td className="num max-w-[22rem] truncate px-3 py-1.5" title={channelTarget(c)}>{channelTarget(c)}</td>
                  <td className="px-3 py-1.5"><SecretsCell channel={c} /></td>
                  <td className="px-3 py-1.5">
                    <span className={c.enabled ? 'text-state-ok' : 'text-fg-2'}>{c.enabled ? 'Enabled' : 'Disabled'}</span>
                  </td>
                  {canEdit && (
                    <td className="px-3 py-1.5">
                      <div className="flex justify-end gap-1.5">
                        <Button
                          disabled={testing === c.id}
                          aria-label={`Send a test message to ${c.name}`}
                          onClick={() => {
                            void runTest(c)
                          }}
                        >
                          {testing === c.id ? 'Sending…' : 'Test'}
                        </Button>
                        <Button
                          aria-label={`Edit ${c.name}`}
                          onClick={() => {
                            setEditing(c)
                          }}
                        >
                          Edit
                        </Button>
                        <Button
                          aria-label={`${c.enabled ? 'Disable' : 'Enable'} ${c.name}`}
                          disabled={toggle.isPending}
                          onClick={() => {
                            toggle.mutate(c)
                          }}
                        >
                          {c.enabled ? 'Disable' : 'Enable'}
                        </Button>
                        <Button
                          variant="ghost"
                          aria-label={`Delete ${c.name}`}
                          onClick={() => {
                            setDeleting(c)
                          }}
                        >
                          Delete
                        </Button>
                      </div>
                    </td>
                  )}
                </tr>
                {(results[c.id] !== undefined || secretExpiry(c.config.secretExpiresAt, now) !== undefined) && (
                  <tr className="border-b border-line last:border-b-0">
                    <td colSpan={canEdit ? 6 : 5} className="px-3 pb-2">
                      <div className="sticky left-0 flex w-[calc(100vw-3.5rem)] max-w-full min-w-0 flex-col gap-2 sm:w-auto">
                        <SecretExpiryBanner channel={c} now={now} />
                        {results[c.id] !== undefined && (
                          <TestResultPanel
                            result={results[c.id] as TestResult}
                            onDismiss={() => {
                              setResults((all) => Object.fromEntries(Object.entries(all).filter(([id]) => id !== c.id)))
                            }}
                          />
                        )}
                      </div>
                    </td>
                  </tr>
                )}
                </Fragment>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {!canEdit && channels.length > 0 && <p className="text-fg-2">Channels are managed by engineers.</p>}

      {editing !== null && (
        <ChannelDialog
          open
          onOpenChange={(open) => {
            if (!open) setEditing(null)
          }}
          channel={editing === 'new' ? undefined : editing}
          onSaved={(saved) => {
            toast.success(`Channel “${saved.name}” saved.`)
          }}
        />
      )}
      <ConfirmDialog
        open={deleting !== null}
        onOpenChange={(open) => {
          if (!open) setDeleting(null)
        }}
        title={`Delete channel “${deleting?.name ?? ''}”?`}
        description="The channel is removed from every rule that uses it. A rule left with no channel notifies nobody. The delivery log keeps its history."
        confirmLabel="Delete channel"
        destructive
        onConfirm={async () => {
          if (deleting) await remove.mutateAsync(deleting)
        }}
      />
    </div>
  )
}
