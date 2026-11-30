import type { AvailabilityRow, TimelineBand, TimelineItem } from '@/api/history'
import type { FakeOptions } from './fakeVdcmApi'
import { labFleet } from './readFixtures'

export function availabilityRow(over: Partial<AvailabilityRow> & Pick<AvailabilityRow, 'key' | 'name'>): AvailabilityRow {
  return {
    count: 1,
    availability: 1,
    hasData: true,
    collectingSince: '2026-10-20T08:00:00.000Z',
    periodSeconds: 86_400,
    monitoredSeconds: 86_400,
    coverage: 1,
    okSeconds: 86_400,
    warningSeconds: 0,
    alarmSeconds: 0,
    unknownSeconds: 0,
    maintenanceSeconds: 0,
    unmonitoredSeconds: 0,
    outages: 0,
    outageSeconds: 0,
    longestOutageSeconds: 0,
    restored: 0,
    mttrSeconds: null,
    failovers: 0,
    incidents: 0,
    worstIncidents: [],
    erroredSeconds: null,
    ...over,
  }
}

/** Three services: one with an outage, a clean one, one with no history at all. */
export function serviceAvailability(): AvailabilityRow[] {
  return [
    availabilityRow({
      key: 's1',
      serviceId: 's1',
      name: 'Skiff Action HD',
      availability: 0.9979,
      okSeconds: 86_220,
      alarmSeconds: 180,
      monitoredSeconds: 86_400,
      outages: 2,
      outageSeconds: 180,
      longestOutageSeconds: 120,
      restored: 2,
      mttrSeconds: 90,
      incidents: 1,
      worstIncidents: [
        {
          id: 'i1',
          title: 'TS Loss on Source',
          severity: 'critical',
          openedAt: '2026-11-05T10:00:00Z',
          resolvedAt: '2026-11-05T10:02:00Z',
          durationSeconds: 120,
        },
      ],
    }),
    availabilityRow({ key: 's3', serviceId: 's3', name: 'Halcyon Channel', availability: 1, failovers: 1 }),
    availabilityRow({
      key: 's4',
      serviceId: 's4',
      name: 'RTX2',
      availability: null,
      hasData: false,
      collectingSince: null,
      monitoredSeconds: 0,
      okSeconds: 0,
      unmonitoredSeconds: 86_400,
      coverage: 0,
    }),
    availabilityRow({
      key: 's2',
      serviceId: 's2',
      name: 'ULTRA Champions League',
      availability: 0.99,
      alarmSeconds: 864,
      okSeconds: 20_736,
      monitoredSeconds: 21_600,
      unmonitoredSeconds: 64_800,
      coverage: 0.25,
      collectingSince: '2026-11-05T18:00:00.000Z',
      outages: 1,
      outageSeconds: 864,
    }),
  ]
}

const at = (hhmm: string) => `2026-11-05T${hhmm}:00.000Z`

export function timelineItems(): TimelineItem[] {
  return [
    {
      id: 'st1',
      at: at('10:00'),
      kind: 'state',
      sub: 'service',
      title: 'OK → ALARM',
      state: 'ALARM',
      fromState: 'OK',
      until: at('10:02'),
      severity: 'major',
      source: 'state_interval',
      detail: 'TS Loss',
    },
    {
      id: 'al-r',
      at: at('10:00'),
      kind: 'alarm',
      sub: 'raised',
      title: 'TS Loss',
      severity: 'critical',
      alarmId: 'al1',
      entityId: 'e1',
      entity: 'Source 233.1.1.1:50000',
      vdcmId: 'a',
      vdcmName: 'Alpha',
      source: 'alarm_event',
      detail: 'from history',
    },
    {
      id: 'al-c',
      at: at('10:02'),
      kind: 'alarm',
      sub: 'cleared',
      title: 'TS Loss',
      severity: 'critical',
      alarmId: 'al1',
      entityId: 'e1',
      entity: 'Source 233.1.1.1:50000',
      vdcmId: 'a',
      vdcmName: 'Alpha',
      source: 'alarm_event',
    },
    {
      id: 'st2',
      at: at('10:02'),
      kind: 'state',
      sub: 'service',
      title: 'ALARM → OK',
      state: 'OK',
      fromState: 'ALARM',
      source: 'state_interval',
    },
    {
      id: 'fo1',
      at: at('12:30'),
      kind: 'failover',
      sub: 'failover',
      title: 'Failover',
      severity: 'warning',
      detail: 'stage 1: Alpha (main) → Bravo (backup)',
      source: 'path',
    },
    {
      id: 'cfg1',
      at: at('14:00'),
      kind: 'config_change',
      sub: 'config_change',
      title: 'modified output service Skiff Action HD',
      vdcmId: 'a',
      vdcmName: 'Alpha',
      source: 'event',
      actor: 'discovery',
    },
  ]
}

export function timelineBands(): TimelineBand[] {
  return [
    { state: 'UNMONITORED', from: at('00:00'), to: at('08:00') },
    { state: 'OK', from: at('08:00'), to: at('10:00') },
    { state: 'ALARM', from: at('10:00'), to: at('10:02') },
    { state: 'OK', from: at('10:02'), to: at('20:00') },
  ]
}

/** The lab fleet with history for service s1 and the three reports. */
export function historyFleet(over: Partial<NonNullable<FakeOptions['history']>> = {}): FakeOptions {
  return {
    ...labFleet(),
    history: {
      timelines: {
        s1: { items: timelineItems(), bands: timelineBands(), collectingSince: at('08:00') },
        s3: { items: [], bands: [], collectingSince: null },
      },
      availability: {
        service: serviceAvailability(),
        tag: [availabilityRow({ key: 'premium', name: 'premium', count: 3, availability: 0.995 })],
        // A service on devices tagged Dallas and Lab is in both groups; Untagged are the services of devices without a tag.
        deviceTag: [
          availabilityRow({ key: 'Dallas', name: 'Dallas', count: 2, availability: 0.99 }),
          availabilityRow({ key: 'Lab', name: 'Lab', count: 2, availability: 0.995 }),
          availabilityRow({ key: 'none', name: 'Untagged', count: 1, availability: 1 }),
        ],
      },
      offenders: [
        {
          kind: 'service',
          id: 's1',
          name: 'Skiff Action HD',
          incidents: 1,
          outages: 2,
          downtimeSeconds: 180,
          longestOutageSeconds: 120,
          availability: 0.9979,
        },
        {
          kind: 'vdcm',
          id: 'b',
          name: 'Bravo',
          incidents: 3,
          outages: 1,
          downtimeSeconds: 3600,
          longestOutageSeconds: 3600,
          availability: 0.95,
        },
      ],
      failovers: {
        items: [{ serviceId: 's2', name: 'ULTRA Champions League', failovers: 2, switchBacks: 1, last: at('12:30') }],
        events: [
          {
            at: at('12:30'),
            serviceId: 's2',
            name: 'ULTRA Champions League',
            kind: 'switch_back',
            stage: 1,
            from: 'Bravo (backup)',
            to: 'Alpha (main)',
            source: 'path',
          },
          {
            at: at('11:00'),
            serviceId: 's2',
            name: 'ULTRA Champions League',
            kind: 'failover',
            stage: 1,
            from: 'Alpha (main)',
            to: 'Bravo (backup)',
            source: 'path',
          },
        ],
      },
      notes: ['Errored seconds are not computed: they need the metric store, which these reports do not read.'],
      ...over,
    },
  }
}
