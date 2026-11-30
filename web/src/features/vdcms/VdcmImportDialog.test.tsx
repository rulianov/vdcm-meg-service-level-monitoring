import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createFakeBackend, vdcmFixture } from '@/test/fakeVdcmApi'
import {
  importPlanFixture,
  importRowFixture,
  type FakeVdcmImportOptions,
} from '@/test/fakeVdcmImportApi'
import { renderApp } from '@/test/renderApp'
import type { Role } from '@/domain/roles'

let created: string[] = []
let clicked: { download: string; href: string }[] = []

beforeEach(() => {
  created = []
  clicked = []
  // jsdom has no object URLs and does not follow downloads: record them.
  vi.stubGlobal(
    'URL',
    Object.assign(URL, {
      createObjectURL: (b: Blob) => {
        created.push(`blob:${b.size}`)
        return `blob:fake-${created.length}`
      },
      revokeObjectURL: () => undefined,
    }),
  )
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
    clicked.push({ download: this.download, href: this.href })
  })
})

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const fleet = () => [
  vdcmFixture({ id: 'a', name: 'Alpha', mgmtHost: '10.0.0.1' }),
  vdcmFixture({ id: 'c', name: 'Same', mgmtHost: '10.0.0.3' }),
]

function setup(role: Role, vdcmImport?: FakeVdcmImportOptions) {
  const backend = createFakeBackend({ role, vdcms: fleet(), ...(vdcmImport && { vdcmImport }) })
  renderApp('/devices', backend)
  return backend
}

const file = (name = 'devices.xlsx') => new File(['PK\u0003\u0004 workbook bytes'], name, { type: 'application/octet-stream' })

async function openDialog() {
  await screen.findByText('Alpha')
  await userEvent.click(screen.getByRole('button', { name: /Import…/ }))
  return screen.findByRole('dialog', { name: 'Import devices from Excel' })
}

async function chooseFile(dialog: HTMLElement, f = file()) {
  await userEvent.upload(within(dialog).getByLabelText(/Excel \(\.xlsx\) or CSV file/), f)
}

describe('Excel export', () => {
  it('downloads the workbook for any role, through the session', async () => {
    const backend = setup('viewer')
    await screen.findByText('Alpha')
    expect(screen.queryByRole('button', { name: /Import…/ })).not.toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Export Excel' }))
    await waitFor(() => { expect(clicked).toHaveLength(1) })
    expect(clicked[0]?.download).toBe('vdcms-20261106-103000.xlsx')
    expect(backend.find('GET', /^\/vdcms\/export\.xlsx$/)).toHaveLength(1)
    expect(created).toHaveLength(1)
  })

  it('reports a failed export instead of saving an error page', async () => {
    setup('operator', { downloadFailure: { status: 500, detail: 'could not build the workbook' } })
    await screen.findByText('Alpha')
    await userEvent.click(screen.getByRole('button', { name: 'Export Excel' }))
    expect(await screen.findByText('could not build the workbook')).toBeInTheDocument()
    expect(clicked).toHaveLength(0)
  })
})

describe('Excel import', () => {
  it.each<Role>(['viewer', 'operator', 'engineer'])('is not offered to a %s', async (role) => {
    setup(role)
    await screen.findByText('Alpha')
    expect(screen.queryByRole('button', { name: /Import…/ })).not.toBeInTheDocument()
  })

  it('checks the file at once, shows the plan per row, and applies it only after the explicit confirmation', async () => {
    const backend = setup('admin')
    const dialog = await openDialog()
    // Before a file: the promise about devices that are not in the file is already on screen.
    expect(within(dialog).getByText(/devices that are not in the file are not changed/)).toBeInTheDocument()
    expect(within(dialog).queryByRole('table')).not.toBeInTheDocument()

    await chooseFile(dialog)
    const table = await within(dialog).findByRole('table', { name: 'Import plan' })
    // The dry run: no confirm, no plan id, CSRF header present.
    expect(backend.vdcmImport.uploads).toEqual([{ fileName: 'devices.xlsx', fileSize: expect.any(Number) as number, dryRun: true, confirm: null, planId: null }])
    expect(backend.find('POST', /^\/vdcms\/import$/)[0]?.csrf).toBe('csrf-1')

    const counts = within(dialog).getByRole('list', { name: 'Summary' })
    expect(within(counts).getByText('Create').closest('li')).toHaveTextContent('1')
    expect(within(counts).getByText('Update').closest('li')).toHaveTextContent('1')
    expect(within(counts).getByText('Unchanged').closest('li')).toHaveTextContent('1')
    expect(within(counts).getByText('Error').closest('li')).toHaveTextContent('0')

    const rows = within(table).getAllByRole('row').slice(1)
    expect(rows).toHaveLength(3)
    expect(within(rows[0] as HTMLElement).getByText('Create')).toBeInTheDocument()
    expect(rows[0]).toHaveTextContent('Brand new')
    expect(rows[0]).toHaveTextContent('the device certificate will be read and pinned')
    expect(rows[1]).toHaveTextContent('Name: Alpha → Renamed')
    // A password change is announced without any value.
    expect(rows[1]).toHaveTextContent('Password: will be replaced (value not shown)')
    expect(within(rows[2] as HTMLElement).getByText('Unchanged')).toBeInTheDocument()

    // Nothing is stored yet, and Apply is locked until the confirmation is ticked.
    const apply = within(dialog).getByRole('button', { name: 'Apply 2 changes' })
    expect(apply).toBeDisabled()
    expect(backend.vdcmImport.uploads.filter((u) => !u.dryRun)).toHaveLength(0)
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /devices not in the file are not changed or removed/ }))
    expect(apply).toBeEnabled()
    await userEvent.click(apply)

    expect(await within(dialog).findByRole('region', { name: 'Import result' })).toHaveTextContent('1 created, 1 updated, 1 unchanged')
    expect(backend.vdcmImport.uploads[1]).toMatchObject({ dryRun: false, confirm: 'true', planId: 'plan-1' })
    // Done: close, and the list shows the new device.
    await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    expect(await screen.findByText('Brand new')).toBeInTheDocument()
  })

  it('does not offer to apply a file with errors, and says what to do', async () => {
    const rows = [
      importRowFixture({ row: 2, action: 'create' }),
      importRowFixture({ row: 3, action: 'error', name: 'Bad', mgmtHost: 'http://x', errors: [{ field: 'mgmt_host', message: 'must be an IP address or host name, without scheme or path' }] }),
    ]
    const backend = setup('admin', { rows })
    const dialog = await openDialog()
    await chooseFile(dialog)
    expect(await within(dialog).findByRole('alert')).toHaveTextContent('1 row has errors. Nothing can be imported until every row is valid')
    expect(within(dialog).getByText('Management host:')).toBeInTheDocument()
    expect(within(dialog).getByText(/must be an IP address or host name/)).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: 'Apply 1 change' })).toBeDisabled()
    expect(within(dialog).queryByRole('checkbox', { name: /devices not in the file/ })).not.toBeInTheDocument()
    expect(backend.vdcmImport.uploads.every((u) => u.dryRun)).toBe(true)
  })

  it('shows why a file was refused', async () => {
    setup('admin', { fileError: { status: 422, detail: 'the header row has no "Management host" column' } })
    const dialog = await openDialog()
    await chooseFile(dialog, file('list.csv'))
    expect(await within(dialog).findByRole('alert')).toHaveTextContent('the header row has no "Management host" column')
    expect(within(dialog).queryByRole('table')).not.toBeInTheDocument()
    expect(within(dialog).queryByRole('checkbox', { name: /devices not in the file/ })).not.toBeInTheDocument()
  })

  it('says so when there is nothing to change', async () => {
    setup('admin', { rows: [importRowFixture({ row: 2, action: 'unchanged' })] })
    const dialog = await openDialog()
    await chooseFile(dialog)
    expect(await within(dialog).findByText(/Nothing to import/)).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: 'Apply' })).toBeDisabled()
  })

  it('shows the new plan and asks again when the registry changed since the preview', async () => {
    const changed = importPlanFixture([importRowFixture({ row: 2, action: 'update', name: 'Now an update', changes: [{ field: 'enabled', from: 'true', to: 'false' }] })], { planId: 'plan-2' })
    setup('admin', { applyFailure: { status: 409, detail: 'the registry changed since the preview: review the new plan and apply again', plan: changed } })
    const dialog = await openDialog()
    await chooseFile(dialog)
    await within(dialog).findByRole('table', { name: 'Import plan' })
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /devices not in the file/ }))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Apply 2 changes' }))

    expect(await within(dialog).findByText(/the registry changed since the preview/)).toBeInTheDocument()
    expect(within(dialog).getByText('Now an update')).toBeInTheDocument()
    expect(within(dialog).getByRole('checkbox', { name: /devices not in the file/ })).not.toBeChecked()
    expect(within(dialog).getByRole('button', { name: 'Apply 1 change' })).toBeDisabled()
    expect(within(dialog).queryByRole('region', { name: 'Import result' })).not.toBeInTheDocument()
  })

  it('shows a long plan in part and the rest on request', async () => {
    const rows = Array.from({ length: 250 }, (_, i) => importRowFixture({ row: i + 2 }))
    setup('admin', { rows })
    const dialog = await openDialog()
    await chooseFile(dialog)
    const table = await within(dialog).findByRole('table', { name: 'Import plan' })
    expect(within(table).getAllByRole('row')).toHaveLength(201)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Show all 250 rows' }))
    expect(within(table).getAllByRole('row')).toHaveLength(251)
  })

  it('can hide the unchanged rows', async () => {
    setup('admin')
    const dialog = await openDialog()
    await chooseFile(dialog)
    const table = await within(dialog).findByRole('table', { name: 'Import plan' })
    await userEvent.click(within(dialog).getByRole('checkbox', { name: 'Hide unchanged rows' }))
    expect(within(table).getAllByRole('row')).toHaveLength(3) // header + create + update
  })

  it('downloads the template from the dialog', async () => {
    const backend = setup('admin')
    const dialog = await openDialog()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Download template' }))
    await waitFor(() => { expect(clicked).toHaveLength(1) })
    expect(clicked[0]?.download).toBe('vdcm-import-template.xlsx')
    expect(backend.find('GET', /import-template\.xlsx$/)).toHaveLength(1)
  })

  it('closes with Escape while idle and can be reopened from the keyboard', async () => {
    setup('admin')
    const dialog = await openDialog()
    expect(dialog).toBeInTheDocument()
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    const button = screen.getByRole('button', { name: /Import…/ })
    button.focus()
    await userEvent.keyboard('{Enter}')
    expect(await screen.findByRole('dialog', { name: 'Import devices from Excel' })).toBeInTheDocument()
  })
})
