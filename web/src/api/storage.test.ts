import { describe, expect, it } from 'vitest'
import { normaliseAction, normaliseReport } from './storage'

describe('storage payloads with null lists', () => {
  it('turns every null list of a report into an empty one (a fresh install has no forecast history)', () => {
    const r = normaliseReport({
      checkedAt: '2026-11-09T07:00:00Z',
      source: 'sampler',
      level: 'ok',
      disks: [{ id: 'd', volumes: null, method: 'statfs', totalBytes: 1, freeBytes: 1, usedBytes: 0, percentFree: 100, components: null, level: 'ok', forecast: { windows: null, daysUntilFull: null, note: 'not enough history yet' } }],
      postgres: { reachable: true, databaseBytes: 1, clusterBytes: 1, walBytes: 0, walKnown: true, topTables: null },
      victoriametrics: { reachable: true, dataBytes: 1, series: 1, freeLimitBytes: 0, readOnly: false, oldestSample: null },
      unmeasured: null,
      thresholds: { warnPercentFree: 20, warnFreeGiB: 10, criticalPercentFree: 10, criticalFreeGiB: 5 },
      clearMarginPercent: 3,
      alarms: null,
      issues: null,
      sampleSeconds: 60,
      cleanup: { enabled: true, dryRun: false, last: null },
      notices: null,
    })
    expect(r.disks[0]?.forecast?.windows).toEqual([])
    expect(r.disks[0]?.components).toEqual([])
    expect(r.disks[0]?.volumes).toEqual([])
    expect(r.postgres.topTables).toEqual([])
    expect([r.unmeasured, r.alarms, r.issues, r.notices]).toEqual([[], [], [], []])
  })
  it('survives a report without disks, postgres lists or cleanup', () => {
    const r = normaliseReport({ postgres: { reachable: false, databaseBytes: 0, clusterBytes: 0, walBytes: 0, walKnown: false } } as never)
    expect(r.disks).toEqual([])
    expect(r.cleanup.last).toBeNull()
  })
  it('gives a cleanup action without a result an empty one', () => {
    const a = normaliseAction({ id: 1, result: null } as never)
    expect(a.result).toEqual({ rows: 0, tables: {}, notes: [] })
  })
})
