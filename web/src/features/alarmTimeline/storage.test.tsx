import { act, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { DEFAULT_VIEW, parseEtrView, parseView, readStored, storageKeyFor, useStoredState, writeStored } from './storage'

const KEY = storageKeyFor('anna', 'service', 's1', 'timeline')

afterEach(() => {
  vi.restoreAllMocks()
})

describe('parseView', () => {
  it('takes a well-formed view', () => {
    const view = parseView({
      groupBy: 'vdcm',
      laneMode: 'group',
      selection: { custom: true, alarms: [{ key: 'a|1', label: 'CC Error' }], groups: [{ by: 'category', key: 'etr290_p1', label: 'ETR 290 P1' }] },
    })
    expect(view).toEqual({
      groupBy: 'vdcm',
      laneMode: 'group',
      selection: { custom: true, alarms: [{ key: 'a|1', label: 'CC Error' }], groups: [{ by: 'category', key: 'etr290_p1', label: 'ETR 290 P1' }] },
    })
  })

  it.each([null, 7, 'text', [], { groupBy: 'colour', laneMode: 5, selection: 'all' }])('falls back to the default for %j', (junk) => {
    const view = parseView(junk)
    expect(view.groupBy).toBe(DEFAULT_VIEW.groupBy)
    expect(view.laneMode).toBe('alarm')
    expect(view.selection).toEqual({ custom: false, alarms: [], groups: [] })
  })

  it('drops entries that are not what they should be and caps the list', () => {
    const view = parseView({
      selection: {
        custom: true,
        alarms: [{ key: 'ok', label: 'Fine' }, { key: 5, label: 'bad' }, 'x', null, { key: 'nolabel' }],
        groups: [{ by: 'colour', key: 'x', label: 'x' }, { by: 'name', key: 'PTS Error', label: 'PTS Error' }],
      },
    })
    expect(view.selection.alarms).toEqual([{ key: 'ok', label: 'Fine' }])
    expect(view.selection.groups).toEqual([{ by: 'name', key: 'PTS Error', label: 'PTS Error' }])
    const flood = parseView({ selection: { custom: true, alarms: Array.from({ length: 5000 }, (_, i) => ({ key: String(i), label: 'x' })) } })
    expect(flood.selection.alarms).toHaveLength(500)
  })

  it('reads the hidden alarms of the P1/P2/P3 graph the same careful way', () => {
    expect(parseEtrView({ hidden: ['t3', 5, 't34'] })).toEqual({ hidden: ['t3', 't34'] })
    expect(parseEtrView({ hidden: 'all' })).toEqual({ hidden: [] })
    expect(parseEtrView(null)).toEqual({ hidden: [] })
  })
})

describe('storage that fails', () => {
  it('reads a default when the storage throws, holds garbage, or is empty', () => {
    expect(readStored(KEY, parseView, DEFAULT_VIEW)).toBe(DEFAULT_VIEW)
    localStorage.setItem(KEY, '{not json')
    expect(readStored(KEY, parseView, DEFAULT_VIEW)).toBe(DEFAULT_VIEW)
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new DOMException('blocked', 'SecurityError')
    })
    expect(readStored(KEY, parseView, DEFAULT_VIEW)).toBe(DEFAULT_VIEW)
  })

  it('does not throw when it cannot write', () => {
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new DOMException('full', 'QuotaExceededError')
    })
    expect(() => { writeStored(KEY, { a: 1 }) }).not.toThrow()
  })

  it('keeps the key per user and subject', () => {
    expect(storageKeyFor('anna', 'service', 's1', 'timeline')).not.toBe(storageKeyFor('ben', 'service', 's1', 'timeline'))
    expect(storageKeyFor('anna', 'service', 's1', 'timeline')).not.toBe(storageKeyFor('anna', 'vdcm', 's1', 'timeline'))
  })
})

function Probe({ k }: { k: string }) {
  const [view, set] = useStoredState(k, parseView, DEFAULT_VIEW)
  return (
    <div>
      <span data-testid="mode">{view.laneMode}</span>
      <button onClick={() => { set({ ...view, laneMode: view.laneMode === 'alarm' ? 'group' : 'alarm' }) }}>flip</button>
    </div>
  )
}

describe('useStoredState', () => {
  it('starts from what was stored, writes changes, and loads another key when the key changes', async () => {
    localStorage.setItem(KEY, JSON.stringify({ laneMode: 'group' }))
    const { rerender } = render(<Probe k={KEY} />)
    expect(screen.getByTestId('mode')).toHaveTextContent('group') // no flash of the default
    await userEvent.click(screen.getByText('flip'))
    expect(screen.getByTestId('mode')).toHaveTextContent('alarm')
    expect(JSON.parse(localStorage.getItem(KEY) ?? '{}')).toMatchObject({ laneMode: 'alarm' })
    const other = storageKeyFor('ben', 'service', 's1', 'timeline')
    rerender(<Probe k={other} />)
    expect(screen.getByTestId('mode')).toHaveTextContent('alarm') // ben has nothing stored: default
    expect(localStorage.getItem(other)).toBeNull() // loading is not a change
  })

  it('works when the storage is gone: choices hold for the visit', async () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('no storage')
    })
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('no storage')
    })
    render(<Probe k={KEY} />)
    expect(screen.getByTestId('mode')).toHaveTextContent('alarm')
    await act(async () => { await userEvent.click(screen.getByText('flip')) })
    expect(screen.getByTestId('mode')).toHaveTextContent('group')
  })
})
