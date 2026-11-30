import { alarmFixture, serviceFixture, vdcmFixture, type FakeOptions } from './fakeVdcmApi'

/** A small fleet: two vDCMs, four services (one of each unhealthy state) and four alarms. */
export function labFleet(): FakeOptions {
  return {
    vdcms: [
      vdcmFixture({ id: 'a', name: 'Alpha', mgmtHost: '10.0.0.1' }),
      vdcmFixture({ id: 'b', name: 'Bravo', mgmtHost: '10.0.0.2', reachability: { rest: 'down', serviceMetrics: 'down', hostMetrics: 'down' }, health: 'ALARM' }),
    ],
    services: [
      serviceFixture({ id: 's3', name: 'Halcyon Channel', channelId: 'halcyon', health: 'OK', functions: ['transcode', 'abr', 'hls'] }),
      serviceFixture({
        id: 's2',
        name: 'ULTRA Champions League',
        health: 'WARNING',
        protected: true,
        functions: ['transcode', 'protocol_conversion'],
        vdcms: [{ id: 'a', name: 'Alpha' }, { id: 'b', name: 'Bravo' }],
        alarmCount: 1,
        worstIssue: {
          alarmId: 'al3',
          title: 'PTS Error',
          severity: 'minor',
          since: '2026-11-05T20:50:00.000Z',
          where: { entityId: 'e3', vdcmId: 'a', vdcmName: 'Alpha', kind: 'processing_service', label: 'ULTRA proc' },
        },
      }),
      serviceFixture({
        id: 's1',
        name: 'Skiff Action HD',
        channelId: 'skiff-action',
        health: 'ALARM',
        alarmCount: 1,
        worstIssue: {
          alarmId: 'al1',
          title: 'TS Loss',
          severity: 'critical',
          since: '2026-11-05T20:55:00.000Z',
          where: { entityId: 'e1', vdcmId: 'a', vdcmName: 'Alpha', kind: 'source', label: 'Source 233.1.1.1:50000' },
        },
      }),
      serviceFixture({ id: 's4', name: 'RTX2', health: 'UNKNOWN', vdcms: [{ id: 'b', name: 'Bravo' }] }),
    ],
    members: {
      s1: [
        { entityId: 'e1', vdcmId: 'a', vdcmName: 'Alpha', kind: 'source', label: 'Source 233.1.1.1:50000', protocol: 'UDP', role: 'source' },
        { entityId: 'e2', vdcmId: 'a', vdcmName: 'Alpha', kind: 'output_service', label: 'Skiff Action HD', role: 'output_ts' },
      ],
    },
    alarms: [
      alarmFixture({ id: 'al4', name: 'Input bitrate low', severity: 'warning', state: 'cleared', clearedAt: '2026-11-05T19:10:00.000Z', clearInferred: true, openedAt: '2026-11-05T19:00:00.000Z', category: 'etr290_p3' }),
      alarmFixture({ id: 'al3', name: 'PTS Error', severity: 'minor', state: 'flapping', flapCount: 7, category: 'etr290_p2', subject: { entityId: 'e3', vdcmId: 'a', vdcmName: 'Alpha', kind: 'processing_service', label: 'ULTRA proc' }, openedAt: '2026-11-05T20:50:00.000Z' }),
      alarmFixture({
        id: 'al2',
        name: 'Licensing Warning',
        severity: 'warning',
        category: 'licence',
        subject: { vdcmId: 'b', vdcmName: 'Bravo', label: 'Bravo' },
        openedAt: '2026-11-05T18:00:00.000Z',
      }),
      alarmFixture({
        id: 'al1',
        name: 'TS Loss',
        severity: 'critical',
        subjectText: 'TS 233.1.1.1:50000',
        detail: { TS: ['233.1.1.1:50000'] },
        openedAt: '2026-11-05T20:55:00.000Z',
        subject: { entityId: 'e1', vdcmId: 'a', vdcmName: 'Alpha', kind: 'source', label: 'Source 233.1.1.1:50000' },
      }),
    ],
    events: {
      al1: [
        { at: '2026-11-05T20:55:00.000Z', kind: 'raised', source: 'poller', payload: { severity: 'Major' } },
        { at: '2026-11-05T20:56:00.000Z', kind: 'severity_changed', source: 'policy', payload: {} },
      ],
    },
    alarmServices: { al1: [{ id: 's1', name: 'Skiff Action HD', health: 'ALARM' }] },
    alarmsOfService: { al1: ['s1'], al4: ['s1'], al3: ['s2'] },
    activity: [
      { at: '2026-11-05T21:03:00.000Z', kind: 'alarm.raised', text: 'TS Loss — Source 233.1.1.1:50000', vdcmId: 'a', vdcmName: 'Alpha' },
      { at: '2026-11-05T20:30:00.000Z', kind: 'alarm.cleared', text: 'Input bitrate low — Source 2', vdcmId: 'a', vdcmName: 'Alpha' },
      { at: '2026-11-05T20:10:00.000Z', kind: 'config_change', text: 'added source Source 9', vdcmId: 'b', vdcmName: 'Bravo' },
    ],
  }
}
