import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { simplePasswordPolicy, userFixture } from '@/test/fakeAdminApi'
import { createFakeBackend, type FakeOptions } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const GOOD = 'Correct-Horse-9'

/** alice (the signed-in session, u1) and one other enabled administrator, so the last-admin rule is not in play. */
function team(): FakeOptions {
  return {
    role: 'admin',
    admin: {
      users: [
        userFixture({ id: 'u1', username: 'alice', displayName: 'Alice A', role: 'admin', email: 'alice@example.net' }),
        userFixture({ id: 'u2', username: 'bob', displayName: 'Bob B', role: 'operator', lastLoginAt: null }),
        userFixture({ id: 'u3', username: 'carol', role: 'viewer', disabled: true }),
        userFixture({ id: 'u4', username: 'dave', role: 'engineer', locked: true, passwordChangedAt: '2026-11-05T10:00:00.000Z' }),
        userFixture({ id: 'u5', username: 'erin', role: 'admin' }),
      ],
    },
  }
}

/** The table row of a user, found through its row header (the user name comes first, then the display name). */
const row = (name: string): HTMLElement => {
  const tr = screen.getByRole('rowheader', { name: new RegExp(`^${name}(?![a-z0-9])`) }).closest('tr')
  if (!tr) throw new Error(`no row for ${name}`)
  return tr
}

async function openUsers(options: FakeOptions = team()) {
  const backend = createFakeBackend(options)
  renderApp('/admin?tab=users', backend)
  await screen.findByRole('table', { name: 'Users' })
  return backend
}

describe('Users panel', () => {
  it('lists every account with its role, status, last sign-in and password age', async () => {
    await openUsers()
    expect(row('alice')).toHaveTextContent('(you)')
    expect(row('alice')).toHaveTextContent('Alice A · alice@example.net')
    expect(within(row('alice')).getByText('Administrator')).toBeInTheDocument()
    expect(within(row('alice')).getByText('Active')).toBeInTheDocument()
    expect(row('bob')).toHaveTextContent('Never') // last sign-in
    expect(within(row('carol')).getByText('Disabled')).toBeInTheDocument()
    expect(within(row('dave')).getByText('Locked')).toBeInTheDocument()
    expect(screen.getByText('5 accounts')).toBeInTheDocument()
  })

  it('shows a loading placeholder, then an error with a retry when the list cannot be read', async () => {
    const backend = createFakeBackend(team())
    const real = backend.fetch.getMockImplementation()
    if (!real) throw new Error('no implementation')
    let failing = true
    backend.fetch.mockImplementation((input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
      if (failing && url.endsWith('/users')) return Promise.resolve(Response.json({ title: '500', status: 500, detail: 'database is down' }, { status: 500 }))
      return real(input, init)
    })
    renderApp('/admin?tab=users', backend)
    expect(await screen.findByText('Could not load the users')).toBeInTheDocument()
    expect(screen.getByText('database is down')).toBeInTheDocument()
    failing = false
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('table', { name: 'Users' })).toBeInTheDocument()
  })

  it('is hidden from an engineer: the tab is not offered', async () => {
    const backend = createFakeBackend({ ...team(), role: 'engineer' })
    renderApp('/admin?tab=users', backend)
    await screen.findByRole('tab', { name: 'System health' })
    expect(screen.queryByRole('tab', { name: 'Users' })).not.toBeInTheDocument()
    expect(backend.requests.some((r) => r.path === '/users')).toBe(false)
  })

  describe('adding a user', () => {
    it('guides the password, keeps Add disabled until it is valid and repeated, and shows no secret afterwards', async () => {
      const backend = await openUsers()
      const user = userEvent.setup()
      await user.click(screen.getByRole('button', { name: 'Add user' }))
      const dialog = await screen.findByRole('dialog', { name: 'Add user' })
      await within(dialog).findByText(/^Rules:/) // the policy in force has been read
      const submit = within(dialog).getByRole('button', { name: 'Add user' })
      expect(submit).toBeDisabled()

      await user.type(within(dialog).getByLabelText(/^User name/), 'frank')
      await user.type(within(dialog).getByLabelText('Display name'), 'Frank F')
      await user.selectOptions(within(dialog).getByLabelText('Role'), 'engineer')
      expect(within(dialog).getByText('Also manages devices, HA groups, correlation and notification rules.')).toBeInTheDocument()

      await user.type(within(dialog).getByLabelText(/^Initial password/), 'short')
      expect(within(dialog).getByText('At least 12 characters (5 so far)')).toBeInTheDocument()
      expect(within(dialog).getByRole('meter', { name: 'Password strength' })).toHaveAttribute('aria-valuetext', 'Not acceptable')
      expect(submit).toBeDisabled()

      await user.clear(within(dialog).getByLabelText(/^Initial password/))
      await user.type(within(dialog).getByLabelText(/^Initial password/), GOOD)
      expect(within(dialog).getByText('Meets the policy')).toBeInTheDocument()
      expect(submit).toBeDisabled() // not repeated yet
      await user.type(within(dialog).getByLabelText(/^Repeat password/), 'Correct-Horse-8')
      expect(within(dialog).getByText('The passwords do not match')).toBeInTheDocument()
      expect(submit).toBeDisabled()
      await user.clear(within(dialog).getByLabelText(/^Repeat password/))
      await user.type(within(dialog).getByLabelText(/^Repeat password/), GOOD)
      expect(submit).toBeEnabled()
      await user.click(submit)

      await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
      expect(await screen.findByText('Added user frank.')).toBeInTheDocument()
      expect(await screen.findByRole('rowheader', { name: /^frank/ })).toBeInTheDocument()
      expect(row('frank')).toHaveTextContent('Engineer')
      const post = backend.find('POST', /^\/users$/)[0]
      expect(post?.csrf).toBe('csrf-1')
      expect(post?.body).toMatchObject({ username: 'frank', displayName: 'Frank F', role: 'engineer', password: GOOD })
      // Nothing secret is left on the page.
      expect(document.body.textContent).not.toContain(GOOD)
      expect(screen.queryByDisplayValue(GOOD)).not.toBeInTheDocument()
    })

    it('does not accept a password that contains the user name', async () => {
      await openUsers()
      const user = userEvent.setup()
      await user.click(screen.getByRole('button', { name: 'Add user' }))
      const dialog = await screen.findByRole('dialog', { name: 'Add user' })
      await within(dialog).findByText(/^Rules:/) // the policy in force has been read
      await user.type(within(dialog).getByLabelText(/^User name/), 'frank')
      await user.type(within(dialog).getByLabelText(/^Initial password/), 'Xx-Frank-2026-Yy')
      expect(within(dialog).getByText('Must not contain the user name')).toBeInTheDocument()
    })

    it('shows the server’s reason next to the field when a name is taken', async () => {
      await openUsers()
      const user = userEvent.setup()
      await user.click(screen.getByRole('button', { name: 'Add user' }))
      const dialog = await screen.findByRole('dialog', { name: 'Add user' })
      await within(dialog).findByText(/^Rules:/) // the policy in force has been read
      await user.type(within(dialog).getByLabelText(/^User name/), 'bob')
      await user.type(within(dialog).getByLabelText(/^Initial password/), GOOD)
      await user.type(within(dialog).getByLabelText(/^Repeat password/), GOOD)
      await user.click(within(dialog).getByRole('button', { name: 'Add user' }))
      expect(await within(dialog).findByRole('alert')).toHaveTextContent('a user with this name already exists')
      expect(screen.getByRole('dialog', { name: 'Add user' })).toBeInTheDocument() // the form is kept for another try
    })

    it('shows a field problem the server found under its field', async () => {
      await openUsers()
      const user = userEvent.setup()
      await user.click(screen.getByRole('button', { name: 'Add user' }))
      const dialog = await screen.findByRole('dialog', { name: 'Add user' })
      await within(dialog).findByText(/^Rules:/) // the policy in force has been read
      await user.type(within(dialog).getByLabelText(/^User name/), 'A B') // the server's pattern rejects it
      await user.type(within(dialog).getByLabelText(/^Initial password/), GOOD)
      await user.type(within(dialog).getByLabelText(/^Repeat password/), GOOD)
      await user.click(within(dialog).getByRole('button', { name: 'Add user' }))
      const name = within(dialog).getByLabelText(/^User name/)
      await waitFor(() => { expect(name).toHaveAttribute('aria-invalid', 'true') })
      expect(name.getAttribute('aria-describedby')).toContain('-error')
    })
  })

  describe('the password policy in force', () => {
    const SIMPLE = '1234'

    async function openAdd(options: FakeOptions) {
      const backend = await openUsers(options)
      const user = userEvent.setup()
      await user.click(screen.getByRole('button', { name: 'Add user' }))
      const dialog = await screen.findByRole('dialog', { name: 'Add user' })
      return { backend, user, dialog }
    }

    it('shows the active rules as a hint under the password field', async () => {
      const { dialog } = await openAdd(team())
      const hint = await within(dialog).findByText(/^Rules:/)
      expect(hint).toHaveTextContent('Rules: At least 12 characters; mix at least 3 of lower case, upper case, digits, symbols (not needed from 20 characters); not a common password; not containing the user name; not one repeated character.')
      expect(within(dialog).getByLabelText(/^Initial password/).getAttribute('aria-describedby')).toContain('-hint')
    })

    it('accepts a short password once an administrator has relaxed the policy, and sends it', async () => {
      const { backend, user, dialog } = await openAdd({ ...team(), admin: { ...team().admin, passwordPolicy: simplePasswordPolicy() } })
      expect(await within(dialog).findByText(/^Rules: At least 1 character; not containing the user name\.$/)).toBeInTheDocument()
      await user.type(within(dialog).getByLabelText(/^User name/), 'frank')
      await user.type(within(dialog).getByLabelText(/^Initial password/), SIMPLE)
      await user.type(within(dialog).getByLabelText(/^Repeat password/), SIMPLE)
      expect(within(dialog).getByText('Meets the policy')).toBeInTheDocument()
      expect(within(dialog).getByRole('meter', { name: 'Password strength' })).toHaveAttribute('aria-valuetext', 'Weak')
      await user.click(within(dialog).getByRole('button', { name: 'Add user' }))
      expect(await screen.findByText('Added user frank.')).toBeInTheDocument()
      expect(backend.find('POST', /^\/users$/)[0]?.body).toMatchObject({ username: 'frank', password: SIMPLE })
      expect(backend.admin.passwords.get(backend.admin.users.find((u) => u.username === 'frank')?.id ?? '')).toBe(SIMPLE)
      expect(document.body.textContent).not.toContain(SIMPLE)
    })

    it('keeps refusing the same short password while the default policy is in force', async () => {
      const { user, dialog } = await openAdd(team())
      await user.type(within(dialog).getByLabelText(/^User name/), 'frank')
      await user.type(within(dialog).getByLabelText(/^Initial password/), SIMPLE)
      await user.type(within(dialog).getByLabelText(/^Repeat password/), SIMPLE)
      expect(within(dialog).getByText('At least 12 characters (4 so far)')).toBeInTheDocument()
      expect(within(dialog).getByRole('button', { name: 'Add user' })).toBeDisabled()
    })

    it('resets to a short password under a relaxed policy', async () => {
      const backend = await openUsers({ ...team(), admin: { ...team().admin, passwordPolicy: simplePasswordPolicy() } })
      const user = userEvent.setup()
      await user.click(within(row('bob')).getByRole('button', { name: 'Reset password of bob' }))
      const dialog = await screen.findByRole('dialog', { name: 'Reset password of bob' })
      await within(dialog).findByText(/^Rules:/)
      await user.type(within(dialog).getByLabelText(/^New password/), 'x')
      await user.type(within(dialog).getByLabelText(/^Repeat password/), 'x')
      await user.click(within(dialog).getByRole('button', { name: 'Reset password' }))
      expect(await screen.findByText('Password of bob reset.')).toBeInTheDocument()
      expect(backend.find('POST', /^\/users\/u2\/reset-password$/)[0]?.body).toEqual({ password: 'x' })
    })

    it('does not block on rules it could not read: the server decides and its reason is shown', async () => {
      const { user, dialog } = await openAdd({ ...team(), admin: { ...team().admin, passwordPolicyStatus: 500 } })
      expect(await within(dialog).findByText('The monitor checks the password when you save.')).toBeInTheDocument()
      await user.type(within(dialog).getByLabelText(/^User name/), 'frank')
      await user.type(within(dialog).getByLabelText(/^Initial password/), SIMPLE)
      await user.type(within(dialog).getByLabelText(/^Repeat password/), SIMPLE)
      const submit = within(dialog).getByRole('button', { name: 'Add user' })
      expect(submit).toBeEnabled() // no stricter check of its own
      await user.click(submit)
      expect(await within(dialog).findByText(/^password refused: At least 12 characters/)).toBeInTheDocument()
      expect(within(dialog).getByLabelText(/^Initial password/)).toHaveAttribute('aria-invalid', 'true')
      expect(screen.getByRole('dialog', { name: 'Add user' })).toBeInTheDocument()
    })
  })

  describe('changing a role', () => {
    it('changes the role and says that the user is signed out', async () => {
      const backend = await openUsers()
      const user = userEvent.setup()
      await user.click(within(row('bob')).getByRole('button', { name: 'Change role of bob' }))
      const dialog = await screen.findByRole('dialog', { name: 'Change role of bob' })
      expect(within(dialog).getByText(/signed out everywhere/)).toBeInTheDocument()
      const submit = within(dialog).getByRole('button', { name: 'Change role' })
      expect(submit).toBeDisabled() // nothing changed yet
      await user.selectOptions(within(dialog).getByLabelText('Role'), 'engineer')
      await user.click(submit)
      expect(await screen.findByText('bob is now engineer.')).toBeInTheDocument()
      expect(backend.find('PATCH', /^\/users\/u2$/)[0]?.body).toEqual({ role: 'engineer' })
      await waitFor(() => { expect(within(row('bob')).getByText('Engineer')).toBeInTheDocument() })
      expect(backend.admin.sessionsEnded).toContain('u2')
    })

  })

  describe('guards against locking everyone out', () => {
    it('disables role change, disable and delete for yourself, with the reason', async () => {
      await openUsers()
      for (const name of ['Change role of alice', 'Disable alice', 'Delete alice']) {
        const button = within(row('alice')).getByRole('button', { name })
        expect(button).toBeDisabled()
        expect(button).toHaveAttribute('title', 'You cannot do this to your own account')
      }
      // A password reset of your own account is allowed.
      expect(within(row('alice')).getByRole('button', { name: 'Reset password of alice' })).toBeEnabled()
    })

    it('protects the last enabled administrator, but not a disabled one', async () => {
      // The signed-in user (u1) is not in the list, so only the list decides.
      await openUsers({
        role: 'admin',
        admin: {
          users: [
            userFixture({ id: 'u2', username: 'bob', role: 'admin' }),
            userFixture({ id: 'u3', username: 'carol', role: 'admin', disabled: true }),
            userFixture({ id: 'u4', username: 'dave', role: 'viewer' }),
          ],
        },
      })
      for (const name of ['Change role of bob', 'Disable bob', 'Delete bob']) {
        const button = within(row('bob')).getByRole('button', { name })
        expect(button).toBeDisabled()
        expect(button).toHaveAttribute('title', 'This is the last enabled administrator')
      }
      expect(within(row('carol')).getByRole('button', { name: 'Delete carol' })).toBeEnabled()
      expect(within(row('dave')).getByRole('button', { name: 'Delete dave' })).toBeEnabled()
    })

    it('shows the server’s refusal if the rule trips after the page was loaded', async () => {
      const backend = await openUsers()
      const user = userEvent.setup()
      // alice is disabled behind the page's back, so erin is now the last enabled administrator.
      const alice = backend.admin.users.find((u) => u.id === 'u1')
      if (!alice) throw new Error('no alice')
      alice.disabled = true
      await user.click(within(row('erin')).getByRole('button', { name: 'Disable erin' }))
      await user.click(await screen.findByRole('button', { name: 'Disable user' }))
      expect(await screen.findByText('at least one enabled administrator must remain')).toBeInTheDocument()
      expect(screen.getByRole('alertdialog')).toBeInTheDocument() // still open, for a retry or a cancel
    })
  })

  describe('resetting a password', () => {
    it('sets the new password, ends the sessions, and leaves no trace in the page', async () => {
      const backend = await openUsers()
      const user = userEvent.setup()
      await user.click(within(row('bob')).getByRole('button', { name: 'Reset password of bob' }))
      const dialog = await screen.findByRole('dialog', { name: 'Reset password of bob' })
      await within(dialog).findByText(/^Rules:/) // the policy in force has been read
      expect(within(dialog).getByText(/signed out everywhere/)).toBeInTheDocument()
      const submit = within(dialog).getByRole('button', { name: 'Reset password' })
      await user.type(within(dialog).getByLabelText(/^New password/), GOOD)
      await user.type(within(dialog).getByLabelText(/^Repeat password/), GOOD)
      await user.click(submit)
      expect(await screen.findByText('Password of bob reset.')).toBeInTheDocument()
      const post = backend.find('POST', /^\/users\/u2\/reset-password$/)[0]
      expect(post?.body).toEqual({ password: GOOD })
      expect(post?.csrf).toBe('csrf-1')
      expect(backend.admin.sessionsEnded).toContain('u2')
      await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
      expect(document.body.textContent).not.toContain(GOOD)
      await waitFor(() => { expect(within(row('bob')).getAllByRole('cell')[3]).not.toHaveTextContent('–') })
    })

    it('says your own session stays when you reset your own password', async () => {
      await openUsers()
      const user = userEvent.setup()
      await user.click(within(row('alice')).getByRole('button', { name: 'Reset password of alice' }))
      const dialog = await screen.findByRole('dialog', { name: 'Reset password of alice' })
      await within(dialog).findByText(/^Rules:/) // the policy in force has been read
      expect(within(dialog).getByText('Your other sessions end; this one stays signed in.')).toBeInTheDocument()
    })

    it('does not offer a password the policy refuses', async () => {
      await openUsers()
      const user = userEvent.setup()
      await user.click(within(row('bob')).getByRole('button', { name: 'Reset password of bob' }))
      const dialog = await screen.findByRole('dialog', { name: 'Reset password of bob' })
      await within(dialog).findByText(/^Rules:/) // the policy in force has been read
      await user.type(within(dialog).getByLabelText(/^New password/), 'allowercasepassword')
      await user.type(within(dialog).getByLabelText(/^Repeat password/), 'allowercasepassword')
      expect(within(dialog).getByRole('button', { name: 'Reset password' })).toBeDisabled()
    })
  })

  describe('disabling and enabling', () => {
    it('disables after a confirmation that states the effect, and enables again', async () => {
      const backend = await openUsers()
      const user = userEvent.setup()
      await user.click(within(row('bob')).getByRole('button', { name: 'Disable bob' }))
      const dialog = await screen.findByRole('alertdialog', { name: 'Disable bob?' })
      expect(dialog).toHaveTextContent('signed out at once')
      await user.click(within(dialog).getByRole('button', { name: 'Disable user' }))
      expect(await screen.findByText('bob disabled.')).toBeInTheDocument()
      expect(backend.find('PATCH', /^\/users\/u2$/)[0]?.body).toEqual({ disabled: true })
      await waitFor(() => { expect(within(row('bob')).getByText('Disabled')).toBeInTheDocument() })

      await user.click(within(row('bob')).getByRole('button', { name: 'Enable bob' }))
      await user.click(await screen.findByRole('button', { name: 'Enable user' }))
      await waitFor(() => { expect(within(row('bob')).getByText('Active')).toBeInTheDocument() })
      expect(backend.find('PATCH', /^\/users\/u2$/)[1]?.body).toEqual({ disabled: false })
    })

    it('does nothing when the confirmation is cancelled', async () => {
      const backend = await openUsers()
      const user = userEvent.setup()
      await user.click(within(row('bob')).getByRole('button', { name: 'Disable bob' }))
      await user.click(await screen.findByRole('button', { name: 'Cancel' }))
      expect(backend.writes()).toHaveLength(0)
    })
  })

  describe('deleting', () => {
    it('needs the user name typed, then sends it as the confirmation', async () => {
      const backend = await openUsers()
      const user = userEvent.setup()
      await user.click(within(row('carol')).getByRole('button', { name: 'Delete carol' }))
      const dialog = await screen.findByRole('dialog', { name: 'Delete carol?' })
      const del = within(dialog).getByRole('button', { name: 'Delete user' })
      expect(del).toBeDisabled()
      await user.type(within(dialog).getByLabelText('Type carol to confirm'), 'caro')
      expect(del).toBeDisabled()
      await user.type(within(dialog).getByLabelText('Type carol to confirm'), 'l')
      expect(del).toBeEnabled()
      await user.click(del)
      expect(await screen.findByText('Deleted user carol.')).toBeInTheDocument()
      expect(backend.find('DELETE', /^\/users\/u3$/)[0]?.body).toEqual({ confirm: 'carol' })
      await waitFor(() => { expect(screen.queryByRole('rowheader', { name: /^carol/ })).not.toBeInTheDocument() })
    })

    it('explains that the audit entries stay and offers disabling instead', async () => {
      await openUsers()
      const user = userEvent.setup()
      await user.click(within(row('carol')).getByRole('button', { name: 'Delete carol' }))
      const dialog = await screen.findByRole('dialog', { name: 'Delete carol?' })
      expect(dialog).toHaveTextContent('Entries in the audit log stay')
      expect(dialog).toHaveTextContent('disable it instead')
    })
  })
})
