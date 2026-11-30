// Fixture cases for the harness: the real fixtures of src/test where they exist, and a few extra ones built with the same helpers
// (nested alternate with backups, Mixed with three backups of other programmes, dual-path merge, the states of the catalogue).
;(globalThis as unknown as { vi: unknown }).vi = { fn: (impl: unknown) => impl }

import type { AlarmItem } from '@/api/alarms'
import type { ServicePath, SharedPath } from '@/api/path'
import type { ServiceMember } from '@/api/services'
import type { ThumbPosition } from '@/api/thumbnails'
import type { ServiceRelation } from '@/api/relations'
import { EP, xcoderPath } from '@/test/endpointFixtures'
import { positionFixture } from '@/test/fakeThumbnailApi'
import { alarmFixture, memberFixture } from '@/test/fakeVdcmApi'
import * as fx from '@/test/groupFixtures'
import raw from '@/test/labGoldPlaza.json'
import { sharedSoccerLike } from '@/test/labSharedLike'


const nestedAlt = fx.nestedAlternate
const mixedThree = fx.mixedBackups
const mergeDual = fx.mergeDual

/** The same-name case with a chosen state, for the states of the catalogue. */
export const same = fx.sameNameBackup

/** The exports of the lab (src/test/labShared*.json) when they are there, else the synthetic stand-in built from the real stored path of The Gold Plaza. */
const exported = import.meta.glob('../src/test/labShared*.json', { eager: true, import: 'default' }) as Record<string, SharedPath>
const labShared = (name: string): SharedPath => exported[`../src/test/${name}.json`] ?? sharedSoccerLike().path

/** `shared`: the path the shared-path endpoint serves, when it is not the one of the case. */
export interface Case {
  path: ServicePath
  rel: ServiceRelation[]
  title: string
  shared?: SharedPath
  /** Network-endpoint pages: the Members tab, the alarm list, the thumbnails of the service. */
  members?: ServiceMember[]
  alarms?: AlarmItem[]
  thumbnails?: ThumbPosition[]
}

import labRaw from '../src/test/labGoldPlaza.json'

export const CASES: Record<string, () => Case> = {
  // The network endpoint of SRT and RIST streams (docs/DESIGN_STREAM_ENDPOINTS.md): the signal lanes of The Gold Plaza with endpoints, and a plain device.
  endpoints: () => ({ title: 'The Gold Plaza, with network endpoints', path: fx.goldPlaza({ endpoints: true }), rel: fx.goldPlazaRelations() }),
  endpoints_xcoder: () => ({ title: 'xCoder 03, SRT and RIST endpoints', path: xcoderPath(), rel: [] }),
  endpoints_pages: () => ({
    title: 'Members, alarms and thumbnails with network endpoints',
    path: xcoderPath(),
    rel: [],
    members: [
      memberFixture({ entityId: 'm1', vdcmName: 'xCoder 03', role: 'input', kind: 'source', label: 'SRT caller 192.0.2.16:34001', protocol: 'SRT', endpoint: EP.srtCallerIn }),
      memberFixture({ entityId: 'm2', vdcmName: 'xCoder 03', label: 'SRT :26001', protocol: 'SRT', endpoint: EP.srtListenerOut }),
      memberFixture({ entityId: 'm3', vdcmName: 'xCoder 03', label: 'SRT :26000', protocol: 'SRT', endpoint: EP.srtCallerOut }),
      memberFixture({ entityId: 'm4', vdcmName: 'xCoder 03', label: 'RIST :26000', protocol: 'RIST', endpoint: EP.ristListenerOut }),
      memberFixture({ entityId: 'm5', vdcmName: 'xCoder 03', label: 'SRT :26002', protocol: 'SRT', endpoint: EP.srtTwoLegs }),
      memberFixture({ entityId: 'm6', vdcmName: 'xCoder 03', label: '233.31.1.10:50000 (Data1)', protocol: 'UDP' }),
    ],
    alarms: [
      alarmFixture({ id: 'a1', name: 'SRT connection lost', subject: { entityId: 'e1', vdcmId: 'v-3', vdcmName: 'xCoder 03', kind: 'output_ts', label: 'OUT RIST listener :26000', protocol: 'RIST', endpoint: EP.ristListenerOut } }),
      alarmFixture({ id: 'a2', name: 'No data received', subject: { entityId: 'e2', vdcmId: 'v-3', vdcmName: 'xCoder 03', kind: 'source', label: 'IN SRT caller :25005', protocol: 'SRT', endpoint: EP.srtCallerIn } }),
      alarmFixture({ id: 'a3', name: 'Output bit rate low', subject: { entityId: 'e3', vdcmId: 'v-3', vdcmName: 'xCoder 03', kind: 'output_ts', label: 'OUT SRT :26002', protocol: 'SRT', endpoint: EP.srtTwoLegs } }),
      alarmFixture({ id: 'a4', name: 'CC error', subject: { entityId: 'e4', vdcmId: 'v-3', vdcmName: 'xCoder 03', kind: 'output_ts', label: 'OUT 233.31.1.10:50000', protocol: 'UDP' } }),
    ],
    thumbnails: [
      positionFixture({ id: 'in', label: 'IN SRT caller :25005', protocol: 'SRT', vdcmName: 'xCoder 03', endpoint: EP.srtCallerIn }),
      positionFixture({ id: 'out', side: 'output', kind: 'output_ts', label: 'OUT RIST listener :26000', protocol: 'RIST', vdcmName: 'xCoder 03', endpoint: EP.ristListenerOut }),
      positionFixture({ id: 'udp', side: 'output', kind: 'output_ts', label: 'OUT 233.31.1.10:50000', protocol: 'UDP', vdcmName: 'xCoder 03' }),
    ],
  }),
  endpoints_xcoder_old: () => ({ title: 'xCoder 03, an older server (no endpoints)', path: xcoderPath(false), rel: [] }),
  lab_soccer: () => ({ title: 'Lab: Soccer, shared path', path: labShared('labSharedSoccer'), shared: labShared('labSharedSoccer'), rel: [] }),
  lab_gp: () => ({ title: 'Lab: The Gold Plaza, shared path', path: labShared('labSharedGoldPlaza'), shared: labShared('labSharedGoldPlaza'), rel: [] }),
  lab_gp_own: () => ({ title: 'Lab: The Gold Plaza, own stored path', path: { serviceId: 'lab', version: 1, computedAt: '2026-11-12T09:00:00.000Z', ...(raw as object) } as ServicePath, rel: [] }),
  lab: () => ({ title: 'The Gold Plaza, stored lab graph', path: { serviceId: 'lab', version: 1, computedAt: '2026-11-12T02:00:00Z', liveAt: '2026-11-12T02:00:00Z', ...(labRaw as object) } as unknown as ServicePath, rel: [] }),
  goldplaza: () => ({ title: 'The Gold Plaza', path: fx.goldPlaza(), rel: fx.goldPlazaRelations() }),
  goldplaza_backup: () => ({
    title: 'The Gold Plaza, on backup',
    path: fx.goldPlaza({ ts: { state: 'on_backup', carrying: [1], note: 'Floating: running on backup #1; that is how this mode works.' } }),
    rel: fx.goldPlazaRelations({ active: { nova: true } }),
  }),
  goldplaza_lost: () => ({
    title: 'The Gold Plaza, backup lost (Nova transcode ALARM)',
    path: fx.goldPlaza({ nova: 'ALARM' }),
    rel: fx.goldPlazaRelations(),
  }),
  // 2026-11-13: Source runs two chains into xCoder 01; FIESTA (main) on air, or the TS backup Jackpot on air after "Make active" on it
  jackpot: () => ({ title: 'Jackpot: main on air', path: fx.twoChains(), rel: [] }),
  jackpot_backup: () => ({ title: 'Jackpot: on backup (stored flags still say main)', path: fx.twoChains({ state: 'on_backup', carrying: [1] }), rel: [] }),
  jackpot_backup_both: () => ({ title: 'Jackpot: on backup (stored version: both chains active)', path: fx.twoChains({ state: 'on_backup', carrying: [1] }, 'both'), rel: [] }),
  jackpot_unknown: () => ({ title: 'Jackpot: no state', path: fx.twoChains(null), rel: [] }),
  mux: () => ({ title: 'MUX: output alternate over two inputs', path: fx.muxOutputAlternate(), rel: [] }),
  goldplaza_outbackup: () => ({
    title: 'The Gold Plaza, output on its backup (Soccer)',
    path: fx.goldPlaza({ out: { state: 'on_backup', carrying: [1], note: 'NonRevertive: running on backup #1.' }, outPolicy: { mode: 'NonRevertive', activation: 'Always' } }),
    rel: fx.goldPlazaRelations({ active: { soc: true } }),
  }),
  goldplaza_tsbackup_outmain: () => ({
    title: 'The Gold Plaza, input TS on backup, output on main',
    path: fx.goldPlaza({ ts: { state: 'on_backup', carrying: [1] } }),
    rel: fx.goldPlazaRelations({ active: { nova: true } }),
  }),
  goldplaza_twobackup: () => ({
    title: 'The Gold Plaza, TS group and output group on backup',
    path: fx.goldPlaza({ ts: { state: 'on_backup', carrying: [1] }, out: { state: 'on_backup', carrying: [1] } }),
    rel: fx.goldPlazaRelations({ active: { nova: true, soc: true } }),
  }),
  goldplaza_degraded: () => ({
    title: 'The Gold Plaza, backup degraded (Nova transcode WARNING)',
    path: fx.goldPlaza({ nova: 'WARNING' }),
    rel: fx.goldPlazaRelations(),
  }),
  goldplaza_nofeed: () => ({ title: 'The Gold Plaza, older server (no feed)', path: fx.goldPlaza({ noFeed: true }), rel: fx.goldPlazaRelations() }),
  goldplaza_carrylost: () => ({
    title: 'The Gold Plaza, carrying leg lost',
    path: fx.goldPlaza({ ts: { state: 'carrying_lost', legs: { 0: { health: 'lost', reasons: ['no signal'] } } } }),
    rel: fx.goldPlazaRelations(),
  }),
  samename: () => ({ title: 'Same name', path: fx.sameNameBackup(undefined, { mode: 'Revertive', activation: 'Always', delayMainToBackupS: 2, delayBackupToMainS: 30 }), rel: [] }),
  samename_backup: () => ({
    title: 'Same name, on backup (Revertive)',
    path: fx.sameNameBackup({ state: 'on_backup', carrying: [1], health: 'WARNING' }, { mode: 'Revertive', activation: 'Always', delayMainToBackupS: 2, delayBackupToMainS: 30 }),
    rel: [],
  }),
  many: () => ({ title: 'Mixed, three backups', path: mixedThree(0), rel: [] }),
  many_fallback: () => ({ title: 'Mixed, on the fallback', path: mixedThree(3), rel: [] }),
  nested: () => ({ title: 'Nested alternate', path: nestedAlt(), rel: [] }),
  merge: () => ({ title: 'Hitless merge', path: mergeDual(), rel: [] }),
  merge_lost: () => ({ title: 'Hitless merge, one leg lost', path: mergeDual(1), rel: [] }),
  alternates: () => ({ title: 'Alternates (program switching)', path: fx.alternates({ state: 'switched', carrying: [1], switched: true, legs: { 0: { health: 'ok' } } }), rel: [] }),
  alternates_idle: () => ({ title: 'Alternates, main on air', path: fx.alternates({ state: 'ok', legs: { 1: { health: 'n/a' }, 2: { health: 'n/a' } } }), rel: [] }),
  idle: () => ({ title: 'Idle standby (Auto)', path: fx.megGridcastIdle(), rel: [] }),
  bothlost: () => ({ title: 'Both lost', path: fx.sameNameBackup({ state: 'both_lost', carrying: [], legs: { 0: { health: 'lost' }, 1: { health: 'lost' } } }), rel: [] }),
}
