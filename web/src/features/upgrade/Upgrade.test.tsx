import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { CHUNK_BYTES, type JobRequest, type StartRequest } from '@/api/upgrade'
import type { Role } from '@/domain/roles'
import { createFakeBackend, vdcmFixture } from '@/test/fakeVdcmApi'
import { packageFixture, type FakeUpgradeOptions } from '@/test/fakeUpgradeApi'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const priv = { read: { username: 'guest', passwordSet: true }, privileged: { username: 'rest', passwordSet: true } }
const MAIN = '10000000-0000-0000-0000-000000000001'
const BACKUP = '10000000-0000-0000-0000-000000000002'
const SOLO = '10000000-0000-0000-0000-000000000003'

const fleet = () => [
  vdcmFixture({ id: MAIN, name: 'xcoder-main', swVersion: 'V26.01.01', credentials: priv, nodeActiveState: 'Active', ha: { groupId: 'g1', role: 'main', groupName: 'pair-1' } }),
  vdcmFixture({ id: BACKUP, name: 'xcoder-backup', swVersion: 'V26.01.01', credentials: priv, nodeActiveState: 'Inactive', ha: { groupId: 'g1', role: 'backup', groupName: 'pair-1' } }),
  vdcmFixture({ id: SOLO, name: 'solo', swVersion: 'V26.01.01', credentials: priv }),
]

function open(path: string, role: Role = 'admin', upgrade: FakeUpgradeOptions = {}) {
  const backend = createFakeBackend({ vdcms: fleet(), role, upgrade })
  renderApp(path, backend)
  return backend
}

const lastBody = (backend: ReturnType<typeof createFakeBackend>, method: string, re: RegExp): unknown => {
  const list = backend.find(method, re)
  return list[list.length - 1]?.body
}

describe('Upgrades page', () => {
  it('plans an HA-aware upgrade: standby first, the active main pauses for the switch-over', async () => {
    const user = userEvent.setup()
    const backend = open('/upgrades')
    await screen.findByRole('heading', { name: 'Software upgrade' }, { timeout: 5000 })
    expect(await screen.findByText(/vdcm-installer-online-26.1.3-100.el9.zip/, {}, { timeout: 5000 })).toBeInTheDocument()
    expect(screen.getByText(/17.00 GB free/)).toBeInTheDocument()

    const form = screen.getByRole('region', { name: 'New upgrade' })
    await user.click(await within(form).findByLabelText(/xcoder-main/))
    await user.click(within(form).getByLabelText(/xcoder-backup/))
    expect(within(form).getByRole('radio', { name: /HA-aware rolling/ })).toBeChecked()
    await user.click(within(form).getByRole('button', { name: 'Preview the order' }))
    const order = await within(form).findByLabelText('Planned order')
    const steps = within(order).getAllByRole('listitem')
    expect(steps[0]).toHaveTextContent('xcoder-backup')
    expect(steps[1]).toHaveTextContent('xcoder-main')
    expect(steps[1]).toHaveTextContent(/pause for switch-over/)

    // Creating needs a reason.
    const create = within(form).getByRole('button', { name: 'Create the upgrade job' })
    expect(create).toBeDisabled()
    await user.type(within(form).getByLabelText(/Reason/), 'quarterly release')
    await user.click(create)
    const body = lastBody(backend, 'POST', /\/upgrade\/jobs$/) as JobRequest
    expect(body.vdcmIds).toEqual([MAIN, BACKUP])
    expect(body.options.strategy).toBe('ha_rolling')
    expect(body.reason).toBe('quarterly release')

    // The job: dry run, then start with a confirmation.
    const start = await screen.findByRole('button', { name: /Start upgrade/ }, { timeout: 5000 })
    expect(start).toBeDisabled()
    await user.click(screen.getByRole('button', { name: /Dry run/ }))
    expect(await screen.findByText(/ready to start/)).toBeInTheDocument()
    expect(screen.getAllByText(/does not report free disk/).length).toBeGreaterThan(0)
    await waitFor(() => {
      expect(screen.getByRole('button', { name: /Start upgrade/ })).toBeEnabled()
    })
    await user.click(screen.getByRole('button', { name: /Start upgrade/ }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Start the upgrade' })
    expect(within(dialog).getByText(/no automatic rollback/)).toBeInTheDocument()
    expect(within(dialog).getByRole('checkbox', { name: /Mute the alarms/ })).toBeChecked()
    await user.click(within(dialog).getByRole('button', { name: 'Upgrade now' }))
    await waitFor(() => {
      expect(backend.find('POST', /\/start$/)).toHaveLength(1)
    })
    expect(lastBody(backend, 'POST', /\/start$/) as StartRequest).toEqual({ confirm: true, muteAlarms: true })
  })

  it('bulk needs the on-air acknowledgement and the typed word', async () => {
    const user = userEvent.setup()
    const backend = open('/upgrades')
    const form = await screen.findByRole('region', { name: 'New upgrade' }, { timeout: 5000 })
    await user.click(await within(form).findByLabelText(/xcoder-main/))
    await user.click(within(form).getByLabelText(/solo/))
    await user.click(within(form).getByRole('radio', { name: /Bulk/ }))
    const preview = within(form).getByRole('button', { name: 'Preview the order' })
    expect(preview).toBeDisabled()
    await user.click(within(form).getByRole('checkbox', { name: /services go off air/ }))
    await user.click(preview)
    expect(await within(form).findByText(/restart at the same time/)).toBeInTheDocument()
    await user.type(within(form).getByLabelText(/Reason/), 'emergency fix')
    await user.click(within(form).getByRole('button', { name: 'Create the upgrade job' }))
    await user.click(await screen.findByRole('button', { name: /Dry run/ }, { timeout: 5000 }))
    await screen.findByText(/ready to start/)
    await user.click(screen.getByRole('button', { name: /Start upgrade/ }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Start a BULK upgrade' })
    const go = within(dialog).getByRole('button', { name: 'Upgrade now' })
    expect(go).toBeDisabled()
    await user.type(within(dialog).getByLabelText(/Type BULK/), 'bulk')
    expect(go).toBeEnabled()
    await user.click(go)
    await waitFor(() => {
      expect(backend.find('POST', /\/start$/)).toHaveLength(1)
    })
  })

  it('previews a plan with nothing to warn about, even when the monitor sends warnings: null', async () => {
    const user = userEvent.setup()
    open('/upgrades', 'admin', { nullWarnings: true })
    const form = await screen.findByRole('region', { name: 'New upgrade' }, { timeout: 5000 })
    await user.click(await within(form).findByLabelText(/solo/))
    await user.click(within(form).getByRole('radio', { name: /Single device/ }))
    await user.click(within(form).getByRole('button', { name: 'Preview the order' }))
    const order = await within(form).findByLabelText('Planned order')
    expect(within(order).getAllByRole('listitem')[0]).toHaveTextContent('solo')
    // The page is still there (it used to fall over into "Something went wrong") and the job can be created.
    expect(screen.queryByText('Something went wrong')).not.toBeInTheDocument()
    await user.type(within(form).getByLabelText(/Reason/), 'x')
    expect(within(form).getByRole('button', { name: 'Create the upgrade job' })).toBeEnabled()
  })

  it('the preview shows the package, the settings and each device\'s version before and after', async () => {
    const user = userEvent.setup()
    open('/upgrades')
    const form = await screen.findByRole('region', { name: 'New upgrade' }, { timeout: 5000 })
    await user.click(await within(form).findByLabelText(/solo/))
    await user.click(within(form).getByRole('radio', { name: /Single device/ }))
    await user.click(within(form).getByRole('button', { name: 'Preview the order' }))
    const order = await within(form).findByLabelText('Planned order')
    expect(order).toHaveTextContent('vdcm-installer-online-26.1.3-100.el9.zip')
    expect(order).toHaveTextContent('installs 26.1.3')
    expect(order).toHaveTextContent('Single device')
    expect(order).toHaveTextContent('1 device in 1 step')
    expect(order).toHaveTextContent('wait 300 s after each device')
    expect(order).toHaveTextContent('if a device fails: stop the job')
    expect(order).toHaveTextContent('open critical alarms: not allowed')
    expect(order).toHaveTextContent('V26.01.01 → 26.1.3')
    expect(order).not.toHaveTextContent(/already runs/)
  })

  it('the preview says when a device already runs the package version', async () => {
    const user = userEvent.setup()
    open('/upgrades', 'admin', { packages: [packageFixture({ version: '26.1.1' })] })
    const form = await screen.findByRole('region', { name: 'New upgrade' }, { timeout: 5000 })
    await user.click(await within(form).findByLabelText(/solo/))
    await user.click(within(form).getByRole('radio', { name: /Single device/ }))
    await user.click(within(form).getByRole('button', { name: 'Preview the order' }))
    const order = await within(form).findByLabelText('Planned order')
    expect(order).toHaveTextContent(/solo already runs V26.01.01: this package installs the same version/)
  })

  it('a blocked dry run keeps Start disabled', async () => {
    const user = userEvent.setup()
    open('/upgrades', 'admin', { blocked: [MAIN] })
    const form = await screen.findByRole('region', { name: 'New upgrade' }, { timeout: 5000 })
    await user.click(await within(form).findByLabelText(/xcoder-main/))
    await user.click(within(form).getByRole('radio', { name: /Single device/ }))
    await user.click(within(form).getByRole('button', { name: 'Preview the order' }))
    await within(form).findByLabelText('Planned order')
    await user.type(within(form).getByLabelText(/Reason/), 'x')
    await user.click(within(form).getByRole('button', { name: 'Create the upgrade job' }))
    await user.click(await screen.findByRole('button', { name: /Dry run/ }, { timeout: 5000 }))
    expect(await screen.findByText(/— blocked/)).toBeInTheDocument()
    expect(screen.getByText(/the partner is not reachable/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /Start upgrade/ })).toBeDisabled()
  })

  it('an engineer follows upgrades but gets no upload, form or actions', async () => {
    const backend = open('/upgrades', 'engineer')
    await screen.findByRole('heading', { name: 'Software upgrade' }, { timeout: 5000 })
    expect(screen.getByText(/need an administrator/)).toBeInTheDocument()
    expect(screen.queryByRole('region', { name: 'New upgrade' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Upload/ })).not.toBeInTheDocument()
    expect(await screen.findByText('No upgrades yet')).toBeInTheDocument()
    expect(backend.writes()).toHaveLength(0)
  })

  it('a viewer has no Upgrades page', async () => {
    open('/upgrades', 'viewer')
    await waitFor(() => {
      expect(screen.queryByRole('heading', { name: 'Software upgrade' })).not.toBeInTheDocument()
    })
    expect(screen.queryByRole('link', { name: 'Upgrades' })).not.toBeInTheDocument()
  })
})

describe('Upgrade tab of a device', () => {
  it('shows the version, the backups to download, and pulls a backup on demand', async () => {
    const user = userEvent.setup()
    const backend = open(`/devices/${SOLO}?tab=upgrade`, 'admin', {
      backups: [{ id: 'b1', vdcmId: SOLO, fileName: 'solo_V26.01.01_20261120.tgz', sizeBytes: 52_000, sha256: 'c'.repeat(64), createdBy: 'admin', createdAt: '2026-11-20T10:00:00Z' }],
    })
    expect(await screen.findByText('solo_V26.01.01_20261120.tgz', {}, { timeout: 5000 })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Download' })).toHaveAttribute('href', '/api/v1/upgrade/backups/b1/download')
    expect(screen.getByRole('link', { name: /Plan an upgrade/ })).toHaveAttribute('href', expect.stringContaining('/upgrades'))
    await user.click(screen.getByRole('button', { name: 'Back up now' }))
    await waitFor(() => {
      expect(backend.find('POST', /\/vdcms\/.+\/backups$/)).toHaveLength(1)
    })
  })
})

describe('Package upload', () => {
  const NAME = 'vdcm-installer-online-26.1.3-103.rocky9.zip'
  const zip = (bytes = 3000, name = NAME) => new File([new Uint8Array(bytes)], name, { type: 'application/zip' })
  const form = async () => screen.findByRole('form', { name: 'Upload a package' }, { timeout: 5000 })
  const picker = () => screen.getByLabelText('Installer file')

  it('starts with one obvious button; Upload waits for a file and says so', async () => {
    open('/upgrades')
    const f = within(await form())
    const choose = f.getByRole('button', { name: 'Choose installer file…' })
    expect(choose).toBeEnabled()
    expect(f.getByText(/No file chosen/)).toBeInTheDocument()
    const upload = f.getByRole('button', { name: 'Upload' })
    expect(upload).toBeDisabled()
    expect(upload).toHaveAccessibleDescription('Choose the installer file first.')
    // The native input is out of the way: not focusable, nothing to tab to but the button.
    expect(picker()).toHaveAttribute('tabindex', '-1')
  })

  it('the button opens the file picker', async () => {
    const user = userEvent.setup()
    open('/upgrades')
    const f = within(await form())
    const clicked = vi.fn()
    picker().addEventListener('click', clicked)
    await user.click(f.getByRole('button', { name: 'Choose installer file…' }))
    expect(clicked).toHaveBeenCalledTimes(1)
  })

  it('choosing a file shows it but does not upload; Upload needs the version', async () => {
    const user = userEvent.setup()
    const backend = open('/upgrades')
    const f = within(await form())
    await user.upload(picker(), zip(3000))
    expect(f.getByText(NAME)).toBeInTheDocument()
    expect(f.getByText('3 kB')).toBeInTheDocument()
    expect(f.getByLabelText(/Version it installs/)).toHaveValue('26.1.3') // read from the file name
    expect(f.getByRole('button', { name: 'Choose another file…' })).toBeEnabled()
    expect(f.getByRole('button', { name: 'Upload' })).toBeEnabled()
    expect(backend.find('POST', /\/upgrade\/packages$/)).toHaveLength(0)

    await user.clear(f.getByLabelText(/Version it installs/))
    expect(f.getByRole('button', { name: 'Upload' })).toBeDisabled()
    expect(f.getByRole('button', { name: 'Upload' })).toHaveAccessibleDescription('Enter the version it installs.')
    await user.type(f.getByLabelText(/Version it installs/), '26.1.4')
    expect(f.getByRole('button', { name: 'Upload' })).toBeEnabled()
    // A version the user typed is not overwritten by the next file.
    await user.upload(picker(), zip(3000, 'vdcm-installer-27.0.0-1.zip'))
    expect(f.getByLabelText(/Version it installs/)).toHaveValue('26.1.4')
  })

  it('uploads, then shows the done state and where to go next', async () => {
    const user = userEvent.setup()
    const scroll = vi.fn()
    Element.prototype.scrollIntoView = scroll
    const backend = open('/upgrades')
    const f = within(await form())
    await user.upload(picker(), zip(3000))
    await user.type(f.getByLabelText(/SHA-256/), 'D'.repeat(64))
    await user.click(f.getByRole('button', { name: 'Upload' }))
    const done = await f.findByText('Upload complete and checked.', {}, { timeout: 5000 })
    expect(done).toBeInTheDocument()
    expect(f.getByText(/The SHA-256 matches the one you entered/)).toBeInTheDocument()
    expect(f.getByText(/Next: under New upgrade/)).toBeInTheDocument()
    const post = lastBody(backend, 'POST', /\/upgrade\/packages$/)
    expect(post).toEqual({ fileName: NAME, sizeBytes: 3000, sha256: 'd'.repeat(64), version: '26.1.3' })
    expect(backend.find('PUT', /\/content$/)).toHaveLength(1)
    // The form is ready for another file, and the new package is in the list.
    expect(f.getByText(/No file chosen/)).toBeInTheDocument()
    await waitFor(() => {
      expect(screen.getAllByText('Ready, checksum verified')).toHaveLength(2) // the fixture package and the new one
    })
    await user.click(f.getByRole('button', { name: 'Go to New upgrade' }))
    expect(scroll).toHaveBeenCalled()
    expect(screen.getByRole('region', { name: 'New upgrade' })).toHaveFocus()
  }, 20000)

  it('refuses a file that is not a .zip', async () => {
    const user = userEvent.setup({ applyAccept: false })
    open('/upgrades')
    const f = within(await form())
    await user.upload(picker(), zip(3000, 'installer.tar.gz'))
    expect(f.getByRole('button', { name: 'Upload' })).toBeDisabled()
    expect(f.getByText('Only a .zip installer can be uploaded.')).toBeInTheDocument()
    await user.upload(picker(), zip(3000))
    expect(f.getByRole('button', { name: 'Upload' })).toBeEnabled()
  })

  it('warns when the package disk has no room', async () => {
    const user = userEvent.setup()
    open('/upgrades', 'admin', { storage: { freeBytes: 2 * 1024 ** 3 + 100 } })
    const f = within(await form())
    await user.upload(picker(), zip(3000))
    expect(f.getByRole('button', { name: 'Upload' })).toBeDisabled()
    expect(f.getByText(/Not enough free space/)).toBeInTheDocument()
  })

  it('shows the monitor’s refusal of a wrong SHA-256', async () => {
    const user = userEvent.setup()
    open('/upgrades', 'admin', { uploadSha: 'f'.repeat(64) })
    const f = within(await form())
    await user.upload(picker(), zip(3000))
    await user.type(f.getByLabelText(/SHA-256/), 'a'.repeat(64))
    await user.click(f.getByRole('button', { name: 'Upload' }))
    expect(await f.findByRole('alert', {}, { timeout: 5000 })).toHaveTextContent(/SHA-256 of the file differs/)
    expect(f.queryByText('Upload complete and checked.')).not.toBeInTheDocument()
  })

  it('does not accept a malformed SHA-256', async () => {
    const user = userEvent.setup()
    open('/upgrades')
    const f = within(await form())
    await user.upload(picker(), zip(3000))
    await user.type(f.getByLabelText(/SHA-256/), 'xyz')
    expect(f.getByRole('button', { name: 'Upload' })).toBeDisabled()
    expect(f.getByText('A SHA-256 is 64 hexadecimal characters.')).toBeInTheDocument()
  })

  it('Pause keeps what was sent; Resume sends only the rest', async () => {
    const user = userEvent.setup()
    const backend = open('/upgrades')
    backend.upgrade.holdFrom(CHUNK_BYTES) // the second chunk hangs
    const f = within(await form())
    await user.upload(picker(), zip(2 * CHUNK_BYTES + 10))
    await user.click(f.getByRole('button', { name: 'Upload' }))
    const bar = await f.findByRole('progressbar', { name: 'Upload progress' }, { timeout: 15000 })
    await waitFor(
      () => {
        expect(bar).toHaveAttribute('aria-valuenow', String(CHUNK_BYTES))
      },
      { timeout: 15000 },
    )
    expect(f.getByRole('button', { name: 'Cancel and discard' })).toBeInTheDocument()
    expect(f.queryByRole('button', { name: 'Upload' })).not.toBeInTheDocument()
    await user.click(f.getByRole('button', { name: 'Pause' }))
    expect(await f.findByText(/Paused at 8\.4 MB of 16\.8 MB/, {}, { timeout: 15000 })).toBeInTheDocument()
    expect(f.queryByRole('button', { name: 'Pause' })).not.toBeInTheDocument()

    backend.upgrade.release()
    await user.click(await f.findByRole('button', { name: 'Resume upload' }))
    expect(await f.findByText('Upload complete and checked.', {}, { timeout: 15000 })).toBeInTheDocument()
    expect(backend.find('POST', /\/upgrade\/packages$/)).toHaveLength(1) // no second package: it continued
    const offsets = backend.find('PUT', /\/content$/).map((r) => r.query.get('offset'))
    // The held second chunk never reached the monitor; Resume asks again from where the monitor stands.
    expect(offsets).toEqual(['0', String(CHUNK_BYTES), String(CHUNK_BYTES), String(2 * CHUNK_BYTES)])
    expect(backend.upgrade.packages[0]?.state).toBe('ready')
  }, 30000)

  it('Cancel stops the upload and deletes the part that was sent', async () => {
    const user = userEvent.setup()
    const backend = open('/upgrades')
    backend.upgrade.holdFrom(CHUNK_BYTES)
    const f = within(await form())
    await user.upload(picker(), zip(2 * CHUNK_BYTES + 10))
    await user.click(f.getByRole('button', { name: 'Upload' }))
    const bar = await f.findByRole('progressbar', {}, { timeout: 15000 })
    await waitFor(
      () => {
        expect(bar).toHaveAttribute('aria-valuenow', String(CHUNK_BYTES))
      },
      { timeout: 15000 },
    )
    await user.click(f.getByRole('button', { name: 'Cancel and discard' }))
    expect(await f.findByText(/Upload cancelled. What had been sent was deleted/, {}, { timeout: 15000 })).toBeInTheDocument()
    expect(backend.find('DELETE', /\/upgrade\/packages\/up-/)).toHaveLength(1)
    expect(backend.upgrade.packages.some((p) => p.state === 'uploading')).toBe(false)
    expect(f.getByRole('button', { name: 'Upload' })).toBeEnabled()
  }, 30000)

  it('after a reload it says what is partial and to choose the same file', async () => {
    const user = userEvent.setup()
    const partial = packageFixture({ id: 'p-part', fileName: NAME, sizeBytes: 3000, receivedBytes: 1000, state: 'uploading', sha256: undefined, version: '26.1.3', expectedSha256: undefined })
    const backend = open('/upgrades', 'admin', { packages: [partial] })
    const f = within(await form())
    const note = await f.findByText(/An upload was not finished/, {}, { timeout: 5000 })
    expect(note.parentElement).toHaveTextContent(/choose the same file again/)
    expect(note.parentElement).toHaveTextContent(`${NAME}1 kB of 3 kB received`)
    expect(f.getByRole('button', { name: 'Upload' })).toBeDisabled()

    // The same file: it continues, and nothing new is created.
    await user.upload(picker(), zip(3000))
    expect(f.getByText(/already on the monitor/)).toBeInTheDocument()
    expect(f.getByLabelText(/Version it installs/)).toBeDisabled()
    await user.click(f.getByRole('button', { name: 'Resume upload' }))
    expect(await f.findByText('Upload complete and checked.', {}, { timeout: 5000 })).toBeInTheDocument()
    expect(backend.find('POST', /\/upgrade\/packages$/)).toHaveLength(0)
    expect(backend.find('PUT', /\/content$/).map((r) => r.query.get('offset'))).toEqual(['1000'])
  })

  it('a partial upload can be discarded from the notice, after a confirmation', async () => {
    const user = userEvent.setup()
    const partial = packageFixture({ id: 'p-part', fileName: NAME, sizeBytes: 3000, receivedBytes: 1000, state: 'uploading', version: '26.1.3' })
    const backend = open('/upgrades', 'admin', { packages: [partial] })
    const f = within(await form())
    await user.click(await f.findByRole('button', { name: `Discard the partial upload of ${NAME}` }, { timeout: 5000 }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Delete the package' })
    await user.click(within(dialog).getByRole('button', { name: 'Delete' }))
    await waitFor(() => {
      expect(backend.find('DELETE', /\/upgrade\/packages\/p-part$/)).toHaveLength(1)
    })
  })

  it('a file of the same name but another size starts a new upload', async () => {
    const user = userEvent.setup()
    open('/upgrades', 'admin', { packages: [packageFixture({ id: 'p-part', fileName: NAME, sizeBytes: 5000, receivedBytes: 1000, state: 'uploading' })] })
    const f = within(await form())
    await f.findByText(/An upload was not finished/, {}, { timeout: 5000 })
    await user.upload(picker(), zip(3000))
    expect(f.getByText(/another size, so it was another file/)).toBeInTheDocument()
    expect(f.getByRole('button', { name: 'Upload' })).toBeEnabled()
  })

  it('with no directory configured there is no upload control, only the reason', async () => {
    open('/upgrades', 'admin', { storage: { error: 'no directory is configured' } })
    expect(await screen.findByText(/Uploads are off: no directory is configured/, {}, { timeout: 5000 })).toBeInTheDocument()
    expect(screen.queryByRole('form', { name: 'Upload a package' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Choose installer file…' })).not.toBeInTheDocument()
  })

  it('an engineer has no upload control', async () => {
    open('/upgrades', 'engineer')
    await screen.findByText(/Package disk/, {}, { timeout: 5000 })
    expect(screen.queryByRole('button', { name: 'Choose installer file…' })).not.toBeInTheDocument()
  })
})
