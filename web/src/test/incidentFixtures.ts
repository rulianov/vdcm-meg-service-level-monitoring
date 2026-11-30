import type { Incident, IncidentDetail } from '@/api/incidents'
import { alarmFixture, type FakeOptions } from './fakeVdcmApi'
import { labFleet } from './readFixtures'

/**
 * The lab fleet with a rolled-up problem: a TS loss at Alpha's source (the root cause) that explains an output
 * loss on Alpha and a TS out loss on Bravo, affecting Skiff Action HD; a flapping PTS error as an incident of its own
 * on ULTRA; and an earlier incident that has resolved.
 */
export function incidentFleet(patch: Partial<FakeOptions> = {}): FakeOptions {
  const lab = labFleet()
  const ent = (id: string, label: string, vdcm: 'a' | 'b' = 'a') => ({
    entityId: id,
    vdcmId: vdcm,
    vdcmName: vdcm === 'a' ? 'Alpha' : 'Bravo',
    kind: 'output_service',
    label,
  })
  const alarms = (lab.alarms ?? []).map((a) =>
    a.id === 'al1' ? { ...a, role: 'root', incidentId: 'i1' } : a.id === 'al3' ? { ...a, role: 'root', incidentId: 'i2' } : a.id === 'al2' ? { ...a, role: 'standalone', impact: 'none' } : a,
  )
  const out = alarmFixture({
    id: 'al5',
    name: 'Service loss at output',
    severity: 'critical',
    role: 'consequential',
    incidentId: 'i1',
    rootCauseId: 'al1',
    openedAt: '2026-11-05T20:55:02.000Z',
    subject: ent('e5', 'Output 235.1.1.1:50000'),
  })
  const tsOut = alarmFixture({
    id: 'al6',
    name: 'TS Out Loss',
    severity: 'critical',
    role: 'consequential',
    incidentId: 'i1',
    rootCauseId: 'al1',
    openedAt: '2026-11-05T20:55:03.000Z',
    subject: ent('e6', 'Output TS :34003', 'b'),
  })
  const root = alarms.find((a) => a.id === 'al1')
  const pts = alarms.find((a) => a.id === 'al3')
  if (!root || !pts) throw new Error('fixture')

  const services1 = [
    { serviceId: 's1', name: 'Skiff Action HD', health: 'ALARM', impact: 'service' as const },
    { serviceId: 's4', name: 'RTX2', health: 'UNKNOWN', impact: 'redundancy' as const },
  ]
  const i1: IncidentDetail = {
    incident: {
      id: 'i1',
      title: 'TS Loss',
      kind: 'alarm',
      severity: 'critical',
      state: 'open',
      root: { alarmId: 'al1', name: 'TS Loss', category: 'loss', subject: root.subject },
      openedAt: '2026-11-05T20:55:00.000Z',
      affectedServices: { count: 2 },
      alarmCount: 3,
      flapping: false,
    },
    rootAlarm: root,
    consequential: [
      { vdcmId: 'a', vdcmName: 'Alpha', alarms: [out] },
      { vdcmId: 'b', vdcmName: 'Bravo', alarms: [tsOut] },
    ],
    services: services1,
    timeline: [
      { at: '2026-11-05T20:55:00.000Z', kind: 'incident_opened', text: 'Incident opened', actor: 'system' },
      { at: '2026-11-05T20:55:03.000Z', kind: 'alarm.raised', text: 'TS Out Loss opened', alarmId: 'al6' },
    ],
    comments: [],
  }
  const i2: IncidentDetail = {
    incident: {
      id: 'i2',
      title: 'PTS Error',
      kind: 'alarm',
      severity: 'minor',
      state: 'open',
      root: { alarmId: 'al3', name: 'PTS Error', category: 'etr290_p2', subject: pts.subject },
      openedAt: '2026-11-05T20:50:00.000Z',
      affectedServices: { count: 1 },
      alarmCount: 1,
      flapping: true,
    },
    rootAlarm: pts,
    consequential: [],
    services: [{ serviceId: 's2', name: 'ULTRA Champions League', health: 'WARNING', impact: 'service' }],
    timeline: [{ at: '2026-11-05T20:50:00.000Z', kind: 'alarm.flap_start', text: 'PTS Error started flapping', alarmId: 'al3' }],
    comments: [],
  }
  const resolved: Incident = {
    id: 'i0',
    title: 'Input loss',
    kind: 'alarm',
    severity: 'major',
    state: 'resolved',
    root: { alarmId: 'al0', name: 'Input loss', subject: ent('e0', 'Source 9') },
    openedAt: '2026-11-05T17:00:00.000Z',
    resolvedAt: '2026-11-05T17:12:00.000Z',
    affectedServices: { count: 1 },
    alarmCount: 1,
    flapping: false,
  }
  const i0: IncidentDetail = {
    incident: resolved,
    rootAlarm: null,
    consequential: [],
    services: [{ serviceId: 's3', name: 'Halcyon Channel', health: 'OK', impact: 'service' }],
    timeline: [],
    comments: [],
  }
  return {
    ...lab,
    alarms: [...alarms, out, tsOut],
    alarmsOfService: { ...lab.alarmsOfService, al5: ['s1'], al6: ['s1'] },
    incidents: { incidents: [i1, i2, i0] },
    ...patch,
  }
}
