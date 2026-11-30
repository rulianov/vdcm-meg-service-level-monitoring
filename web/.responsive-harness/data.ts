// Synthetic fixtures for the responsive review. No real device, address or stream id. Deterministic (seeded).
import type { AlarmItem } from '@/api/alarms'
import type { ServiceMember, ServiceSummary } from '@/api/services'
import type { Vdcm } from '@/api/vdcms'
import { alarmFixture, memberFixture, serviceFixture, vdcmFixture, type FakeOptions } from '@/test/fakeVdcmApi'
import { channelFixture, deliveryFixture, ruleFixture, silenceFixture, windowFixture } from '@/test/fakeNotifyApi'
import { auditEntryFixture, userFixture } from '@/test/fakeAdminApi'
import { IDENTITY_STATES } from '@/test/redundancyFixtures'
import { explorerMetricsOptions, explorerServiceCatalogue, explorerVdcmCatalogue } from '@/test/explorerFixtures'
import * as fx from '@/test/groupFixtures'
import { withRelations } from '@/test/backupFixtures'
import { availabilityRow, timelineBands, timelineItems } from '@/test/historyFixtures'
import { healthyHost } from '@/test/fakeHealthApi'
import { labThumbnails } from '@/test/fakeThumbnailApi'
import { loopbackChain, loopbackPackager, loopbackReturn, loopbackSRT, loopbackSRTReturn } from './loopbackFixtures'

export type DataSet = 'varied' | 'few' | 'many' | 'empty'

let seed = 7
const rnd = () => {
  seed = (seed * 1664525 + 1013904223) % 4294967296
  return seed / 4294967296
}
const pick = <T,>(xs: readonly T[]): T => xs[Math.floor(rnd() * xs.length)] as T

const NAMES = [
  'RTX2', 'ZDX', 'Skiff Action HD', 'ULTRA Champions League', 'Halcyon Channel', 'BBX One London HD', 'A',
  'Eurosprint 1 Germany Ultra Long Programme Name Feed Contribution Primary', 'TX1', 'Discovery Channel Europe Nordic Region Multi Audio Version',
  'CNX International', 'The Gold Plaza', 'Sport 24', 'Canax+ Premium League 4K HDR Dolby Atmos Alternate Language Commentary Feed', 'ESPORT',
  'Ä1 Radio Österreich', 'Телеканал Страна 24', 'NKX World-Japan', 'Al Jasper English', 'FIESTA World Cup 2026 Match 64 Final Host Broadcast Clean Feed',
]
const FUNCTIONS = ['passthrough', 'protocol_conversion', 'descrambling', 'transcode', 'encode', 'abr', 'hls', 'dash', 'cmaf', 'decode']
const HEALTHS = ['OK', 'OK', 'OK', 'WARNING', 'ALARM', 'UNKNOWN', 'MAINTENANCE']
const DEVICE_NAMES = ['Alpha', 'Bravo', 'xcoder-03', 'MUX 01', 'edge-transcoder-frankfurt-rack-12-slot-4-primary', 'vdcm-lab-2', 'NYC-DC2-vDCM-17', 'Z']
const TAGS = ['lab', 'prod', 'frankfurt', 'nyc', 'core-contribution-primary-site', 'dr', 'ultra', 'backup-site-east', 'test', 'emea']
const ISSUES = [
  ['TS Loss', 'critical'], ['PTS Error', 'minor'], ['Input bitrate low', 'warning'], ['Licensing Warning', 'warning'], ['SRT input link lost', 'major'],
  ['Output TS continuity counter errors exceeding the configured threshold on the primary egress path', 'major'], ['PAT Error', 'critical'], ['x', 'info'],
] as const
const WHERE_LABELS = [
  'Source 233.1.1.1:50000', 'OUT SRT :26010', 'ULTRA proc', 'Board 2 / Port 1 / Transcoder Pipeline 3 / Video Encoder Output Slot 12 / HEVC Main10 profile', 'Alpha', 'IN SDI 4',
]

const iso = (minAgo: number) => new Date(Date.parse('2026-11-19T10:00:00.000Z') - minAgo * 60_000).toISOString()

function makeVdcms(n: number): Vdcm[] {
  const out: Vdcm[] = []
  for (let i = 0; i < n; i++) {
    const name = i < DEVICE_NAMES.length ? DEVICE_NAMES[i]! : `${pick(DEVICE_NAMES)}-${String(i)}`
    const down = i % 7 === 3
    const tagCount = i % 5 === 0 ? 0 : i % 4 === 1 ? 6 : 1 + (i % 3)
    out.push(
      vdcmFixture({
        id: `v${String(i)}`,
        name,
        mgmtHost: i % 6 === 2 ? 'edge-transcoder-frankfurt-rack-12.broadcast.corp.example.internal' : `10.${String(i % 200)}.${String(i % 250)}.${String(i + 1)}`,
        deviceName: i % 3 === 0 ? 'a-long-device-name-reported-by-the-box-itself' : undefined,
        swVersion: i % 3 === 0 ? '26.1.2-93' : undefined,
        product: i % 5 === 4 ? 'meg' : 'vdcm',
        health: down ? 'ALARM' : i % 5 === 1 ? 'WARNING' : i % 11 === 6 ? 'UNKNOWN' : 'OK',
        reachability: down ? { rest: 'down', serviceMetrics: 'down', hostMetrics: 'down', since: iso(90) } : { rest: 'up', serviceMetrics: 'up', hostMetrics: 'up' },
        tags: Array.from({ length: tagCount }, (_, k) => TAGS[(i + k) % TAGS.length]!),
        enabled: i % 13 !== 9,
        ha: i % 4 === 0 ? { groupId: `g${String(Math.floor(i / 4))}`, role: i % 8 === 0 ? 'main' : 'backup', groupName: 'Primary-and-backup-pair-' + String(Math.floor(i / 4)), groupType: 'pair', state: 'ok' } : { groupId: null, role: 'standalone' },
        lastDiscoveryAt: iso(i * 3),
      }),
    )
  }
  return out
}

const IDENT = [
  { basis: 'sync_id', confidence: 0.95, reliable: true, reason: 'Same sync id on every member' },
  { basis: 'name', confidence: 0.4, reliable: false, reason: 'Only the name matches' },
  { basis: 'generic_name', confidence: 0.2, reliable: false, reason: 'Generic name' },
  undefined,
] as const

function makeServices(n: number, vdcms: Vdcm[]): { services: ServiceSummary[]; members: Record<string, ServiceMember[]>; alarms: AlarmItem[]; alarmsOfService: Record<string, string[]> } {
  const services: ServiceSummary[] = []
  const members: Record<string, ServiceMember[]> = {}
  const alarms: AlarmItem[] = []
  const alarmsOfService: Record<string, string[]> = {}
  const reds = [IDENTITY_STATES.mainOnAir, IDENTITY_STATES.onBackup, IDENTITY_STATES.standbyWarning, IDENTITY_STATES.unprotected, IDENTITY_STATES.bothLost, undefined]
  for (let i = 0; i < n; i++) {
    const id = `s${String(i)}`
    const base = NAMES[i % NAMES.length]!
    const name = i >= NAMES.length ? `${base} ${String(Math.floor(i / NAMES.length) + 1)}` : base
    const health = i < 6 ? (['ALARM', 'WARNING', 'UNKNOWN', 'OK', 'MAINTENANCE', 'ALARM'] as const)[i]! : pick(HEALTHS)
    const devCount = i % 9 === 0 ? 8 : i % 4 === 1 ? 1 : 1 + Math.floor(rnd() * 3)
    const vd = Array.from({ length: devCount }, (_, k) => vdcms[(i + k) % vdcms.length]!).map((v) => ({ id: v.id, name: v.name }))
    const fnCount = i % 5 === 0 ? 6 : 1 + Math.floor(rnd() * 3)
    const bad = health === 'ALARM' || health === 'WARNING'
    const [title, severity] = pick(ISSUES)
    const where = { entityId: `e-${id}`, vdcmId: vd[0]!.id, vdcmName: vd[0]!.name, kind: 'source', label: pick(WHERE_LABELS) }
    const tagged = i % 3 === 0 ? Array.from({ length: i % 6 === 0 ? 7 : 2 }, (_, k) => TAGS[(i + k) % TAGS.length]!) : undefined
    const svc = serviceFixture({
      id,
      name,
      channelId: i % 2 === 0 ? name.toLowerCase().replace(/\W+/g, '-') : i % 7 === 1 ? 'a-rather-long-channel-identifier-from-the-vdcm-configuration-0001' : undefined,
      health,
      healthSince: iso(5 + i * 17),
      functions: Array.from({ length: fnCount }, (_, k) => FUNCTIONS[(i + k) % FUNCTIONS.length]!),
      vdcms: vd,
      alarmCount: bad ? 1 + (i % 12) * 7 : 0,
      ...(bad && { worstIssue: { alarmId: `al-${id}`, title, severity, since: iso(3 + i), where } }),
      tags: [],
      ...(tagged && { deviceTags: tagged }),
      ...(reds[i % reds.length] && { redundancy: reds[i % reds.length]! }),
      ...(IDENT[i % IDENT.length] && { identity: IDENT[i % IDENT.length]! }),
      ...(i % 10 === 5 && { notes: ['The backup input 233.33.1.2:50000 carries the programme'] }),
    })
    services.push(svc)
    members[id] = [
      memberFixture({ entityId: `m1-${id}`, vdcmId: vd[0]!.id, vdcmName: vd[0]!.name, role: 'source', kind: 'source', label: 'Source 233.1.1.' + String(i % 250) + ':50000', protocol: 'UDP' }),
      memberFixture({ entityId: `m2-${id}`, vdcmId: vd[0]!.id, vdcmName: vd[0]!.name, role: 'output', kind: 'output_service', label: i % 3 === 0 ? 'Output ' + name + ' multi-bitrate ladder rendition 1080p50 HEVC' : 'OUT SRT :26' + String(i % 100).padStart(3, '0') }),
    ]
    if (bad) {
      alarms.push(
        alarmFixture({
          id: `al-${id}`,
          name: title,
          severity,
          subject: where,
          openedAt: iso(3 + i),
          ...(i % 4 === 0 && { subjectText: 'TS 233.1.1.1:50000 ' + 'path/segment/'.repeat(8) }),
          deviceTags: tagged,
        }),
      )
      alarmsOfService[`al-${id}`] = [id]
    }
  }
  return { services, members, alarms, alarmsOfService }
}

export function buildFixtures(set: DataSet): FakeOptions {
  seed = 7
  const nServices = set === 'few' ? 3 : set === 'many' ? 600 : set === 'empty' ? 0 : 60
  const nDevices = set === 'few' ? 2 : set === 'many' ? 400 : set === 'empty' ? 0 : 30
  const vdcms = makeVdcms(nDevices)
  const { services, members, alarms: svcAlarms, alarmsOfService } = nServices > 0 ? makeServices(nServices, vdcms) : { services: [], members: {}, alarms: [], alarmsOfService: {} }
  // Extra alarms: many, cleared, flapping, device-level, long.
  const extra: AlarmItem[] = []
  const nExtra = set === 'few' ? 2 : set === 'many' ? 800 : set === 'empty' ? 0 : 120
  for (let i = 0; i < nExtra; i++) {
    const v = vdcms[i % Math.max(vdcms.length, 1)]
    if (!v) break
    extra.push(
      alarmFixture({
        id: `x${String(i)}`,
        name: pick(ISSUES)[0],
        severity: pick(['critical', 'major', 'minor', 'warning', 'info']),
        state: pick(['open', 'open', 'open', 'flapping', 'cleared', 'clearing']),
        flapCount: i % 5 === 0 ? 12 : 0,
        category: pick(['loss', 'etr290_p1', 'etr290_p2', 'licence', 'srt']),
        subject: { entityId: `ex${String(i)}`, vdcmId: v.id, vdcmName: v.name, kind: 'source', label: pick(WHERE_LABELS) },
        subjectText: i % 3 === 0 ? 'TS 233.1.1.1:50000 ' + 'a/very/long/where/path/'.repeat(6) : undefined,
        openedAt: iso(i * 11 + 2),
        deviceTags: v.tags,
        pids: i % 6 === 0 ? ['256', '257', '258', '481', '482', '4096', '4097', '4098'] : undefined,
        ...(i % 4 === 0 && { clearedAt: iso(i * 11) }),
        ...(i % 3 === 1 && { services: [{ id: services[0]?.id ?? 's0', name: services[0]?.name ?? 'S', health: 'ALARM' }, { id: services[1]?.id ?? 's1', name: services[1]?.name ?? 'S', health: 'OK' }] }),
      }),
    )
  }
  const alarms = [...svcAlarms, ...extra]
  const users = Array.from({ length: set === 'many' ? 120 : 14 }, (_, i) =>
    userFixture({
      id: `u${String(i + 10)}`,
      username: i === 3 ? 'a.very.long.user.name.from.the.directory@broadcaster.example.org' : `user${String(i)}`,
      displayName: i % 3 === 0 ? 'Maximilian-Alexander Featherstonehaugh-Wolfeschlegelstein' : `User ${String(i)}`,
      email: i % 2 === 0 ? `user${String(i)}@example.org` : '',
      role: (['viewer', 'operator', 'engineer', 'admin'] as const)[i % 4]!,
      locked: i % 7 === 2,
      disabled: i % 9 === 4,
    }),
  )
  users.unshift(userFixture({ id: 'u1', username: 'alice', displayName: 'Alice', role: 'admin' }))
  const audit = Array.from({ length: set === 'many' ? 400 : 40 }, (_, i) =>
    auditEntryFixture({
      id: `a${String(i)}`,
      at: iso(i * 9),
      actor: i % 5 === 0 ? 'a.very.long.user.name.from.the.directory@broadcaster.example.org' : 'alice',
      action: pick(['vdcm.update', 'user.create', 'notification.channel.update', 'alarm.ack', 'settings.update']),
      target: i % 4 === 0 ? 'edge-transcoder-frankfurt-rack-12.broadcast.corp.example.internal:8443/some/long/target/path' : '192.0.2.103',
    }),
  )
  const channels = [
    channelFixture({ id: 'c1', name: 'NOC Slack', type: 'slack' }),
    channelFixture({ id: 'c2', name: 'On-call email distribution list for the Frankfurt playout and contribution teams', type: 'email', secretsSet: { password: true } }),
    channelFixture({ id: 'c3', name: 'Z', type: 'webhook', enabled: false }),
    channelFixture({ id: 'c4', name: 'MS Teams - Broadcast Operations', type: 'teams' }),
    channelFixture({ id: 'c5', name: 'Telegram', type: 'telegram' }),
  ]
  // The Path tab (the flow view of redundancy groups) and the Metrics tabs need their own fixtures: service `gp` and the first service / device.
  const gp = withRelations(serviceFixture({ id: 'gp', name: 'The Gold Plaza', functions: ['transcode'], health: 'OK' }), fx.goldPlazaRelations())
  const goldPlaza = fx.goldPlaza()
  if (set !== 'empty' && set !== 'few') services.push(gp)
  // A loopback (an internal note that is not part of this repository): /services/lb and /services/lbr.
  if (set !== 'empty' && set !== 'few') {
    services.push(serviceFixture({ id: 'lb', name: 'News 24', functions: ['passthrough'], health: 'OK' }))
    services.push(serviceFixture({ id: 'lbr', name: 'News 24 HD', functions: ['passthrough', 'transcode'], health: 'OK' }))
    services.push(serviceFixture({ id: 'ls', name: 'News 24 SRT', functions: ['passthrough'], health: 'OK' }))
    services.push(serviceFixture({ id: 'lsr', name: 'News 24 return', functions: ['passthrough'], health: 'OK' }))
    services.push(serviceFixture({ id: 'la', name: 'News 24 OTT', functions: ['abr'], health: 'OK' }))
  }
  return {
    role: 'admin',
    vdcms,
    services,
    path: set === 'empty' || set === 'few' ? {} : {
      paths: { gp: goldPlaza, lb: loopbackChain, lbr: loopbackReturn, ls: loopbackSRT, lsr: loopbackSRTReturn, la: loopbackPackager },
      shared: { gp: { ...goldPlaza, serviceId: 'gp', label: '', services: [{ id: 'gp', name: 'The Gold Plaza', functions: ['transcode'], health: 'OK' }], branches: 1, omitted: 0, skipped: [] } },
    },
    health: { vdcms: Object.fromEntries(vdcms.slice(0, 8).map((v) => [v.id, healthyHost()])) },
    thumbnails: { positions: Object.fromEntries(services.slice(0, 6).map((x) => [x.id, labThumbnails()])) },
    history: {
      timelines: Object.fromEntries(services.slice(0, 12).map((x) => [x.id, { items: timelineItems(), bands: timelineBands(), collectingSince: iso(60 * 24 * 9) }])),
      availability: {
        service: services.map((x, i) =>
          availabilityRow({
            key: x.id,
            serviceId: x.id,
            name: x.name,
            availability: 1 - (i % 9) * 0.0031,
            okSeconds: 86_000,
            alarmSeconds: (i % 9) * 270,
            outages: i % 6,
            outageSeconds: (i % 9) * 270,
            longestOutageSeconds: (i % 9) * 120,
            restored: i % 6,
            mttrSeconds: i % 3 === 0 ? null : 95 + i,
            failovers: i % 4,
            incidents: i % 5,
            worstIncidents: i % 5 === 0 ? [] : [{ id: `i${String(i)}`, title: 'Output TS continuity counter errors exceeding the configured threshold on the primary egress path', severity: 'critical', openedAt: iso(300 + i), resolvedAt: iso(290 + i), durationSeconds: 600 }],
          }),
        ),
        tag: TAGS.map((t, i) => availabilityRow({ key: t, name: t, count: 3 + i, availability: 0.99 + i * 0.0008 })),
        deviceTag: TAGS.map((t, i) => availabilityRow({ key: t, name: t, count: 2 + i, availability: 0.98 + i * 0.001 })),
      },
      offenders: Array.from({ length: set === 'empty' ? 0 : 30 }, (_, i) => ({
        kind: (i % 3 === 0 ? 'vdcm' : 'service') as 'vdcm' | 'service',
        id: i % 3 === 0 ? `v${String(i % 28)}` : `s${String(i)}`,
        name: i % 3 === 0 ? DEVICE_NAMES[i % DEVICE_NAMES.length]! : NAMES[i % NAMES.length]!,
        incidents: 1 + (i % 7),
        outages: i % 5,
        downtimeSeconds: 3600 - i * 90,
        longestOutageSeconds: 1800 - i * 40,
        availability: 0.95 + i * 0.001,
      })),
      failovers: {
        items: services.slice(0, 12).map((x, i) => ({ serviceId: x.id, name: x.name, failovers: 1 + (i % 4), switchBacks: i % 3, last: iso(40 + i * 33) })),
        events: services.slice(0, 20).map((x, i) => ({
          at: iso(40 + i * 17),
          serviceId: x.id,
          name: x.name,
          kind: (i % 2 === 0 ? 'failover' : 'switch_back') as 'failover' | 'switch_back',
          stage: 1 + (i % 2),
          from: i % 3 === 0 ? 'edge-transcoder-frankfurt-rack-12-slot-4-primary (main) input 233.30.1.3:50000' : 'Bravo (backup)',
          to: 'Alpha (main)',
          source: 'event',
        })),
      },
    },
    metrics: explorerMetricsOptions({
      services: { s0: explorerServiceCatalogue('s0'), s1: explorerServiceCatalogue('s1') },
      vdcms: { v1: explorerVdcmCatalogue('v1') },
    }),
    members,
    alarms,
    alarmsOfService,
    alarmServices: Object.fromEntries(extra.filter((a) => a.services).map((a) => [a.id, a.services!])),
    activity: Array.from({ length: set === 'empty' ? 0 : 25 }, (_, i) => ({
      at: iso(i * 7),
      kind: pick(['alarm.raised', 'alarm.cleared', 'config_change']),
      text: i % 3 === 0 ? 'Output TS continuity counter errors exceeding the configured threshold on the primary egress path - Source 233.1.1.1:50000' : 'TS Loss - Source 2',
      vdcmId: vdcms[i % Math.max(vdcms.length, 1)]?.id ?? 'a',
      vdcmName: vdcms[i % Math.max(vdcms.length, 1)]?.name ?? 'Alpha',
    })),
    admin: { users, audit },
    notify: {
      channels: set === 'empty' ? [] : channels,
      rules: set === 'empty' ? [] : [
        ruleFixture({ id: 'r1', name: 'Critical to NOC', channelIds: ['c1'] }),
        ruleFixture({ id: 'r2', position: 1, name: 'Everything on the frankfurt contribution primary site to every channel we have, including email and teams', channelIds: ['c1', 'c2', 'c3', 'c4', 'c5'] }),
      ],
      windows: set === 'empty' ? [] : [windowFixture({ id: 'w1', reason: 'Core switch upgrade in the Frankfurt site, expected to take the contribution links down repeatedly during the night', scope: { serviceIds: [], vdcmIds: [], haGroupIds: [], tags: TAGS.slice(0, 7) } })],
      silences: set === 'empty' ? [] : [silenceFixture({ id: 'si1', reason: 'Known issue, ticket pending with the vendor for the transcoder firmware regression seen on the primary path', matcher: { alarmName: 'Output TS continuity counter errors exceeding the configured threshold on the primary egress path*' } })],
      deliveries: set === 'empty' ? [] : Array.from({ length: 30 }, (_, i) =>
        deliveryFixture({
          id: `d${String(i)}`,
          channelName: channels[i % channels.length]!.name,
          title: i % 3 === 0 ? '[MAJOR] Alarm opened: Output TS continuity counter errors exceeding the configured threshold on the primary egress path' : '[MAJOR] Alarm opened: SRT input link lost',
          status: pick(['sent', 'sent', 'failed', 'pending']),
          createdAt: iso(i * 13),
        }),
      ),
    },
  }
}
