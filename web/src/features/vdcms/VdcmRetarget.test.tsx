import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createFakeBackend, vdcmFixture, type FakeBackend } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

// S-1 (docs/AUDIT_2026-11-13.md): a change that points the stored credentials at another endpoint needs the
// passwords typed again; the form never prefills them and does not save until they are there.

const device = (withPrivileged = true) =>
  vdcmFixture({
    id: 'a',
    name: 'Alpha',
    mgmtHost: '10.0.0.1',
    credentials: {
      read: { username: 'guest', passwordSet: true },
      ...(withPrivileged && { privileged: { username: 'admin-ro', passwordSet: true } }),
    },
    tags: ['site-a'],
  })

async function openEdit(withPrivileged = true) {
  const backend = createFakeBackend({ vdcms: [device(withPrivileged)] })
  backend.secrets.set('a', { read: 'stored-read-secret', priv: 'stored-priv-secret' })
  renderApp('/devices/a', backend)
  const user = userEvent.setup()
  await screen.findByRole('heading', { level: 1, name: 'Alpha' })
  await user.click(screen.getByRole('button', { name: 'Edit' }))
  const dialog = await screen.findByRole('dialog', { name: 'Edit Alpha' })
  return { user, dialog, backend }
}

const field = (dialog: HTMLElement, label: string) => within(dialog).getByLabelText(label)
const save = (dialog: HTMLElement) => within(dialog).getByRole('button', { name: 'Save' })
const patches = (b: FakeBackend) => b.writes().filter((r) => r.method === 'PATCH')
const NOTE = /The stored password is never sent to a different endpoint/

describe('Edit device: a change of where the credentials go', () => {
  it('shows nothing extra while the target is unchanged, and the passwords stay optional', async () => {
    const { user, dialog } = await openEdit()
    expect(within(dialog).queryByText(NOTE)).not.toBeInTheDocument()
    expect(field(dialog, 'Read password')).not.toBeRequired()
    await user.type(field(dialog, 'Tags'), ', prod')
    expect(save(dialog)).toBeEnabled()
    expect(within(dialog).queryByText(NOTE)).not.toBeInTheDocument()
  })

  it('explains, marks the passwords required, blocks Save until both are typed, then replaces them', async () => {
    const { user, dialog, backend } = await openEdit()
    const host = field(dialog, 'Management IP or host name')
    await user.clear(host)
    await user.type(host, '10.0.0.99')

    const note = within(dialog).getByText(NOTE)
    expect(note).toHaveTextContent('You changed the address.')
    expect(note).toHaveTextContent('privileged credential')
    expect(field(dialog, 'Read password')).toBeRequired()
    expect(field(dialog, 'Privileged password')).toBeRequired()
    expect(field(dialog, 'Read password')).toHaveValue('')
    expect(field(dialog, 'Privileged password')).toHaveValue('')
    expect(field(dialog, 'Read password')).toHaveAccessibleDescription(/Required: the stored password is not sent/)

    // Pinned and the fingerprint untouched: no review needed, so Save is offered but refuses without the passwords.
    await user.click(save(dialog))
    expect(await within(dialog).findByText(/Enter the password again/)).toBeInTheDocument()
    expect(within(dialog).getByText(/Enter the privileged password again/)).toBeInTheDocument()
    expect(field(dialog, 'Read password')).toHaveAttribute('aria-invalid', 'true')
    expect(field(dialog, 'Read password')).toHaveFocus()
    expect(patches(backend)).toHaveLength(0)

    await user.type(field(dialog, 'Read password'), 'fresh-read')
    await user.click(save(dialog))
    expect(await within(dialog).findByText(/Enter the privileged password again/)).toBeInTheDocument()
    expect(patches(backend)).toHaveLength(0)

    await user.type(field(dialog, 'Privileged password'), 'fresh-priv')
    await user.click(save(dialog))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(patches(backend)).toHaveLength(1)
    expect(patches(backend)[0]?.body).toEqual({
      mgmtHost: '10.0.0.99',
      credentials: {
        read: { username: 'guest', password: 'fresh-read' },
        privileged: { username: 'admin-ro', password: 'fresh-priv' },
      },
    })
    expect(backend.secrets.get('a')).toEqual({ read: 'fresh-read', priv: 'fresh-priv' })
    expect(document.body.innerHTML).not.toContain('fresh-read')
  })

  it.each([
    ['REST port', 'REST port', '9000', 'You changed the REST port.'],
    ['Service metrics port', 'Service metrics port', '9999', 'service metrics port'],
    ['Host metrics port', 'Host metrics port', '9998', 'host metrics port'],
  ])('asks again when the %s changes (the advanced ports too)', async (_n, label, value, text) => {
    const { user, dialog } = await openEdit()
    if (label !== 'REST port') await user.click(within(dialog).getByText('Advanced'))
    const input = field(dialog, label)
    await user.clear(input)
    await user.type(input, value)
    expect(within(dialog).getByText(NOTE)).toHaveTextContent(text)
    expect(field(dialog, 'Read password')).toBeRequired()
  })

  it('asks again when the TLS mode changes', async () => {
    const { user, dialog } = await openEdit()
    await user.click(within(dialog).getByRole('radio', { name: 'Skip verification (insecure)' }))
    expect(within(dialog).getByText(NOTE)).toHaveTextContent('TLS mode')
    expect(field(dialog, 'Read password')).toBeRequired()
  })

  it('does not count the same host in another case, or a changed name, as a change', async () => {
    const { user, dialog } = await openEdit()
    const host = field(dialog, 'Management IP or host name')
    await user.clear(host)
    await user.type(host, ' 10.0.0.1 ')
    await user.type(field(dialog, 'Display name'), ' 2')
    expect(within(dialog).queryByText(NOTE)).not.toBeInTheDocument()
    expect(save(dialog)).toBeEnabled()
  })

  it('goes away again when the change is undone', async () => {
    const { user, dialog } = await openEdit()
    const host = field(dialog, 'Management IP or host name')
    await user.type(host, '5')
    expect(within(dialog).getByText(NOTE)).toBeInTheDocument()
    await user.type(host, '{Backspace}')
    expect(within(dialog).queryByText(NOTE)).not.toBeInTheDocument()
  })

  it('removing the privileged credential replaces its password: only the read password is asked for', async () => {
    const { user, dialog, backend } = await openEdit()
    await user.click(within(dialog).getByRole('button', { name: 'Remove privileged credential' }))
    const rest = field(dialog, 'REST port')
    await user.clear(rest)
    await user.type(rest, '9443')
    expect(within(dialog).getByText(NOTE)).not.toHaveTextContent('privileged credential')
    await user.type(field(dialog, 'Read password'), 'fresh-read')
    await user.click(save(dialog))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(patches(backend)[0]?.body).toEqual({
      restPort: 9443,
      credentials: { read: { username: 'guest', password: 'fresh-read' } },
      removePrivileged: true,
    })
  })

  it('asks only for the read password when the device has no privileged credential', async () => {
    const { user, dialog, backend } = await openEdit(false)
    const host = field(dialog, 'Management IP or host name')
    await user.clear(host)
    await user.type(host, '10.0.0.77')
    expect(within(dialog).getByText(NOTE)).not.toHaveTextContent('privileged credential')
    await user.type(field(dialog, 'Read password'), 'fresh-read')
    await user.click(save(dialog))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(patches(backend)[0]?.body).toEqual({
      mgmtHost: '10.0.0.77',
      credentials: { read: { username: 'guest', password: 'fresh-read' } },
    })
  })

  it('shows the server refusal (422, field credentials) at the read password and keeps the dialog open', async () => {
    const { user, dialog, backend } = await openEdit(false)
    const real = backend.fetch.getMockImplementation()
    backend.fetch.mockImplementation((input, init) => {
      if (init?.method === 'PATCH') {
        return Promise.resolve(
          new Response(
            JSON.stringify({
              status: 422,
              title: 'Unprocessable Entity',
              detail: 'invalid device',
              errors: [{ field: 'credentials', code: 'credentials_required', message: 'send credentials.read again' }],
            }),
            { status: 422, headers: { 'Content-Type': 'application/problem+json' } },
          ),
        )
      }
      return real?.(input, init) ?? Promise.reject(new Error('no impl'))
    })
    const host = field(dialog, 'Management IP or host name')
    await user.clear(host)
    await user.type(host, '10.0.0.77')
    await user.type(field(dialog, 'Read password'), 'fresh-read')
    await user.click(save(dialog))
    expect(await within(dialog).findByText('send credentials.read again')).toBeInTheDocument()
    expect(field(dialog, 'Read password')).toHaveAttribute('aria-invalid', 'true')
    expect(screen.getByRole('dialog', { name: 'Edit Alpha' })).toBeInTheDocument()
  })

  it('tests the form (with the typed password), never the stored credential against the new address', async () => {
    const { user, dialog, backend } = await openEdit(false)
    const host = field(dialog, 'Management IP or host name')
    await user.clear(host)
    await user.type(host, '10.0.0.77')
    const test = within(dialog).getByRole('button', { name: 'Test connection' })
    expect(test).toBeDisabled()
    await user.type(field(dialog, 'Read password'), 'fresh-read')
    await user.click(test)
    await within(dialog).findByRole('list', { name: 'Connection test steps' })
    expect(backend.writes()[0]).toMatchObject({ method: 'POST', path: '/vdcms/test' })
    expect(backend.find('POST', /^\/vdcms\/a\/test$/)).toHaveLength(0)
  })
})
