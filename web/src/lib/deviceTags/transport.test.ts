import { QueryClient } from '@tanstack/react-query'
import { resetActiveTags, setActiveTags } from './active'
import { withDeviceTags, withDeviceTagsInBody } from './transport'

const client = () => new QueryClient()

afterEach(() => {
  resetActiveTags()
})

describe('the allowlist', () => {
  beforeEach(() => {
    setActiveTags(client(), ['Dallas'], '/services')
  })

  it.each([
    ['/overview', '/overview?deviceTag=Dallas'],
    ['/services', '/services?deviceTag=Dallas'],
    ['/services?group=channel&state=ALARM', '/services?group=channel&state=ALARM&deviceTag=Dallas'],
    ['/alarms?state=open', '/alarms?state=open&deviceTag=Dallas'],
    ['/incidents', '/incidents?deviceTag=Dallas'],
    ['/search?q=skiff', '/search?q=skiff&deviceTag=Dallas'],
    ['/reports/availability?groupBy=service', '/reports/availability?groupBy=service&deviceTag=Dallas'],
    ['/reports/top-offenders.csv', '/reports/top-offenders.csv?deviceTag=Dallas'],
  ])('%s gets the tag', (path, expected) => {
    expect(withDeviceTags(path, 'GET')).toBe(expected)
  })

  it.each([
    '/services/abc',
    '/services/abc/issues',
    '/alarms/abc',
    '/incidents/abc',
    '/vdcms',
    '/vdcms/abc/alarm-audit',
    '/device-tags',
    '/metrics/query?x=1',
    '/notification-rules',
    '/settings/services',
    '/alarm-timeline',
    '/auth/session',
  ])('%s does not', (path) => {
    expect(withDeviceTags(path, 'GET')).toBe(path)
  })

  it('leaves requests that name their own object or tags alone', () => {
    for (const q of ['vdcmId=v1', 'serviceId=s1', 'incidentId=i1', 'entityId=e1', 'deviceTag=Austin']) {
      expect(withDeviceTags(`/alarms?state=all&${q}`, 'GET')).toBe(`/alarms?state=all&${q}`)
    }
    expect(withDeviceTags('/services?vdcmId=v1', 'GET')).toBe('/services?vdcmId=v1')
  })

  it('only touches reads', () => {
    expect(withDeviceTags('/alarms', 'POST')).toBe('/alarms')
    expect(withDeviceTags('/overview', 'DELETE')).toBe('/overview')
  })

  it('repeats the parameter for several tags and encodes them', () => {
    resetActiveTags()
    setActiveTags(client(), ['New York', 'none', 'A&B'], '/alarms')
    expect(withDeviceTags('/alarms', 'GET')).toBe('/alarms?deviceTag=New+York&deviceTag=none&deviceTag=A%26B')
  })

  it('adds nothing without a selection', () => {
    resetActiveTags()
    expect(withDeviceTags('/alarms?state=open', 'GET')).toBe('/alarms?state=open')
  })
})

describe('the Devices pages', () => {
  it('apply no tags, and the selection returns with the next page', () => {
    const qc = client()
    setActiveTags(qc, ['Dallas'], '/devices')
    expect(withDeviceTags('/overview', 'GET')).toBe('/overview')
    setActiveTags(qc, ['Dallas'], '/devices/abc')
    expect(withDeviceTags('/overview', 'GET')).toBe('/overview')
    setActiveTags(qc, ['Dallas'], '/services')
    expect(withDeviceTags('/overview', 'GET')).toBe('/overview?deviceTag=Dallas')
  })
})

describe('acknowledge by filter', () => {
  beforeEach(() => {
    setActiveTags(client(), ['Dallas', 'lab'], '/alarms')
  })

  it('puts the tags into filter.deviceTag of both endpoints', () => {
    for (const path of ['/alarms/ack-matching', '/incidents/ack-matching']) {
      expect(withDeviceTagsInBody(path, 'POST', { filter: { state: ['open'] }, dryRun: true })).toEqual({
        filter: { state: ['open'], deviceTag: ['Dallas', 'lab'] },
        dryRun: true,
      })
    }
  })

  it('leaves a filter that names its own scope, other bodies and other paths alone', () => {
    const own = { filter: { vdcmId: ['v1'] } }
    expect(withDeviceTagsInBody('/alarms/ack-matching', 'POST', own)).toBe(own)
    const explicit = { filter: { deviceTag: ['Austin'] } }
    expect(withDeviceTagsInBody('/alarms/ack-matching', 'POST', explicit)).toBe(explicit)
    const ids = { ids: ['a'] }
    expect(withDeviceTagsInBody('/alarms/ack', 'POST', ids)).toBe(ids)
    expect(withDeviceTagsInBody('/alarms/ack-matching', 'POST', undefined)).toBeUndefined()
    expect(withDeviceTagsInBody('/alarms/ack-matching', 'GET', own)).toBe(own)
  })
})

describe('the cache', () => {
  it('resets what the tags change and leaves the rest', () => {
    const qc = client()
    const seed: (readonly unknown[])[] = [
      ['overview'],
      ['search', 'skiff'],
      ['reports', 'availability', {}],
      ['services', 'list', {}],
      ['services', 'groups', {}],
      ['alarms', 'list', {}],
      ['incidents', 'list', {}],
      ['services', 'detail', 's1'],
      ['services', 'issues', 's1'],
      ['alarms', 'detail', 'a1'],
      ['incidents', 'detail', 'i1'],
      ['vdcms', 'list', {}],
      ['device-tags', 'list'],
      ['auth', 'session'],
    ]
    for (const key of seed) qc.setQueryData(key, { key })
    expect(setActiveTags(qc, ['Dallas'], '/services')).toBe(true)
    const kept = seed.filter((key) => qc.getQueryData(key) !== undefined).map((k) => k.join('/'))
    expect(kept).toEqual(['services/detail/s1', 'services/issues/s1', 'alarms/detail/a1', 'incidents/detail/i1', 'vdcms/list/[object Object]', 'device-tags/list', 'auth/session'])
  })

  it('does not reset when what is applied did not change, nor for a change of case or order, nor from All to Devices', () => {
    const qc = client()
    qc.setQueryData(['overview'], { n: 1 })
    expect(setActiveTags(qc, [], '/devices')).toBe(false)
    expect(setActiveTags(qc, ['Dallas'], '/devices')).toBe(false) // nothing is applied on Devices either way
    expect(qc.getQueryData(['overview'])).toBeDefined()
    expect(setActiveTags(qc, ['Dallas', 'lab'], '/services')).toBe(true)
    qc.setQueryData(['overview'], { n: 2 })
    expect(setActiveTags(qc, ['LAB', 'dallas'], '/alarms')).toBe(false)
    expect(qc.getQueryData(['overview'])).toBeDefined()
  })
})
