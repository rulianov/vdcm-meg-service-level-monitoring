import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { FP_A, FP_B, createFakeBackend, okTestResult, vdcmFixture, type FakeBackend } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const existing = () => [vdcmFixture({ id: 'a', name: 'Alpha', mgmtHost: '10.0.0.1', tags: ['site-a'] })]

type User = ReturnType<typeof userEvent.setup>

async function openAdd(user: User) {
  await screen.findByText('Alpha')
  await user.click(screen.getByRole('button', { name: 'Add device' }))
  return screen.findByRole('dialog', { name: 'Add device' })
}

async function fillRequired(user: User, dialog: HTMLElement, host = '10.0.0.9') {
  await user.type(within(dialog).getByLabelText('Management IP or host name'), host)
  await user.type(within(dialog).getByLabelText('Read user name'), 'guest')
  await user.type(within(dialog).getByLabelText('Read password'), 's3cr3t-pw')
}

const field = (dialog: HTMLElement, label: string) => within(dialog).getByLabelText(label)
const create = (b: FakeBackend) => b.find('POST', /^\/vdcms$/)
const save = (dialog: HTMLElement) => within(dialog).getByRole('button', { name: 'Save' })

describe('Add device', () => {
  it('opens with the documented defaults and the secrets fields empty', async () => {
    renderApp('/devices', createFakeBackend({ vdcms: existing() }))
    const user = userEvent.setup()
    const dialog = await openAdd(user)
    expect(field(dialog, 'REST port')).toHaveValue('8443')
    expect(within(dialog).getByRole('radio', { name: 'Trust this certificate (pin fingerprint)' })).toBeChecked()
    expect(field(dialog, 'Read password')).toHaveValue('')
    expect(field(dialog, 'Read password')).toHaveAttribute('type', 'password')
    expect(field(dialog, 'Privileged password')).toHaveValue('')
    expect(field(dialog, 'Service metrics port')).toHaveValue('9123')
    expect(field(dialog, 'Host metrics port')).toHaveValue('9103')
    // The membership is edited in the HA group dialog only: no HA field, and nothing to show for a device not yet saved.
    expect(within(dialog).queryByLabelText('HA role')).not.toBeInTheDocument()
    expect(within(dialog).queryByText('High availability')).not.toBeInTheDocument()
    expect(field(dialog, 'Display name')).toHaveFocus() // keyboard users start at the top of the form
  })

  it('tests the connection, lists the steps, saves, closes, refreshes the list and confirms', async () => {
    const backend = createFakeBackend({ vdcms: existing() })
    renderApp('/devices', backend)
    const user = userEvent.setup()
    const dialog = await openAdd(user)
    await user.click(within(dialog).getByRole('radio', { name: 'Verify against trusted authorities' }))
    await user.type(field(dialog, 'Display name'), 'Studio 5')
    await fillRequired(user, dialog)
    await user.type(field(dialog, 'Tags'), 'prod, site-b, prod')

    await user.click(within(dialog).getByRole('button', { name: 'Test connection' }))
    const steps = await within(dialog).findByRole('list', { name: 'Connection test steps' })
    expect(within(steps).getAllByRole('listitem')).toHaveLength(7)
    expect(within(steps).getByText('REST login')).toBeInTheDocument()
    expect(within(steps).getByText('logged in as guest')).toBeInTheDocument()
    expect(within(steps).getByText('40 ms')).toBeInTheDocument()
    expect(within(dialog).getByText('Connection test passed.')).toBeInTheDocument()
    expect(within(dialog).getByText(/Device xcoder-03, version 26.1.2-93/)).toBeInTheDocument()
    // verify mode: nothing to pin, so no fingerprint review
    expect(within(dialog).queryByText('I have verified this certificate')).not.toBeInTheDocument()

    expect(backend.find('POST', /^\/vdcms\/test$/)[0]).toMatchObject({
      csrf: 'csrf-1',
      body: {
        mgmtHost: '10.0.0.9',
        restPort: 8443,
        tls: { mode: 'verify' },
        credentials: { read: { username: 'guest', password: 's3cr3t-pw' } },
      },
    })

    await user.click(save(dialog))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(create(backend)).toHaveLength(1)
    expect(create(backend)[0]?.body).not.toHaveProperty('ha')
    expect(create(backend)[0]).toMatchObject({
      csrf: 'csrf-1',
      body: {
        name: 'Studio 5',
        mgmtHost: '10.0.0.9',
        restPort: 8443,
        metricsServicePort: 9123,
        metricsHostPort: 9103,
        tls: { mode: 'verify' },
        credentials: { read: { username: 'guest', password: 's3cr3t-pw' } },
        tags: ['prod', 'site-b'],
        enabled: true,
      },
    })
    expect(await screen.findByText('Added device Studio 5.')).toBeInTheDocument()
    // The list was invalidated and refetched: the new device shows up without a reload.
    expect(await screen.findByRole('link', { name: 'Studio 5' })).toBeInTheDocument()
    // Secrets never come back to the page.
    expect(document.body.innerHTML).not.toContain('s3cr3t-pw')
  })

  it('shows a failed step and still lets the user save', async () => {
    const failing = okTestResult({
      ok: false,
      steps: [
        { name: 'certificate', ok: true, detail: 'certificate read', durationMs: 5 },
        { name: 'login', ok: false, detail: 'login refused (401)', durationMs: 33 },
      ],
    })
    renderApp('/devices', createFakeBackend({ vdcms: existing(), testResult: failing }))
    const user = userEvent.setup()
    const dialog = await openAdd(user)
    await user.click(within(dialog).getByRole('radio', { name: 'Skip verification (insecure)' }))
    await fillRequired(user, dialog)
    await user.click(within(dialog).getByRole('button', { name: 'Test connection' }))
    expect(await within(dialog).findByText('Connection test failed.')).toBeInTheDocument()
    expect(within(dialog).getByText('login refused (401)')).toBeInTheDocument()
    const items = within(dialog).getAllByRole('listitem')
    expect(items[0]).toHaveTextContent('Certificate: passed')
    expect(items[1]).toHaveTextContent('REST login: failed')
    expect(save(dialog)).toBeEnabled()
  })

  describe('trust on first use', () => {
    it('blocks Save until the presented certificate has been tested and verified, then pins exactly that certificate', async () => {
      const backend = createFakeBackend({ vdcms: existing() }) // presented fingerprint: FP_B
      renderApp('/devices', backend)
      const user = userEvent.setup()
      const dialog = await openAdd(user)
      await fillRequired(user, dialog)

      expect(save(dialog)).toBeDisabled()
      expect(save(dialog)).toHaveAccessibleDescription(/Run “Test connection” first/)

      await user.click(within(dialog).getByRole('button', { name: 'Test connection' }))
      expect(await within(dialog).findByTestId('presented-fingerprint')).toHaveTextContent(
        FP_B.match(/.{2}/g)?.join(':') ?? '',
      )
      expect(within(dialog).getByText(/will be pinned when you save \(trust on first use\)/)).toBeInTheDocument()
      expect(save(dialog)).toBeDisabled()
      expect(save(dialog)).toHaveAccessibleDescription(/I have verified this certificate/)

      await user.click(within(dialog).getByRole('checkbox', { name: 'I have verified this certificate' }))
      expect(save(dialog)).toBeEnabled()
      await user.click(save(dialog))
      await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
      expect(create(backend)[0]?.body).toMatchObject({ tls: { mode: 'pinned', fingerprint: FP_B } })
    })

    it('forgets the verification when the address changes after the test', async () => {
      renderApp('/devices', createFakeBackend({ vdcms: existing() }))
      const user = userEvent.setup()
      const dialog = await openAdd(user)
      await fillRequired(user, dialog)
      await user.click(within(dialog).getByRole('button', { name: 'Test connection' }))
      await user.click(await within(dialog).findByRole('checkbox', { name: 'I have verified this certificate' }))
      expect(save(dialog)).toBeEnabled()

      await user.type(field(dialog, 'Management IP or host name'), '0')
      expect(within(dialog).queryByTestId('presented-fingerprint')).not.toBeInTheDocument()
      expect(within(dialog).queryByRole('list', { name: 'Connection test steps' })).not.toBeInTheDocument()
      expect(save(dialog)).toBeDisabled()
    })

    it('needs no checkbox when the user typed the fingerprint, and reports whether the device matches it', async () => {
      const backend = createFakeBackend({ vdcms: existing() })
      renderApp('/devices', backend)
      const user = userEvent.setup()
      const dialog = await openAdd(user)
      await fillRequired(user, dialog)
      await user.type(field(dialog, 'Certificate fingerprint (SHA-256)'), FP_A.match(/.{2}/g)?.join(':').toUpperCase() ?? '')
      expect(save(dialog)).toBeEnabled()

      await user.click(within(dialog).getByRole('button', { name: 'Test connection' }))
      expect(await within(dialog).findByText(/Does not match the fingerprint you entered/)).toBeInTheDocument()
      expect(within(dialog).queryByRole('checkbox', { name: 'I have verified this certificate' })).not.toBeInTheDocument()
      expect(backend.find('POST', /^\/vdcms\/test$/)[0]?.body).toMatchObject({ tls: { mode: 'pinned', fingerprint: FP_A } })

      await user.click(save(dialog))
      await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
      expect(create(backend)[0]?.body).toMatchObject({ tls: { mode: 'pinned', fingerprint: FP_A } })
    })
  })

  describe('validation and server errors', () => {
    it('checks required fields in the browser without a request', async () => {
      const backend = createFakeBackend({ vdcms: existing() })
      renderApp('/devices', backend)
      const user = userEvent.setup()
      const dialog = await openAdd(user)
      await user.click(within(dialog).getByRole('radio', { name: 'Skip verification (insecure)' }))
      await user.clear(field(dialog, 'REST port'))
      await user.type(field(dialog, 'REST port'), '70000')
      await user.click(save(dialog))
      expect(within(dialog).getByText('Enter the IP address or host name of the device.')).toBeInTheDocument()
      expect(within(dialog).getByText('Enter a port between 1 and 65535.')).toBeInTheDocument()
      expect(within(dialog).getByText('Enter the user name.')).toBeInTheDocument()
      expect(within(dialog).getByText('Enter the password.')).toBeInTheDocument()
      expect(field(dialog, 'Management IP or host name')).toHaveAttribute('aria-invalid', 'true')
      expect(field(dialog, 'Management IP or host name')).toHaveFocus()
      expect(create(backend)).toHaveLength(0)
    })

    it('puts each 422 error next to its field, opens Advanced for hidden ones, and keeps the dialog open', async () => {
      const backend = createFakeBackend({ vdcms: existing() })
      renderApp('/devices', backend)
      const user = userEvent.setup()
      const dialog = await openAdd(user)
      await user.click(within(dialog).getByRole('radio', { name: 'Verify against trusted authorities' }))
      await fillRequired(user, dialog, 'bad host!')

      const real = backend.fetch.getMockImplementation()
      backend.fetch.mockImplementation((input, init) => {
        const url = typeof input === 'string' ? input : ''
        if (init?.method === 'POST' && url.endsWith('/vdcms')) {
          return Promise.resolve(
            new Response(
              JSON.stringify({
                status: 422,
                title: 'Unprocessable Entity',
                detail: 'invalid vDCM',
                errors: [
                  { field: 'mgmtHost', code: 'invalid', message: 'must be an IP address or host name, without scheme or path' },
                  { field: 'credentials.read.password', code: 'invalid', message: 'required, at most 256 characters' },
                  { field: 'metricsHostPort', code: 'invalid', message: 'must be between 1 and 65535' },
                  { field: 'ha.groupId', code: 'unknown', message: 'no such HA group' },
                ],
              }),
              { status: 422, headers: { 'Content-Type': 'application/problem+json' } },
            ),
          )
        }
        return real?.(input, init) ?? Promise.reject(new Error('no impl'))
      })

      await user.click(save(dialog))
      expect(await within(dialog).findByText('must be an IP address or host name, without scheme or path')).toBeInTheDocument()
      const host = field(dialog, 'Management IP or host name')
      expect(host).toHaveAttribute('aria-invalid', 'true')
      expect(host).toHaveAccessibleDescription('must be an IP address or host name, without scheme or path')
      expect(host).toHaveFocus()
      expect(field(dialog, 'Read password')).toHaveAccessibleDescription('required, at most 256 characters')
      // Advanced was collapsed; the failing field must be visible.
      expect(field(dialog, 'Host metrics port')).toHaveAttribute('aria-invalid', 'true')
      expect(within(dialog).getByText('Advanced').closest('details')).toHaveAttribute('open')
      // A field the form has no input for is not lost.
      expect(within(dialog).getByRole('alert')).toHaveTextContent('ha.groupId: no such HA group')
      expect(screen.getByRole('dialog', { name: 'Add device' })).toBeInTheDocument()

      // Typing in a field clears that field's error only.
      await user.type(host, 'x')
      expect(host).not.toHaveAttribute('aria-invalid', 'true')
      expect(field(dialog, 'Read password')).toHaveAttribute('aria-invalid', 'true')
    })

    it('reports a duplicate address (409) on the address field', async () => {
      const backend = createFakeBackend({ vdcms: existing() })
      renderApp('/devices', backend)
      const user = userEvent.setup()
      const dialog = await openAdd(user)
      await user.click(within(dialog).getByRole('radio', { name: 'Skip verification (insecure)' }))
      await fillRequired(user, dialog, '10.0.0.1')
      await user.click(save(dialog))
      expect(await within(dialog).findByText('a device with this address and port is already registered')).toBeInTheDocument()
      expect(field(dialog, 'Management IP or host name')).toHaveAttribute('aria-invalid', 'true')
      expect(screen.getByRole('dialog', { name: 'Add device' })).toBeInTheDocument()
    })

    it('shows a connection test that the server rejects as field errors', async () => {
      const backend = createFakeBackend({ vdcms: existing() })
      renderApp('/devices', backend)
      const user = userEvent.setup()
      const dialog = await openAdd(user)
      await user.click(within(dialog).getByRole('radio', { name: 'Skip verification (insecure)' }))
      await fillRequired(user, dialog, 'bad host!')
      await user.click(within(dialog).getByRole('button', { name: 'Test connection' }))
      expect(await within(dialog).findByText(/must be an IP address or host name/)).toBeInTheDocument()
    })
  })

  it('closes with Cancel and starts clean the next time', async () => {
    renderApp('/devices', createFakeBackend({ vdcms: existing() }))
    const user = userEvent.setup()
    let dialog = await openAdd(user)
    await user.type(field(dialog, 'Management IP or host name'), '10.9.9.9')
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    dialog = await openAdd(user)
    expect(field(dialog, 'Management IP or host name')).toHaveValue('')
  })
})
