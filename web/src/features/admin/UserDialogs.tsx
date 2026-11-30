import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Loader2 } from 'lucide-react'
import { useState, type ReactNode, type SubmitEvent } from 'react'
import {
  adminKeys,
  createUser,
  deleteUser,
  resetPassword,
  updateUser,
  type AdminUser,
  type UserPatch,
} from '@/api/admin'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { ConfirmDialog } from '@/components/ui/ConfirmDialog'
import { useToast } from '@/components/ui/Toast'
import { ROLES, type Role } from '@/domain/roles'
import { SelectField, TextField } from '@/features/vdcms/fields'
import { errorText, fieldMessage, generalError } from './adminErrors'
import { Modal } from './Modal'
import { PasswordFields, passwordReady } from './PasswordFields'
import { usePasswordPolicy } from './passwordPolicy'

export const ROLE_LABEL: Record<Role, string> = { viewer: 'Viewer', operator: 'Operator', engineer: 'Engineer', admin: 'Administrator' }

/** What each role may do (docs/UI_DESIGN.md §2.2). */
export const ROLE_HINT: Record<Role, string> = {
  viewer: 'Reads everything; changes nothing.',
  operator: 'Also acknowledges, comments, silences and sets maintenance windows.',
  engineer: 'Also manages devices, HA groups, correlation and notification rules.',
  admin: 'Also manages users, retention, alarm masks and remediation.',
}

const ROLE_OPTIONS = ROLES.map((r) => ({ value: r, label: ROLE_LABEL[r] }))

function Footer({ children }: { children: ReactNode }) {
  return <div className="mt-4 flex justify-end gap-2">{children}</div>
}

function GeneralError({ message }: { message: string | null }) {
  return message === null ? null : (
    <p role="alert" className="mt-3 rounded-chip border border-state-alarm px-2 py-1.5 text-state-alarm">
      {message}
    </p>
  )
}

function useInvalidateUsers() {
  const queryClient = useQueryClient()
  return () => queryClient.invalidateQueries({ queryKey: adminKeys.users })
}

// ---- create --------------------------------------------------------------------------

interface DialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
}

export function CreateUserDialog({ open, onOpenChange }: DialogProps) {
  return (
    <Modal
      open={open}
      onOpenChange={onOpenChange}
      title="Add user"
      description="The password is set here and shown nowhere afterwards. Ask the person to keep it private."
    >
      {open && <CreateForm onClose={() => { onOpenChange(false) }} />}
    </Modal>
  )
}

function CreateForm({ onClose }: { onClose: () => void }) {
  const session = useSession()
  const toast = useToast()
  const invalidate = useInvalidateUsers()
  const [username, setUsername] = useState('')
  const [displayName, setDisplayName] = useState('')
  const [email, setEmail] = useState('')
  const [role, setRole] = useState<Role>('viewer')
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const policy = usePasswordPolicy()

  const mutation = useMutation({
    mutationFn: () =>
      createUser({ username: username.trim(), displayName: displayName.trim(), email: email.trim(), role, password }, session.csrfToken),
    onSuccess: (user) => {
      void invalidate()
      toast.success(`Added user ${user.username}.`)
      onClose()
    },
  })

  const shown = ['username', 'role', 'password']
  const ready = username.trim() !== '' && passwordReady(username.trim(), password, confirm, policy)
  function submit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault()
    if (ready && !mutation.isPending) mutation.mutate()
  }

  return (
    <form onSubmit={submit} className="flex flex-col gap-3" noValidate>
      <TextField
        label="User name"
        value={username}
        onChange={setUsername}
        required
        mono
        hint="3-64 characters: lower-case letters, digits, '.', '_' or '-'."
        error={fieldMessage(mutation.error, 'username')}
      />
      <TextField label="Display name" value={displayName} onChange={setDisplayName} />
      <TextField label="Email" type="email" value={email} onChange={setEmail} autoComplete="off" />
      <SelectField label="Role" value={role} options={ROLE_OPTIONS} onChange={setRole} hint={ROLE_HINT[role]} error={fieldMessage(mutation.error, 'role')} />
      <PasswordFields
        username={username}
        password={password}
        confirm={confirm}
        policy={policy}
        onPassword={setPassword}
        onConfirm={setConfirm}
        label="Initial password"
        error={fieldMessage(mutation.error, 'password')}
      />
      <GeneralError message={generalError(mutation.error, shown, 'add the user')} />
      <Footer>
        <Button onClick={onClose} disabled={mutation.isPending}>
          Cancel
        </Button>
        <Button type="submit" variant="primary" disabled={!ready || mutation.isPending}>
          {mutation.isPending && <Loader2 className="size-4 animate-spin" aria-hidden="true" />}
          Add user
        </Button>
      </Footer>
    </form>
  )
}

// ---- role ----------------------------------------------------------------------------

export function RoleDialog({ user, onClose }: { user: AdminUser | null; onClose: () => void }) {
  return (
    <Modal
      open={user !== null}
      onOpenChange={(open) => {
        if (!open) onClose()
      }}
      title={user ? `Change role of ${user.username}` : 'Change role'}
      description="The user is signed out everywhere and signs in again with the new role."
    >
      {user && <RoleForm key={user.id} user={user} onClose={onClose} />}
    </Modal>
  )
}

function RoleForm({ user, onClose }: { user: AdminUser; onClose: () => void }) {
  const session = useSession()
  const toast = useToast()
  const invalidate = useInvalidateUsers()
  const [role, setRole] = useState<Role>(user.role)
  const mutation = useMutation({
    mutationFn: () => updateUser(user.id, { role }, session.csrfToken),
    onSuccess: () => {
      void invalidate()
      toast.success(`${user.username} is now ${ROLE_LABEL[role].toLowerCase()}.`)
      onClose()
    },
  })
  return (
    <form
      onSubmit={(event) => {
        event.preventDefault()
        if (role !== user.role && !mutation.isPending) mutation.mutate()
      }}
      className="flex flex-col gap-3"
    >
      <SelectField label="Role" value={role} options={ROLE_OPTIONS} onChange={setRole} hint={ROLE_HINT[role]} />
      <GeneralError message={generalError(mutation.error, [], 'change the role')} />
      <Footer>
        <Button onClick={onClose} disabled={mutation.isPending}>
          Cancel
        </Button>
        <Button type="submit" variant="primary" disabled={role === user.role || mutation.isPending}>
          {mutation.isPending && <Loader2 className="size-4 animate-spin" aria-hidden="true" />}
          Change role
        </Button>
      </Footer>
    </form>
  )
}

// ---- reset password ------------------------------------------------------------------

export function ResetPasswordDialog({ user, self, onClose }: { user: AdminUser | null; self: boolean; onClose: () => void }) {
  return (
    <Modal
      open={user !== null}
      onOpenChange={(open) => {
        if (!open) onClose()
      }}
      title={user ? `Reset password of ${user.username}` : 'Reset password'}
      description={
        self
          ? 'Your other sessions end; this one stays signed in.'
          : 'The user is signed out everywhere and must use the new password. A lock from failed sign-ins is lifted.'
      }
    >
      {user && <ResetForm key={user.id} user={user} onClose={onClose} />}
    </Modal>
  )
}

function ResetForm({ user, onClose }: { user: AdminUser; onClose: () => void }) {
  const session = useSession()
  const toast = useToast()
  const invalidate = useInvalidateUsers()
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const policy = usePasswordPolicy()
  const mutation = useMutation({
    mutationFn: () => resetPassword(user.id, password, session.csrfToken),
    onSuccess: () => {
      void invalidate()
      toast.success(`Password of ${user.username} reset.`)
      onClose()
    },
  })
  const ready = passwordReady(user.username, password, confirm, policy)
  return (
    <form
      onSubmit={(event) => {
        event.preventDefault()
        if (ready && !mutation.isPending) mutation.mutate()
      }}
      className="flex flex-col gap-3"
      noValidate
    >
      <PasswordFields
        username={user.username}
        password={password}
        confirm={confirm}
        policy={policy}
        onPassword={setPassword}
        onConfirm={setConfirm}
        label="New password"
        error={fieldMessage(mutation.error, 'password')}
      />
      <GeneralError
        message={generalError(mutation.error, ['password'], 'reset the password')}
      />
      <Footer>
        <Button onClick={onClose} disabled={mutation.isPending}>
          Cancel
        </Button>
        <Button type="submit" variant="primary" disabled={!ready || mutation.isPending}>
          {mutation.isPending && <Loader2 className="size-4 animate-spin" aria-hidden="true" />}
          Reset password
        </Button>
      </Footer>
    </form>
  )
}

// ---- disable / enable ----------------------------------------------------------------

export function ToggleDisabledDialog({ user, onClose }: { user: AdminUser | null; onClose: () => void }) {
  const session = useSession()
  const toast = useToast()
  const invalidate = useInvalidateUsers()
  const [error, setError] = useState<string | null>(null)
  const disabling = user !== null && !user.disabled
  return (
    <ConfirmDialog
      open={user !== null}
      onOpenChange={(open) => {
        if (!open) {
          setError(null)
          onClose()
        }
      }}
      title={user ? `${disabling ? 'Disable' : 'Enable'} ${user.username}?` : ''}
      description={
        <>
          {disabling
            ? 'The user is signed out at once and cannot sign in until the account is enabled again. Nothing is deleted.'
            : 'The user can sign in again with the current password.'}
          {error !== null && (
            <span role="alert" className="mt-2 block text-state-alarm">
              {error}
            </span>
          )}
        </>
      }
      confirmLabel={disabling ? 'Disable user' : 'Enable user'}
      destructive={disabling}
      onConfirm={async () => {
        if (!user) return
        const patch: UserPatch = { disabled: disabling }
        try {
          await updateUser(user.id, patch, session.csrfToken)
        } catch (e) {
          setError(errorText(e, disabling ? 'disable the user' : 'enable the user'))
          throw e // keeps the dialog open
        }
        void invalidate()
        toast.success(`${user.username} ${disabling ? 'disabled' : 'enabled'}.`)
      }}
    />
  )
}

// ---- delete --------------------------------------------------------------------------

export function DeleteUserDialog({ user, onClose }: { user: AdminUser | null; onClose: () => void }) {
  return (
    <Modal
      open={user !== null}
      onOpenChange={(open) => {
        if (!open) onClose()
      }}
      title={user ? `Delete ${user.username}?` : 'Delete user'}
      description="The account and its sessions are removed for good. Entries in the audit log stay. To keep the account but stop it signing in, disable it instead."
    >
      {user && <DeleteForm key={user.id} user={user} onClose={onClose} />}
    </Modal>
  )
}

function DeleteForm({ user, onClose }: { user: AdminUser; onClose: () => void }) {
  const session = useSession()
  const toast = useToast()
  const invalidate = useInvalidateUsers()
  const [typed, setTyped] = useState('')
  const mutation = useMutation({
    mutationFn: () => deleteUser(user.id, typed, session.csrfToken),
    onSuccess: () => {
      void invalidate()
      toast.success(`Deleted user ${user.username}.`)
      onClose()
    },
  })
  const matches = typed === user.username
  return (
    <form
      onSubmit={(event) => {
        event.preventDefault()
        if (matches && !mutation.isPending) mutation.mutate()
      }}
      className="flex flex-col gap-3"
    >
      <TextField
        label={`Type ${user.username} to confirm`}
        value={typed}
        onChange={setTyped}
        mono
        hint="This cannot be undone."
      />
      <GeneralError message={generalError(mutation.error, [], 'delete the user')} />
      <Footer>
        <Button onClick={onClose} disabled={mutation.isPending}>
          Cancel
        </Button>
        <Button type="submit" variant="danger" disabled={!matches || mutation.isPending}>
          {mutation.isPending && <Loader2 className="size-4 animate-spin" aria-hidden="true" />}
          Delete user
        </Button>
      </Footer>
    </form>
  )
}
