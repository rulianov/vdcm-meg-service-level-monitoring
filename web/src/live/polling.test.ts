import { QueryClient, type QueryKey } from '@tanstack/react-query'
import { SAFETY_NET_MS, effectiveInterval, followLiveStatus } from './polling'
import { setLiveStatus } from './liveStatus'

afterEach(() => { setLiveStatus('polling') })

describe('effectiveInterval', () => {
  it('leaves the interval alone unless the feed is live', () => {
    for (const status of ['polling', 'reconnecting', 'stale'] as const) {
      setLiveStatus(status)
      expect(effectiveInterval(15_000, ['alarms', 'list'])).toBe(15_000)
    }
  })

  it('slows the lists that events cover to the safety net while live', () => {
    setLiveStatus('live')
    expect(effectiveInterval(15_000, ['alarms', 'list'])).toBe(SAFETY_NET_MS)
    expect(effectiveInterval(30_000, ['overview'])).toBe(SAFETY_NET_MS)
  })

  it('keeps what events do not announce, job polling and slower intervals', () => {
    setLiveStatus('live')
    expect(effectiveInterval(15_000, ['metrics', 'range'])).toBe(15_000)
    expect(effectiveInterval(15_000, ['vdcm-health', 'v1', 'summary'])).toBe(15_000)
    expect(effectiveInterval(2_000, ['vdcms', 'detail', 'v1'])).toBe(2_000) // a discovery in progress
    expect(effectiveInterval(5 * 60_000, ['alarms'])).toBe(5 * 60_000)
    expect(effectiveInterval(false, ['alarms'])).toBe(false)
    expect(effectiveInterval(undefined, ['alarms'])).toBeUndefined()
  })
})

describe('followLiveStatus', () => {
  const intervalOf = (client: QueryClient, key: QueryKey, refetchInterval: unknown) => {
    const o = client.defaultQueryOptions({ queryKey: key, refetchInterval } as never) as unknown as {
      refetchInterval: (q: { queryKey: QueryKey }) => number | false | undefined
    }
    return o.refetchInterval({ queryKey: key })
  }

  it('applies to numeric and to function intervals, at the moment they are evaluated', () => {
    const client = followLiveStatus(new QueryClient())
    const numeric = () => intervalOf(client, ['alarms', 'list'], 15_000)
    const fn = () => intervalOf(client, ['vdcms', 'detail', 'v1'], () => 15_000)
    expect([numeric(), fn()]).toEqual([15_000, 15_000])
    setLiveStatus('live')
    expect([numeric(), fn()]).toEqual([SAFETY_NET_MS, SAFETY_NET_MS])
    setLiveStatus('reconnecting')
    expect([numeric(), fn()]).toEqual([15_000, 15_000])
  })

  it('leaves queries without an interval alone', () => {
    const client = followLiveStatus(new QueryClient())
    const o = client.defaultQueryOptions({ queryKey: ['alarms'] }) as unknown as { refetchInterval?: unknown }
    expect(o.refetchInterval).toBeUndefined()
  })

  it('a function that returns false (a finished job) keeps returning false', () => {
    const client = followLiveStatus(new QueryClient())
    setLiveStatus('live')
    expect(intervalOf(client, ['admin', 'purge', 'j1'], () => false)).toBe(false)
  })
})
