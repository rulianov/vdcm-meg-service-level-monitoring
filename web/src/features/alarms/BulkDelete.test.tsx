import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { SelectionBar } from '@/features/ack/SelectionBar'
import type { Role } from '@/domain/roles'
import { alarmFixture, createFakeBackend } from '@/test/fakeVdcmApi'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const bar = () => screen.getByRole('region', { name: 'Actions for the selected alarms' })
const pick = async (...names: string[]) => {
  for (const name of names) await userEvent.click(screen.getByRole('checkbox', { name: `Select ${name}` }))
}
const sentDeletes = (backend: ReturnType<typeof createFakeBackend>) => backend.find('POST', /^\/alarms\/delete$/)

/** Opens the page as `role`, ticks the alarms by name and opens the delete dialog from the bar. */
async function openDialog(role: Role, names: string[], extra: Parameters<typeof createFakeBackend>[0] = {}, path = '/alarms?state=all') {
  const backend = createFakeBackend({ ...labFleet(), ...extra, role })
  const app = renderApp(path, backend)
  await screen.findByText(names[0] ?? 'TS Loss')
  await pick(...names)
  await userEvent.click(within(bar()).getByRole('button', { name: 'Delete' }))
  return { backend, ...app }
}

const dialogFor = (title: string) => screen.findByRole('dialog', { name: title })

describe('Raw alarms: delete the selected alarms', () => {
  describe('role gating', () => {
    it.each(['engineer', 'admin'] as const)('offers Delete in the selection bar to an %s, in destructive styling', async (role) => {
      renderApp('/alarms', createFakeBackend({ ...labFleet(), role }))
      await screen.findByText('TS Loss')
      await pick('TS Loss')
      const del = within(bar()).getByRole('button', { name: 'Delete' })
      expect(del).toBeEnabled()
      expect(del).toHaveClass('bg-state-alarm')
      // Next to Acknowledge, before "Clear selection".
      const names = within(bar()).getAllByRole('button').map((b) => b.textContent)
      expect(names).toEqual(['Acknowledge', 'Delete', 'Clear selection'])
    })

    it.each(['operator', 'viewer'] as const)('does not offer Delete to a %s', async (role) => {
      renderApp('/alarms', createFakeBackend({ ...labFleet(), role }))
      await screen.findByText('TS Loss')
      if (role === 'operator') {
        await pick('TS Loss')
        expect(within(bar()).getByRole('button', { name: 'Acknowledge' })).toBeInTheDocument()
      } else {
        expect(screen.queryByRole('checkbox', { name: /Select/ })).not.toBeInTheDocument()
      }
      expect(screen.queryByRole('button', { name: 'Delete' })).not.toBeInTheDocument()
    })

    it('has Delete disabled, with a tooltip, when the bar is shown without a selection', () => {
      render(<SelectionBar count={0} what="alarm" onAcknowledge={() => undefined} onDelete={() => undefined} onClear={() => undefined} />)
      const del = screen.getByRole('button', { name: 'Delete' })
      expect(del).toBeDisabled()
      expect(del).toHaveAttribute('title', 'Select alarms to delete')
    })

    it('shows no Delete in a bar that is given no delete action', () => {
      render(<SelectionBar count={2} what="alarm" onAcknowledge={() => undefined} onClear={() => undefined} />)
      expect(screen.queryByRole('button', { name: 'Delete' })).not.toBeInTheDocument()
    })
  })

  describe('dialog', () => {
    it('states the count, how many are still active, and the keep-away choice (checked by default)', async () => {
      await openDialog('engineer', ['TS Loss', 'PTS Error', 'Input bitrate low'])
      const dialog = await dialogFor('Delete 3 alarms?')
      expect(dialog).toHaveTextContent('3 alarms will be deleted from the database permanently.')
      expect(dialog).toHaveTextContent('It cannot be undone.')
      expect(dialog).toHaveTextContent('Still active: 2 (1 open, 1 flapping).')
      const examples = within(dialog).getByRole('list', { name: 'Alarms to delete' })
      expect(within(examples).getAllByRole('listitem')).toHaveLength(3)
      expect(examples).toHaveTextContent('TS Loss on Alpha')
      const box = within(dialog).getByRole('checkbox', { name: 'Keep them away until the device stops reporting them' })
      expect(box).toBeChecked()
      expect(box).toHaveAccessibleDescription(/current condition stays hidden until it ends/)
      expect(box).toHaveAccessibleDescription(/comes back at the next poll as a new alarm and notifications fire again/)
      expect(box).toHaveAccessibleDescription(/2 alarms that are still raised/)
      expect(within(dialog).getByRole('button', { name: 'Delete 3 alarms' })).toBeDisabled()
    })

    it('says so when none of the selected alarms is active, and offers no keep-away choice', async () => {
      await openDialog('engineer', ['Input bitrate low'])
      const dialog = await dialogFor('Delete 1 alarm?')
      expect(dialog).toHaveTextContent('1 alarm will be deleted from the database permanently.')
      expect(dialog).toHaveTextContent('None of them is still active: all are cleared.')
      expect(within(dialog).queryByRole('checkbox')).not.toBeInTheDocument()
    })

    it('counts a clearing alarm as active but offers no keep-away choice for it alone', async () => {
      const alarms = [alarmFixture({ id: 'cl', name: 'Service Loss', severity: 'critical', state: 'clearing', raised: false })]
      await openDialog('engineer', ['Service Loss'], { alarms })
      const dialog = await dialogFor('Delete 1 alarm?')
      expect(dialog).toHaveTextContent('Still active: 1 (1 clearing).')
      expect(within(dialog).queryByRole('checkbox')).not.toBeInTheDocument()
    })

    it('uses the singular wording of the single delete for one raised alarm', async () => {
      await openDialog('engineer', ['TS Loss'])
      const dialog = await dialogFor('Delete 1 alarm?')
      expect(within(dialog).getByRole('checkbox', { name: 'Keep it away until the device stops reporting it' })).toBeChecked()
    })

    it('needs no typed confirmation for one alarm, and sends it on the button', async () => {
      const { backend } = await openDialog('engineer', ['TS Loss'])
      const dialog = await dialogFor('Delete 1 alarm?')
      expect(within(dialog).queryByRole('textbox')).not.toBeInTheDocument()
      await userEvent.click(within(dialog).getByRole('button', { name: 'Delete 1 alarm' }))
      await within(dialog).findByTestId('delete-report')
      expect(sentDeletes(backend)[0]?.body).toEqual({ ids: ['al1'], reraise: 'hold' })
    })

    it('keeps the button disabled until DELETE is typed exactly, for more than one alarm', async () => {
      const { backend } = await openDialog('engineer', ['TS Loss', 'PTS Error'])
      const dialog = await dialogFor('Delete 2 alarms?')
      const button = within(dialog).getByRole('button', { name: 'Delete 2 alarms' })
      const input = within(dialog).getByRole('textbox', { name: /Type DELETE to confirm/ })
      expect(input).toHaveAttribute('placeholder', 'DELETE')
      expect(button).toBeDisabled()
      await userEvent.type(input, 'delete')
      expect(button).toBeDisabled()
      await userEvent.clear(input)
      await userEvent.type(input, 'DELET')
      expect(button).toBeDisabled()
      await userEvent.clear(input)
      await userEvent.type(input, 'DELETE')
      expect(button).toBeEnabled()
      expect(sentDeletes(backend)).toHaveLength(0)
      await userEvent.click(button)
      await within(dialog).findByTestId('delete-report')
      expect(sentDeletes(backend)).toHaveLength(1)
    })

    it('does not submit with Enter in the typed field before the phrase is right', async () => {
      const { backend } = await openDialog('engineer', ['TS Loss', 'PTS Error'])
      const dialog = await dialogFor('Delete 2 alarms?')
      await userEvent.type(within(dialog).getByRole('textbox'), 'DELET{Enter}')
      expect(sentDeletes(backend)).toHaveLength(0)
      await userEvent.type(within(dialog).getByRole('textbox'), 'E{Enter}')
      await within(dialog).findByTestId('delete-report')
      expect(sentDeletes(backend)).toHaveLength(1)
    })

    it('closes on Escape and Cancel without deleting, and starts clean when opened again', async () => {
      const { backend } = await openDialog('engineer', ['TS Loss', 'PTS Error'])
      const dialog = await dialogFor('Delete 2 alarms?')
      await userEvent.type(within(dialog).getByRole('textbox'), 'DELETE')
      await userEvent.click(within(dialog).getByRole('checkbox'))
      await userEvent.keyboard('{Escape}')
      await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
      expect(sentDeletes(backend)).toHaveLength(0)
      expect(bar()).toHaveTextContent('2 selected')

      await userEvent.click(within(bar()).getByRole('button', { name: 'Delete' }))
      const again = await dialogFor('Delete 2 alarms?')
      expect(within(again).getByRole('textbox')).toHaveValue('')
      expect(within(again).getByRole('checkbox')).toBeChecked()
      await userEvent.click(within(again).getByRole('button', { name: 'Cancel' }))
      await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
      expect(sentDeletes(backend)).toHaveLength(0)
    })
  })

  describe('request', () => {
    it('sends reraise=hold by default and reports what was deleted and held', async () => {
      const { backend } = await openDialog('engineer', ['TS Loss', 'PTS Error'])
      const dialog = await dialogFor('Delete 2 alarms?')
      await userEvent.type(within(dialog).getByRole('textbox'), 'DELETE')
      await userEvent.click(within(dialog).getByRole('button', { name: 'Delete 2 alarms' }))
      const report = await within(dialog).findByTestId('delete-report')
      expect(report).toHaveTextContent('Deleted 2 of 2 alarms')
      expect(report).toHaveTextContent('2 held until the device stops reporting them')
      const req = sentDeletes(backend)[0]
      expect((req?.body as { ids: string[] }).ids.sort()).toEqual(['al1', 'al3'])
      expect(req?.body).toMatchObject({ reraise: 'hold' })
      expect(req?.csrf).toBe('csrf-1')
      expect(screen.getByRole('dialog', { name: 'Delete result' })).toBeInTheDocument()
    })

    it('sends reraise=allow when the box is unchecked', async () => {
      const { backend } = await openDialog('engineer', ['TS Loss', 'PTS Error'])
      const dialog = await dialogFor('Delete 2 alarms?')
      await userEvent.click(within(dialog).getByRole('checkbox'))
      await userEvent.type(within(dialog).getByRole('textbox'), 'DELETE')
      await userEvent.click(within(dialog).getByRole('button', { name: 'Delete 2 alarms' }))
      const report = await within(dialog).findByTestId('delete-report')
      expect(sentDeletes(backend)[0]?.body).toMatchObject({ reraise: 'allow' })
      expect(report).toHaveTextContent('Deleted 2 of 2 alarms')
      expect(report).not.toHaveTextContent('held')
    })

    it('sends no reraise when no selected alarm is raised', async () => {
      const { backend } = await openDialog('engineer', ['Input bitrate low'])
      const dialog = await dialogFor('Delete 1 alarm?')
      await userEvent.click(within(dialog).getByRole('button', { name: 'Delete 1 alarm' }))
      await within(dialog).findByTestId('delete-report')
      expect(sentDeletes(backend)[0]?.body).toEqual({ ids: ['al4'] })
    })

    it('shows progress while the request is in flight and cannot be cancelled then', async () => {
      const backend = createFakeBackend({ ...labFleet(), role: 'engineer' })
      const real = backend.fetch.getMockImplementation()
      let release: () => void = () => undefined
      const gate = new Promise<void>((resolve) => { release = resolve })
      backend.fetch.mockImplementation(async (input, init) => {
        const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
        if (url.endsWith('/alarms/delete')) await gate
        return real ? real(input, init) : Promise.reject(new Error('no fake'))
      })
      renderApp('/alarms', backend)
      await screen.findByText('TS Loss')
      await pick('TS Loss', 'PTS Error')
      await userEvent.click(within(bar()).getByRole('button', { name: 'Delete' }))
      const dialog = await dialogFor('Delete 2 alarms?')
      await userEvent.type(within(dialog).getByRole('textbox'), 'DELETE')
      await userEvent.click(within(dialog).getByRole('button', { name: 'Delete 2 alarms' }))
      expect(await within(dialog).findByText('Deleting… 0 of 2')).toBeInTheDocument()
      expect(within(dialog).getByRole('progressbar', { name: 'Deleting alarms' })).toHaveAttribute('max', '2')
      expect(within(dialog).getByRole('button', { name: 'Cancel' })).toBeDisabled()
      expect(within(dialog).getByRole('button', { name: 'Deleting…' })).toBeDisabled()
      await userEvent.keyboard('{Escape}')
      expect(screen.getByRole('dialog', { name: 'Delete 2 alarms?' })).toBeInTheDocument()
      release()
      await within(dialog).findByTestId('delete-report')
    })
  })

  describe('after the delete', () => {
    it('clears the deleted ids from the selection, removes the rows and refreshes alarms, incidents, overview and services', async () => {
      const { queryClient } = await openDialog('engineer', ['TS Loss', 'PTS Error'])
      const invalidate = vi.spyOn(queryClient, 'invalidateQueries')
      const dialog = await dialogFor('Delete 2 alarms?')
      await userEvent.type(within(dialog).getByRole('textbox'), 'DELETE')
      await userEvent.click(within(dialog).getByRole('button', { name: 'Delete 2 alarms' }))
      await within(dialog).findByTestId('delete-report')
      const keys = invalidate.mock.calls.map(([filters]) => JSON.stringify(filters?.queryKey))
      expect(keys).toEqual(expect.arrayContaining([JSON.stringify(['incidents']), JSON.stringify(['alarms']), JSON.stringify(['services']), JSON.stringify(['overview'])]))
      // The selection is gone already behind the report.
      expect(screen.queryByRole('region', { name: 'Actions for the selected alarms' })).not.toBeInTheDocument()
      await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
      await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
      await waitFor(() => { expect(screen.queryByRole('row', { name: /TS Loss/ })).not.toBeInTheDocument() })
      expect(screen.queryByRole('row', { name: /PTS Error/ })).not.toBeInTheDocument()
      expect(screen.getByRole('row', { name: /Licensing Warning/ })).toBeInTheDocument()
    })

    it('does not refetch the detail of an alarm that is gone', async () => {
      const { queryClient } = await openDialog('engineer', ['TS Loss', 'PTS Error'])
      const invalidate = vi.spyOn(queryClient, 'invalidateQueries')
      const dialog = await dialogFor('Delete 2 alarms?')
      await userEvent.type(within(dialog).getByRole('textbox'), 'DELETE')
      await userEvent.click(within(dialog).getByRole('button', { name: 'Delete 2 alarms' }))
      await within(dialog).findByTestId('delete-report')
      const predicate = invalidate.mock.calls.map(([f]) => f?.predicate).find((p) => p !== undefined)
      const matches = (queryKey: unknown[]) => predicate?.({ queryKey } as never)
      expect(matches(['alarms', 'detail', 'al1'])).toBe(false)
      expect(matches(['alarms', 'detail', 'al2'])).toBe(true)
      expect(matches(['alarms', 'list', {}])).toBe(true)
    })

    it('closes the drawer when it showed a deleted alarm', async () => {
      const backend = createFakeBackend({ ...labFleet(), role: 'engineer' })
      const { router } = renderApp('/alarms?alarm=al1', backend)
      const drawer = await screen.findByRole('dialog', { name: 'TS Loss' })
      await within(drawer).findByText('Raised and cleared')
      // The drawer is modal for the pointer, so the list behind it is driven without it.
      fireEvent.click(await screen.findByRole('checkbox', { name: 'Select TS Loss', hidden: true }))
      fireEvent.click(within(screen.getByRole('region', { name: 'Actions for the selected alarms', hidden: true })).getByRole('button', { name: 'Delete', hidden: true }))
      const dialog = await dialogFor('Delete 1 alarm?')
      await userEvent.click(within(dialog).getByRole('button', { name: 'Delete 1 alarm' }))
      await within(dialog).findByTestId('delete-report')
      await waitFor(() => { expect(router.state.location.search).not.toHaveProperty('alarm') })
      await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
      await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    })
  })

  describe('failures', () => {
    it('keeps the failed alarms selected and lists them with their messages; a vanished one counts as gone', async () => {
      const options = { ...labFleet(), incidents: { failBulkDeleteIds: { al3: 'database is locked' } } }
      const backend = createFakeBackend({ ...options, role: 'engineer' })
      renderApp('/alarms', backend)
      await screen.findByText('TS Loss')
      await pick('TS Loss', 'PTS Error', 'Licensing Warning')
      // Somebody else deletes Licensing Warning after the list was loaded.
      const alarms = options.alarms ?? []
      alarms.splice(alarms.findIndex((a) => a.id === 'al2'), 1)
      await userEvent.click(within(bar()).getByRole('button', { name: 'Delete' }))
      const dialog = await dialogFor('Delete 3 alarms?')
      await userEvent.type(within(dialog).getByRole('textbox'), 'DELETE')
      await userEvent.click(within(dialog).getByRole('button', { name: 'Delete 3 alarms' }))
      const report = await within(dialog).findByTestId('delete-report')
      expect(report).toHaveTextContent('Deleted 1 of 3 alarms. Not deleted: 1 not found, 1 errors.')
      const failed = within(report).getByRole('region', { name: 'Not deleted' })
      expect(failed).toHaveTextContent('PTS Error on Alpha')
      expect(failed).toHaveTextContent('database is locked')
      expect(within(report).getByRole('region', { name: 'Not found' })).toHaveTextContent('Licensing Warning on Bravo')
      await userEvent.click(within(report).getByText(/Deleted \(1\)/))
      expect(within(report).getByRole('list', { name: 'Deleted' })).toHaveTextContent('TS Loss on Alpha')

      // The summary reads the same after the dialog is closed: only the failed alarm is still selected.
      await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
      await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
      expect(bar()).toHaveTextContent('1 selected')
      expect(screen.getByRole('checkbox', { name: 'Select PTS Error' })).toBeChecked()
      await waitFor(() => { expect(screen.queryByRole('row', { name: /TS Loss/ })).not.toBeInTheDocument() })

      // And it can be retried from the bar.
      await userEvent.click(within(bar()).getByRole('button', { name: 'Delete' }))
      const retry = await dialogFor('Delete 1 alarm?')
      expect(retry).toHaveTextContent('PTS Error on Alpha')
    })

    it('shows a role error (403) and leaves everything selected', async () => {
      // The page offers Delete to an engineer; the server refuses it (role changed meanwhile).
      const backend = createFakeBackend({ ...labFleet(), role: 'engineer' })
      const real = backend.fetch.getMockImplementation()
      backend.fetch.mockImplementation((input, init) => {
        const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
        if (url.endsWith('/alarms/delete')) return Promise.resolve(Response.json({ title: 'Forbidden', status: 403, detail: 'forbidden' }, { status: 403 }))
        return real ? real(input, init) : Promise.reject(new Error('no fake'))
      })
      renderApp('/alarms', backend)
      await screen.findByText('TS Loss')
      await pick('TS Loss', 'PTS Error')
      await userEvent.click(within(bar()).getByRole('button', { name: 'Delete' }))
      const dialog = await dialogFor('Delete 2 alarms?')
      await userEvent.type(within(dialog).getByRole('textbox'), 'DELETE')
      await userEvent.click(within(dialog).getByRole('button', { name: 'Delete 2 alarms' }))
      const alert = await within(dialog).findByRole('alert')
      expect(alert).toHaveTextContent('Your role does not allow this.')
      expect(within(dialog).getByTestId('delete-report')).toHaveTextContent('Deleted 0 of 2 alarms. Not deleted: 2 not confirmed.')
      await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
      await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
      expect(bar()).toHaveTextContent('2 selected')
      expect(screen.getByRole('row', { name: /TS Loss/ })).toBeInTheDocument()
    })

    it('keeps a whole failed request selected and shows the server message (500)', async () => {
      const backend = createFakeBackend({ ...labFleet(), incidents: { failBulkDeleteAfter: 0 }, role: 'engineer' })
      renderApp('/alarms', backend)
      await screen.findByText('TS Loss')
      await pick('TS Loss')
      await userEvent.click(within(bar()).getByRole('button', { name: 'Delete' }))
      const dialog = await dialogFor('Delete 1 alarm?')
      await userEvent.click(within(dialog).getByRole('button', { name: 'Delete 1 alarm' }))
      expect(await within(dialog).findByRole('alert')).toHaveTextContent('could not delete the alarms')
      await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
      expect(bar()).toHaveTextContent('1 selected')
    })
  })

  describe('more than 200 alarms', () => {
    const manyAlarms = (n: number) =>
      Array.from({ length: n }, (_, i) =>
        alarmFixture({ id: `m${String(i).padStart(3, '0')}`, name: `Alarm ${i}`, severity: 'minor', openedAt: new Date(Date.UTC(2026, 10, 5, 20, 0, 0) + i * 1000).toISOString() }),
      )

    it('splits the request in chunks of 200, says so, and keeps what a later failed request covered selected', async () => {
      const options = { ...labFleet(), alarms: manyAlarms(450), role: 'engineer' as const, incidents: { failBulkDeleteAfter: 1 } }
      const backend = createFakeBackend(options)
      renderApp('/alarms', backend)
      await screen.findByRole('grid', { name: 'Alarms' })
      for (const shown of [200, 300, 400]) {
        await userEvent.click(await screen.findByRole('button', { name: 'Load more' }))
        await screen.findByText(`Showing ${shown} of 450`)
      }
      await userEvent.click(await screen.findByRole('button', { name: 'Load more' }))
      await waitFor(() => { expect(screen.queryByRole('button', { name: 'Load more' })).not.toBeInTheDocument() })
      await userEvent.click(await screen.findByRole('checkbox', { name: 'Select all 450 rows shown' }))
      await userEvent.click(within(bar()).getByRole('button', { name: 'Delete' }))
      const dialog = await dialogFor('Delete 450 alarms?')
      expect(dialog).toHaveTextContent('sent as 3 requests')
      await userEvent.type(within(dialog).getByRole('textbox'), 'DELETE')
      await userEvent.click(within(dialog).getByRole('button', { name: 'Delete 450 alarms' }))
      expect(await within(dialog).findByRole('alert')).toHaveTextContent('could not delete the alarms')
      expect(within(dialog).getByTestId('delete-report')).toHaveTextContent('Deleted 200 of 450 alarms. Not deleted: 250 not confirmed.')
      expect(sentDeletes(backend).map((r) => (r.body as { ids: string[] }).ids.length)).toEqual([200, 200]) // the second was refused, the third never sent
      await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
      expect(bar()).toHaveTextContent('250 selected')
    }, 30_000)
  })
})
