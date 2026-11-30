import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { failure, mountPids, ok, ownerBitrates, ownerStructure, pidFetch } from '@/test/pidFixtures'
import { PidButton } from './PidButton'

afterEach(() => {
  vi.unstubAllGlobals()
})

const routes = (over: Parameters<typeof pidFetch>[0] = {}) => ({ structure: () => ok(ownerStructure()), bitrates: () => ok(ownerBitrates()), ...over })

describe('which entities get an icon (by kind, with no device call)', () => {
  it.each([
    ['source', 'input'],
    ['input_service', 'input'],
    ['output_ts', 'output'],
    ['output_service', 'output'],
  ])('%s gets a PID list button named for its side', async (kind, side) => {
    const f = pidFetch(routes())
    await mountPids(<PidButton entityId="e1" kind={kind} label="IN RTP 233.31.1.11" />, f)
    expect(screen.getByRole('button', { name: `PID list of ${side} IN RTP 233.31.1.11` })).toBeInTheDocument()
    // only the kill switch was read; the device was not asked
    expect(f.calls.filter((c) => c.includes('/entities/'))).toEqual([])
  })

  it.each(['processing_service', 'profile', 'packager', 'packager_format', 'output_ltts', 'decode_output', undefined])('%s gets none', async (kind) => {
    await mountPids(<PidButton entityId="e1" kind={kind} label="Transcode" />, pidFetch(routes()))
    expect(screen.queryByRole('button', { name: /PID list/ })).not.toBeInTheDocument()
  })

  it('gets none without an entity id', async () => {
    await mountPids(<PidButton entityId={undefined} kind="source" label="IN" />, pidFetch(routes()))
    expect(screen.queryByRole('button', { name: /PID list/ })).not.toBeInTheDocument()
  })

  it('is 24 px, with the tooltip text, and a text button in the panel', async () => {
    await mountPids(
      <>
        <PidButton entityId="e1" kind="source" label="IN A" />
        <PidButton entityId="e2" kind="source" label="IN B" variant="panel" />
      </>,
      pidFetch(routes()),
    )
    const icon = screen.getByRole('button', { name: 'PID list of input IN A' })
    expect(icon).toHaveClass('size-6')
    expect(icon).toHaveAttribute('title', 'PID list: programmes, PMT, PCR and streams, read from the device now')
    expect(icon).not.toHaveTextContent(/./)
    const panel = screen.getByRole('button', { name: 'PID list of input IN B' })
    expect(panel).toHaveTextContent('PID list')
  })
})

describe('the setting', () => {
  it('hides the icon while the kill switch is off', async () => {
    const f = pidFetch(routes({ settings: () => ok({ enabled: false }) }))
    await mountPids(<PidButton entityId="e1" kind="source" label="IN A" />, f)
    await waitFor(() => { expect(f.count('/settings/pids')).toBe(1) })
    await waitFor(() => { expect(screen.queryByRole('button', { name: /PID list/ })).not.toBeInTheDocument() })
  })

  it.each([
    ['the flag is on', () => ok({ enabled: true })],
    ['the flag is absent', () => ok({})],
    ['the setting cannot be read', () => failure(404, 'not_found', 'no such setting')],
  ])('shows it when %s', async (_name, settings) => {
    const f = pidFetch(routes({ settings }))
    await mountPids(<PidButton entityId="e1" kind="source" label="IN A" />, f)
    await waitFor(() => { expect(f.count('/settings/pids')).toBe(1) })
    expect(screen.getByRole('button', { name: 'PID list of input IN A' })).toBeInTheDocument()
  })

  it('hides the icon after the server answers `disabled`', async () => {
    await mountPids(<PidButton entityId="e1" kind="source" label="IN A" />, pidFetch(routes({ structure: () => failure(404, 'disabled', 'switched off') })))
    await userEvent.click(screen.getByRole('button', { name: 'PID list of input IN A' }))
    await screen.findByText('The PID list is switched off')
    await waitFor(() => { expect(screen.queryByRole('button', { name: /PID list of input/ })).not.toBeInTheDocument() })
  })
})

describe('opening the window', () => {
  it('opens the dialog, reads only while it is open, and Escape closes it and returns the focus to the button', async () => {
    const f = pidFetch(routes())
    await mountPids(<PidButton entityId="e1" kind="source" label="IN RTP 233.31.1.11" />, f)
    const button = screen.getByRole('button', { name: 'PID list of input IN RTP 233.31.1.11' })
    expect(f.calls.filter((c) => c.includes('/entities/'))).toEqual([])
    await userEvent.click(button)
    expect(await screen.findByRole('dialog', { name: 'PIDs of this input' })).toBeInTheDocument()
    await screen.findByRole('table')
    expect(f.calls.filter((c) => c.includes('/entities/e1/pids')).sort()).toEqual(['/entities/e1/pids', '/entities/e1/pids/bitrates'])
    await userEvent.keyboard('{Escape}')
    await waitFor(() => { expect(screen.queryByRole('dialog')).not.toBeInTheDocument() })
    await waitFor(() => { expect(button).toHaveFocus() })
  })

  it('opens with the keyboard (Tab to the button, Enter) and does not pass the click on to what it sits beside', async () => {
    const onTile = vi.fn()
    await mountPids(
      <div onClick={onTile} onDoubleClick={onTile} role="presentation">
        <PidButton entityId="e1" kind="output_ts" label="OUT SRT :26007" />
      </div>,
      pidFetch(routes()),
    )
    await userEvent.tab()
    expect(screen.getByRole('button', { name: 'PID list of output OUT SRT :26007' })).toHaveFocus()
    await userEvent.keyboard('{Enter}')
    expect(await screen.findByRole('dialog', { name: 'PIDs of this output' })).toBeInTheDocument()
    expect(onTile).not.toHaveBeenCalled()
  })
})

describe('after the device has no list', () => {
  it('disables the icon with the reason as its tooltip, and a click no longer asks', async () => {
    const f = pidFetch(routes({ structure: () => failure(404, 'not_supported', 'xCoder 03 has no PID list for this input'), bitrates: () => failure(404, 'not_supported', 'x') }))
    await mountPids(<PidButton entityId="e1" kind="source" label="IN SRT caller :55012" />, f)
    await userEvent.click(screen.getByRole('button', { name: 'PID list of input IN SRT caller :55012' }))
    await screen.findByText('No PID list for this input')
    await userEvent.keyboard('{Escape}')
    const button = await screen.findByRole('button', { name: 'PID list of input IN SRT caller :55012 (not available)' })
    expect(button).toHaveAttribute('aria-disabled', 'true')
    expect(button).not.toBeDisabled()
    expect(button).toHaveAttribute('title', 'PID list not available: xCoder 03 has no PID list for this input')
    expect(button).toHaveAccessibleDescription('xCoder 03 has no PID list for this input')
    const asked = f.count('/entities/e1/pids')
    await userEvent.click(button)
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(f.count('/entities/e1/pids')).toBe(asked)
  })

  it('does the same after not_permitted, naming the REST user account in the tooltip', async () => {
    const message = 'A REST user account with read access is needed.'
    await mountPids(<PidButton entityId="e1" kind="output_ts" label="OUT A" />, pidFetch(routes({ structure: () => failure(502, 'not_permitted', message), bitrates: () => failure(502, 'not_permitted', message) })))
    await userEvent.click(screen.getByRole('button', { name: 'PID list of output OUT A' }))
    await screen.findByText('The monitor may not read the PIDs')
    await userEvent.keyboard('{Escape}')
    const button = await screen.findByRole('button', { name: 'PID list of output OUT A (not available)' })
    expect(button).toHaveAttribute('title', `PID list not available: ${message}`)
  })

  it('remembers it per entity: another entity keeps its icon', async () => {
    await mountPids(
      <>
        <PidButton entityId="e1" kind="source" label="IN A" />
        <PidButton entityId="e2" kind="source" label="IN B" />
      </>,
      pidFetch(routes({ structure: (url) => (url.pathname.includes('/e1/') ? failure(404, 'not_supported', 'no list') : ok(ownerStructure())), bitrates: () => ok(ownerBitrates()) })),
    )
    await userEvent.click(screen.getByRole('button', { name: 'PID list of input IN A' }))
    await screen.findByText('No PID list for this input')
    await userEvent.keyboard('{Escape}')
    await screen.findByRole('button', { name: 'PID list of input IN A (not available)' })
    expect(screen.getByRole('button', { name: 'PID list of input IN B' })).not.toHaveAttribute('aria-disabled')
  })
})
