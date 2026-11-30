import { QueryClient } from '@tanstack/react-query'
import { coveredByEvents, createInvalidator, keysFor } from './invalidation'
import type { LiveEvent } from './liveClient'

interface PredicateArg {
  type?: string
  predicate: (q: { queryKey: unknown[] }) => boolean
}

function firstArg(spy: { mock: { calls: unknown[][] } }): PredicateArg {
  const call = spy.mock.calls.at(0)
  if (!call) throw new Error('not called')
  return call[0] as PredicateArg
}

const ev = (type: string): LiveEvent => ({ seq: 1, topic: '', type, at: '' })

describe('keysFor', () => {
  it.each([
    ['alarm.opened', ['alarms']],
    ['alarm.updated', ['alarms']],
    ['alarm.cleared', ['alarms']],
    ['incident.opened', ['incidents']],
    ['incident.resolved', ['incidents']],
    ['service.health_changed', ['services', 'list']],
    ['service.added', ['services', 'groups']],
    ['service.retired', ['services', 'detail']],
    ['path.updated', ['services', 'path']],
    ['path.updated', ['services', 'shared-path']],
    ['service.health_changed', ['services', 'shared-path']],
    ['vdcm.health_changed', ['vdcms']],
  ])('%s refreshes %j', (type, key) => {
    expect(keysFor(type)).toContainEqual(key)
  })

  it('refreshes the overview for everything that moves its counters', () => {
    for (const t of ['alarm.opened', 'incident.updated', 'service.health_changed', 'vdcm.health_changed']) {
      expect(keysFor(t)).toContainEqual(['overview'])
    }
    expect(keysFor('path.updated')).not.toContainEqual(['overview'])
  })

  it('does not touch the heavy service tabs (thumbnails, availability) and ignores unknown types', () => {
    const all = ['alarm.opened', 'service.health_changed', 'incident.updated'].flatMap(keysFor)
    expect(all).not.toContainEqual(['services'])
    expect(all).not.toContainEqual(['services', 'thumbnails'])
    expect(keysFor('something.new')).toEqual([])
  })
})

describe('coveredByEvents', () => {
  it('is true for the lists the events keep fresh and false for everything else', () => {
    for (const k of [['alarms', 'list', {}], ['incidents', 'detail', 'i1'], ['vdcms', 'list'], ['overview'], ['services', 'list', {}], ['services', 'path', 's1'], ['services', 'shared-path', 's1'], ['services', 'issues', 's1']]) {
      expect(coveredByEvents(k)).toBe(true)
    }
    for (const k of [['metrics', 'x'], ['services', 'thumbnails', 's1'], ['services', 'timeline', 's1'], ['admin', 'system'], ['notify', 'deliveries'], ['vdcm-health', 'v1', 'summary'], ['auth', 'session']]) {
      expect(coveredByEvents(k)).toBe(false)
    }
  })
})

describe('createInvalidator', () => {
  beforeEach(() => { vi.useFakeTimers() })
  afterEach(() => { vi.useRealTimers() })

  function setup() {
    const queryClient = new QueryClient()
    const invalidate = vi.spyOn(queryClient, 'invalidateQueries').mockResolvedValue()
    const refetch = vi.spyOn(queryClient, 'refetchQueries').mockResolvedValue()
    return { queryClient, invalidate, refetch, inv: createInvalidator(queryClient, 250) }
  }
  const keysOf = (spy: { mock: { calls: unknown[][] } }) => spy.mock.calls.map((c) => (c[0] as { queryKey: unknown }).queryKey)

  it('waits for the debounce window and then refetches each affected key once', () => {
    const { inv, invalidate } = setup()
    inv.handle(ev('alarm.opened'))
    vi.advanceTimersByTime(249)
    expect(invalidate).not.toHaveBeenCalled()
    vi.advanceTimersByTime(1)
    expect(keysOf(invalidate)).toContainEqual(['alarms'])
    expect(keysOf(invalidate)).toContainEqual(['overview'])
  })

  it('merges a burst into one refetch per key', () => {
    const { inv, invalidate } = setup()
    for (let i = 0; i < 200; i++) {
      inv.handle(ev(i % 2 ? 'alarm.updated' : 'alarm.cleared'))
      vi.advanceTimersByTime(1)
    }
    vi.advanceTimersByTime(300)
    const keys = keysOf(invalidate).map((k) => JSON.stringify(k))
    expect(keys.filter((k) => k === '["alarms"]')).toHaveLength(1)
    expect(new Set(keys).size).toBe(keys.length)
    // and the next burst opens a new window
    inv.handle(ev('vdcm.health_changed'))
    vi.advanceTimersByTime(250)
    expect(keysOf(invalidate)).toContainEqual(['vdcms'])
  })

  it('ignores events it does not know', () => {
    const { inv, invalidate } = setup()
    inv.handle(ev('something.new'))
    vi.advanceTimersByTime(1000)
    expect(invalidate).not.toHaveBeenCalled()
  })

  it('invalidateAll refetches everything except the session, now, and drops what was waiting', () => {
    const { inv, invalidate } = setup()
    inv.handle(ev('alarm.opened'))
    inv.invalidateAll()
    expect(invalidate).toHaveBeenCalledTimes(1)
    const { predicate } = firstArg(invalidate)
    expect(predicate({ queryKey: ['alarms', 'list'] })).toBe(true)
    expect(predicate({ queryKey: ['auth', 'session'] })).toBe(false)
    vi.advanceTimersByTime(1000)
    expect(invalidate).toHaveBeenCalledTimes(1)
  })

  it('refreshActive refetches the active queries the events cover', () => {
    const { inv, refetch } = setup()
    inv.refreshActive()
    const arg = firstArg(refetch)
    expect(arg.type).toBe('active')
    expect(arg.predicate({ queryKey: ['services', 'list'] })).toBe(true)
    expect(arg.predicate({ queryKey: ['metrics', 'q'] })).toBe(false)
  })

  it('dispose cancels a pending flush', () => {
    const { inv, invalidate } = setup()
    inv.handle(ev('alarm.opened'))
    inv.dispose()
    vi.advanceTimersByTime(1000)
    expect(invalidate).not.toHaveBeenCalled()
  })
})
