import { useQuery } from '@tanstack/react-query'
import { KeyRound, Plus, ShieldCheck, ShieldOff, Trash2, UserCog } from 'lucide-react'
import { useState } from 'react'
import { usersQuery, type AdminUser } from '@/api/admin'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { EmptyState } from '@/components/ui/EmptyState'
import { QueryError } from '@/components/ui/QueryError'
import { RelativeTime } from '@/components/ui/RelativeTime'
import { SkeletonRows } from '@/components/ui/Skeleton'
import { cn } from '@/lib/cn'
import { useNow } from '@/lib/useNow'
import { usePreferences } from '@/preferences/PreferencesProvider'
import {
  CreateUserDialog,
  DeleteUserDialog,
  ResetPasswordDialog,
  ROLE_LABEL,
  RoleDialog,
  ToggleDisabledDialog,
} from './UserDialogs'

type Dialog =
  | { kind: 'create' }
  | { kind: 'role' | 'password' | 'toggle' | 'delete'; user: AdminUser }

function StatusChip({ user }: { user: AdminUser }) {
  const [label, tone] = user.disabled ? ['Disabled', 'text-fg-2 border-line'] : user.locked ? ['Locked', 'text-state-warning border-state-warning'] : ['Active', 'text-state-ok border-state-ok']
  return <span className={cn('inline-flex rounded-chip border px-1.5 text-data', tone)}>{label}</span>
}

interface RowActionProps {
  label: string
  title?: string
  disabled?: boolean
  onClick: () => void
  children: React.ReactNode
}

function RowAction({ label, title, disabled, onClick, children }: RowActionProps) {
  return (
    <Button variant="ghost" aria-label={label} title={title ?? label} disabled={disabled} onClick={onClick} className="px-1.5">
      {children}
    </Button>
  )
}

/** Users section of the Admin page: list, add, change role, reset password, disable or enable, delete. */
export function UsersPanel() {
  const session = useSession()
  const now = useNow()
  const { preferences } = usePreferences()
  const users = useQuery(usersQuery())
  const [dialog, setDialog] = useState<Dialog | null>(null)
  const close = () => {
    setDialog(null)
  }

  if (users.isPending) return <SkeletonRows rows={5} label="Loading users" />
  if (users.isError) {
    return <QueryError what="the users" error={users.error} onRetry={() => void users.refetch()} />
  }

  const items = users.data.items
  const enabledAdmins = items.filter((u) => u.role === 'admin' && !u.disabled).length

  return (
    <div className="flex flex-col gap-3">
      <div className="flex items-center gap-3">
        <h2 className="text-title font-semibold">Users</h2>
        <span className="text-fg-2">{items.length} {items.length === 1 ? 'account' : 'accounts'}</span>
        <Button
          variant="primary"
          className="ml-auto"
          onClick={() => {
            setDialog({ kind: 'create' })
          }}
        >
          <Plus className="size-4" aria-hidden="true" /> Add user
        </Button>
      </div>

      {items.length === 0 ? (
        <EmptyState title="No users" description="Add the first account." />
      ) : (
        <div className="overflow-x-auto rounded-card border border-line bg-surface">
          <table className="w-full text-left">
            <caption className="sr-only">Users</caption>
            <thead>
              <tr className="border-b border-line">
                {['User', 'Role', 'Status', 'Last sign-in', 'Password changed', 'Actions'].map((h) => (
                  <th key={h} scope="col" className="section-label px-3 py-2 font-normal uppercase">
                    {h}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {items.map((u) => {
                const self = u.id === session.user.id
                const lastAdmin = u.role === 'admin' && !u.disabled && enabledAdmins === 1
                const guard = self ? 'You cannot do this to your own account' : lastAdmin ? 'This is the last enabled administrator' : undefined
                return (
                  <tr key={u.id} className="border-b border-line last:border-b-0 hover:bg-raised">
                    <th scope="row" className="px-3 py-2 font-normal">
                      <span className="block font-medium wrap-anywhere">
                        {u.username}
                        {self && <span className="ml-1.5 text-data text-fg-2">(you)</span>}
                      </span>
                      {(u.displayName !== '' || u.email !== '') && (
                        <span className="block text-data text-fg-2 wrap-anywhere">{[u.displayName, u.email].filter(Boolean).join(' · ')}</span>
                      )}
                    </th>
                    <td className="px-3 py-2">{ROLE_LABEL[u.role]}</td>
                    <td className="px-3 py-2">
                      <StatusChip user={u} />
                    </td>
                    <td className="px-3 py-2 text-fg-2">
                      {u.lastLoginAt === null ? 'Never' : <RelativeTime iso={u.lastLoginAt} now={now} zone={preferences.timeZone} />}
                    </td>
                    <td className="px-3 py-2 text-fg-2">
                      {u.passwordChangedAt === null ? '–' : <RelativeTime iso={u.passwordChangedAt} now={now} zone={preferences.timeZone} />}
                    </td>
                    <td className="px-3 py-1">
                      <div className="flex gap-0.5">
                        <RowAction
                          label={`Change role of ${u.username}`}
                          title={guard ?? 'Change role'}
                          disabled={self || lastAdmin}
                          onClick={() => {
                            setDialog({ kind: 'role', user: u })
                          }}
                        >
                          <UserCog className="size-4" aria-hidden="true" />
                        </RowAction>
                        <RowAction
                          label={`Reset password of ${u.username}`}
                          title="Reset password"
                          onClick={() => {
                            setDialog({ kind: 'password', user: u })
                          }}
                        >
                          <KeyRound className="size-4" aria-hidden="true" />
                        </RowAction>
                        <RowAction
                          label={`${u.disabled ? 'Enable' : 'Disable'} ${u.username}`}
                          title={u.disabled ? 'Enable' : (guard ?? 'Disable')}
                          disabled={!u.disabled && (self || lastAdmin)}
                          onClick={() => {
                            setDialog({ kind: 'toggle', user: u })
                          }}
                        >
                          {u.disabled ? <ShieldCheck className="size-4" aria-hidden="true" /> : <ShieldOff className="size-4" aria-hidden="true" />}
                        </RowAction>
                        <RowAction
                          label={`Delete ${u.username}`}
                          title={guard ?? 'Delete'}
                          disabled={self || lastAdmin}
                          onClick={() => {
                            setDialog({ kind: 'delete', user: u })
                          }}
                        >
                          <Trash2 className="size-4" aria-hidden="true" />
                        </RowAction>
                      </div>
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}

      <p className="text-data text-fg-2">
        Every change here is written to the audit log. Role changes, password resets and disabling sign the user out
        everywhere. The last enabled administrator, and your own account, cannot be demoted, disabled or deleted.
      </p>

      <CreateUserDialog open={dialog?.kind === 'create'} onOpenChange={(open) => { if (!open) close() }} />
      <RoleDialog user={dialog?.kind === 'role' ? dialog.user : null} onClose={close} />
      <ResetPasswordDialog
        user={dialog?.kind === 'password' ? dialog.user : null}
        self={dialog?.kind === 'password' && dialog.user.id === session.user.id}
        onClose={close}
      />
      <ToggleDisabledDialog user={dialog?.kind === 'toggle' ? dialog.user : null} onClose={close} />
      <DeleteUserDialog user={dialog?.kind === 'delete' ? dialog.user : null} onClose={close} />
    </div>
  )
}
