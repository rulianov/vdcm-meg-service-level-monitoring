import { ADMIN_SECTIONS } from '@/features/admin/sections'
import { describePlace, shortId, shortenMiddle, type PlaceLookups } from './describePlace'

const lookups: PlaceLookups = {
  serviceName: (id) => ({ s1: 'Halcyon Channel' })[id],
  deviceName: (id) => ({ v1: 'xCoder-03' })[id],
  zone: 'utc',
  nowMs: Date.parse('2026-11-08T12:00:00Z'),
}
const title = (pathname: string, search: Record<string, unknown> = {}, l: PlaceLookups = lookups) => describePlace({ pathname, search }, l)?.title
const summary = (pathname: string, search: Record<string, unknown> = {}) => describePlace({ pathname, search }, lookups)?.summary

describe('describePlace', () => {
  describe('overview', () => {
    it('is just Overview, with the tag filter it narrows', () => {
      expect(title('/')).toBe('Overview')
      expect(title('/', { tags: 'lab' })).toBe('Overview · tag lab')
      expect(title('/', { tags: 'lab,dallas,austin' })).toBe('Overview · tags lab, dallas +1')
    })
    it('keeps the window out of the title (the page shows current state) but in the tooltip', () => {
      expect(title('/', { from: 'now-6h' })).toBe('Overview')
      expect(summary('/', { from: 'now-6h' })).toBe('Time window: last 6 h')
    })
  })

  describe('services', () => {
    it('names the tag and the filters', () => {
      expect(title('/services', { tags: 'lab', state: ['ALARM'] })).toBe('Services · tag lab · state ALARM')
      expect(title('/services', { state: ['ALARM', 'WARNING'], function: ['transcode'], q: 'news' })).toBe(
        'Services · state ALARM, WARNING · function transcode · “news”',
      )
    })
    it('resolves the device filter to its name, else a short id', () => {
      expect(title('/services', { vdcmId: 'v1' })).toBe('Services · device xCoder-03')
      expect(title('/services', { vdcmId: '0123456789abcdef' })).toBe('Services · device 01234567…')
    })
    it('lists every filter in the tooltip, one per line', () => {
      expect(summary('/services', { tags: 'lab', state: 'ALARM', q: 'news' })).toBe('Tags: lab\nState: ALARM\nSearch: “news”')
      expect(summary('/services')).toBe('')
    })
  })

  describe('service detail', () => {
    it('is "<name> › <tab>" with the window on a tab that uses it', () => {
      expect(title('/services/s1', { tab: 'metrics', from: 'now-6h' })).toBe('Halcyon Channel › Metrics · last 6 h')
      expect(title('/services/s1')).toBe('Halcyon Channel › Issues')
      expect(title('/services/s1', { tab: 'path', from: 'now-6h' })).toBe('Halcyon Channel › Path')
    })
    it('names the chart and section of a metrics deep link', () => {
      expect(title('/services/s1', { tab: 'metrics', m: 'srt_rtt', dev: 'v1', sec: 'srt-in' })).toBe('Halcyon Channel › Metrics · srt_rtt')
      expect(title('/services/s1', { tab: 'metrics', sec: 'srt-in' })).toBe('Halcyon Channel › Metrics · srt-in')
      expect(summary('/services/s1', { tab: 'metrics', m: 'srt_rtt', dev: 'v1', sec: 'srt-in', q: 'rtt' })).toBe(
        'Metric: srt_rtt\nSection: srt-in\nBlock: xCoder-03\nSearch: “rtt”',
      )
    })
    it('falls back to a short id when the name is not loaded', () => {
      expect(title('/services/s2', { tab: 'alarms' }, {})).toBe('Service s2 › Alarms')
      expect(title('/services/0123456789abcdef', {}, {})).toBe('Service 01234567… › Issues')
    })
    it('shows the open alarm of the Alarms tab', () => {
      expect(title('/services/s1', { tab: 'alarms', alarm: 'a-77' })).toBe('Halcyon Channel › Alarms · alarm a-77')
    })
  })

  describe('alarms', () => {
    it('says "open now" without a state or a window', () => {
      expect(title('/alarms')).toBe('Alarms · open now')
    })
    it('says all states when a window is set (what the page does), and an explicit state wins', () => {
      expect(title('/alarms', { from: 'now-24h' })).toBe('Alarms · all states · last 24 h')
      expect(title('/alarms', { from: 'now-24h', state: 'open' })).toBe('Alarms · state open · last 24 h')
    })
    it('names severity, bound, device, service and search', () => {
      expect(title('/alarms', { severity: ['critical', 'major'], vdcmId: 'v1', serviceId: 's1', q: 'srt', bound: 'upper' })).toBe(
        'Alarms · open now · severity critical, major · bound upper · device xCoder-03 · service Halcyon Channel · “srt”',
      )
    })
    it('has an Incidents view', () => {
      expect(title('/alarms', { view: 'incidents', unacked: true, incident: 'inc-9' })).toBe(
        'Alarms › Incidents · open now · unacknowledged · incident inc-9',
      )
    })
    it('shows the tag filter before the filters, and a selected alarm', () => {
      expect(title('/alarms', { tags: 'lab', alarm: 'al-1' })).toBe('Alarms · tag lab · open now · alarm al-1')
    })
    it('shows an absolute window in the zone of the top bar', () => {
      const t = title('/alarms', { from: '2026-11-07T09:00:00Z', to: '2026-11-07T10:00:00Z' })
      expect(t).toMatch(/^Alarms · all states · 07 Nov 09:00.10:00 UTC$/)
    })
  })

  describe('devices', () => {
    it('lists devices whatever the tag filter says, so the title leaves it out', () => {
      expect(title('/devices', { tags: 'lab', health: ['ALARM'], product: ['meg'], tag: ['edge'], q: 'x' })).toBe(
        'Devices · health ALARM · meg · tag edge · “x”',
      )
      expect(summary('/devices', { tags: 'lab' })).toBe('Tags: lab')
    })
    it('names a device and its tab', () => {
      expect(title('/devices/v1')).toBe('xCoder-03 › Overview')
      expect(title('/devices/v1', { tab: 'alarms', from: 'now-6h' })).toBe('xCoder-03 › Alarms · last 6 h')
      expect(title('/devices/v1', { tab: 'metrics', m: 'cpu', from: 'now-1h' })).toBe('xCoder-03 › Metrics · cpu · last 1 h')
      expect(title('/devices/zzz', { tab: 'health' }, {})).toBe('Device zzz › Health')
    })
    it('names the audit page of a device', () => {
      expect(title('/devices/v1/alarm-audit', { profile: 'p1' })).toBe('xCoder-03 › Alarm audit · profile p1')
    })
  })

  describe('alarm audit', () => {
    it('names the filters', () => {
      expect(title('/alarm-audit')).toBe('Alarm audit')
      expect(title('/alarm-audit', { status: 'FAILED', drifted: true })).toBe('Alarm audit · status FAILED · drifted')
    })
  })

  describe('reports', () => {
    it('is Reports, or the report that is chosen, with the window it applies', () => {
      expect(title('/reports')).toBe('Reports')
      expect(title('/reports', { report: 'failovers', from: 'now-7d', tags: 'lab' })).toBe('Reports › Failovers · tag lab · last 7 d')
      expect(title('/reports', { groupBy: 'vdcm', by: 'incidents', maint: 'on' })).toBe('Reports · by vdcm · by incidents')
      expect(summary('/reports', { maint: 'on', unk: 'on' })).toBe('Maintenance counted as available\nUnknown counted as downtime')
    })
  })

  describe('notifications', () => {
    it('names the tab and the delivery filters', () => {
      expect(title('/notifications')).toBe('Notifications')
      expect(title('/notifications', { tab: 'deliveries', status: 'FAILED', channel: 'ops', from: 'now-24h' })).toBe(
        'Notifications › Delivery log · status FAILED · channel ops · last 24 h',
      )
      expect(title('/notifications', { tab: 'channels' })).toBe('Notifications › Channels')
    })
  })

  describe('admin', () => {
    it('names the section', () => {
      expect(title('/admin')).toBe('Admin')
      expect(title('/admin', { tab: 'users' })).toBe('Admin › Users')
      expect(title('/admin', { tab: 'audit-log', from: 'now-7d' })).toBe('Admin › Audit log · last 7 d')
    })
    it('uses the labels of the Admin tabs', () => {
      for (const section of ADMIN_SECTIONS) {
        if (section.id !== 'system') expect(title('/admin', { tab: section.id })).toBe(`Admin › ${section.label}`)
      }
    })
  })

  it('is undefined for places the trail does not record', () => {
    for (const path of ['/login', '/vdcms', '/vdcms/abc', '/nope', '/devices/a/b/c', '/dev/components', '/services/a/b']) {
      expect(describePlace({ pathname: path, search: {} }, lookups), path).toBeUndefined()
    }
  })

  it('gives the same key to a place whatever its filters are, and a different one for another tab', () => {
    const key = (p: string, s: Record<string, unknown>) => describePlace({ pathname: p, search: s }, lookups)?.key
    expect(key('/alarms', { state: 'open' })).toBe(key('/alarms', { q: 'x', from: 'now-1h' }))
    expect(key('/alarms', {})).not.toBe(key('/alarms', { view: 'incidents' }))
    expect(key('/services/s1', { tab: 'issues' })).toBe(key('/services/s1', {}))
    expect(key('/services/s1', { tab: 'metrics' })).not.toBe(key('/services/s1', {}))
    expect(key('/services/s1', { tab: 'metrics' })).not.toBe(key('/services/s2', { tab: 'metrics' }))
    expect(key('/reports', { report: 'failovers' })).not.toBe(key('/reports', {}))
  })

  it('reads numbers the router made of a typed value', () => {
    expect(title('/services', { q: 2026 })).toBe('Services · “2026”')
  })
})

describe('shortenMiddle and shortId', () => {
  it('keeps short text and cuts long text in the middle to the length asked', () => {
    expect(shortenMiddle('Services', 30)).toBe('Services')
    const cut = shortenMiddle('Services · tag lab · state ALARM · function transcode', 30)
    expect(cut).toHaveLength(30)
    expect(cut.startsWith('Services · tag lab')).toBe(true)
    expect(cut.endsWith('transcode')).toBe(true)
    expect(cut).toContain('…')
  })
  it('shortens long ids only', () => {
    expect(shortId('abc')).toBe('abc')
    expect(shortId('0123456789abcdef')).toBe('01234567…')
  })
})
