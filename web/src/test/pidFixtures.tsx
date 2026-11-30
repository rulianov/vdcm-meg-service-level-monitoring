import { QueryClientProvider } from '@tanstack/react-query'
import { render } from '@testing-library/react'
import { Outlet, RouterProvider, createMemoryHistory, createRootRoute, createRoute, createRouter } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { createQueryClient } from '@/api/queryClient'
import { PreferencesProvider } from '@/preferences/PreferencesProvider'

/*
 * Test kit of the PID list (docs/DESIGN_PID_LIST.md): the wire bodies of the two reads for the owner's example and for an MPTS,
 * a fetch stand-in that can hold an answer back (to see the table before the bit rates), and a small router so that a component
 * with a Link and the time window can be mounted alone. The shapes are the ones api/pids.ts assumes of the backend.
 */

export const READ_AT = '2026-11-12T11:38:12.000Z'

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
export const ok = (body: unknown) => json(200, body)
/** A problem document with the reason at `errors[0].code`, as the monitor answers (API_SPEC §1). */
export const failure = (status: number, code: string, message: string) => json(status, { title: String(status), status, detail: message, errors: [{ field: '', code, message }] })

const hex = (pid: number) => `0x${pid.toString(16).toUpperCase().padStart(4, '0')}`

/** A stream row as the server sends it: lists are never null, unknown scalars are explicit null (docs/DESIGN_PID_LIST.md section 4.3). */
export function streamRow(pid: number, role: string[], extra: Record<string, unknown> = {}) {
  return {
    pid, hex: hex(pid), role, streamType: null, languages: [], componentTag: null, scrambled: 'clear', ecm: [], sourcePid: null,
    missingAtInput: null, pidProperty: null, alarmIds: [], ...extra,
  }
}

/** An elementary stream: roles, device stream type and text, languages as `{code, audioType, audioTypeText}`. */
export function esRow(pid: number, role: string[], type: number, typeText: string, deviceType: string, extra: Record<string, unknown> = {}) {
  return streamRow(pid, role, { streamType: type, streamTypeHex: `0x${type.toString(16).toUpperCase().padStart(2, '0')}`, typeText, deviceType, ...extra })
}

export const lang = (code: string) => ({ code, audioType: 0, audioTypeText: 'undefined' })

/** A programme as the server sends it: the PMT row first, the streams in device order, a PCR-only row when no stream carries the PCR PID. */
export function programmeRow(sid: number, name: string, pmt: number, pcr: number, streams: ReturnType<typeof streamRow>[], extra: Record<string, unknown> = {}) {
  return {
    sid, name, ofThisService: false, pmt: { pid: pmt, hex: hex(pmt), pidProperty: null }, pcr: { pid: pcr, hex: hex(pcr), pidProperty: null },
    streams: [streamRow(pmt, ['pmt']), ...streams, ...(streams.some((x) => x.pid === pcr) ? [] : [streamRow(pcr, ['pcr'])])],
    ecm: [], ...extra,
  }
}

const AC3 = 'Dolby Digital audio (AC-3)'

/** The owner's example: programme "ULTRA Champions League" with PMT 480, PCR 481, ES 201 eng and 202 spa Dolby Digital, ES 481 MPEG-2 video. */
export function ownerStructure(patch: Record<string, unknown> = {}) {
  return {
    entityId: 'e-in', kind: 'source', side: 'input', label: 'IN RTP 233.31.1.11:50000', protocol: 'UDP', vdcmId: 'v-3', vdcmName: 'xCoder 03',
    ts: { onId: 1, tsId: 1 },
    readAt: READ_AT, cached: false, stale: false,
    programs: [
      programmeRow(1, 'ULTRA Champions League', 480, 481, [
        esRow(201, ['audio'], 0x81, AC3, 'DVB_DolbyDigitalAudio', { languages: [lang('eng')] }),
        esRow(202, ['audio'], 0x81, AC3, 'DVB_DolbyDigitalAudio', { languages: [lang('spa')] }),
        esRow(481, ['pcr', 'video'], 0x02, 'MPEG-2 video', 'MPEG2_Video'),
      ]),
    ],
    unreferenced: [], emm: [], custom: [], alarms: [], warnings: [],
    ...patch,
  }
}

/** PID 481 appears twice, as the device does: the PCR and the video ES. 999 is not in the structure. */
export function ownerBitrates(patch: Record<string, unknown> = {}) {
  return {
    entityId: 'e-in', kind: 'source', vdcmId: 'v-3', vdcmName: 'xCoder 03',
    observedAt: READ_AT, cached: false, stale: false, unit: 'Mbit/s', since: 'device reset',
    pids: [
      { pid: 480, name: 'PMT', esType: '--', current: 0.002, avg: 0.002, min: 0.002, max: 0.003 },
      { pid: 201, name: 'ES', esType: 'AC3 audio', current: 0.192, avg: 0.192, min: 0.188, max: 0.196 },
      { pid: 202, name: 'ES', esType: 'AC3 audio', current: 0.192, avg: 0.192, min: 0.188, max: 0.196 },
      { pid: 481, name: 'PCR', esType: '--', current: 0, avg: 0, min: 0, max: 0 },
      { pid: 481, name: 'ES', esType: 'MPEG-2 video', current: 11.223, avg: 10.644, min: 7.912, max: 12.371 },
      { pid: 999, name: 'ES', esType: 'User Private', current: 1, avg: 1, min: 1, max: 1 },
    ],
    warnings: [],
    ...patch,
  }
}

/** An MPTS of six programmes: ESPORT with two scrambled streams, Election (the service's) with a PTS discontinuity on PID 491, four more. */
export function mptsStructure() {
  return ownerStructure({
    label: 'IN RTP 233.36.1.1:50000', vdcmName: 'MUX 01',
    programs: [
      programmeRow(1, 'ESPORT', 480, 481, [
        esRow(201, ['audio'], 0x0f, 'AAC audio (ADTS)', 'MPEG_AAC_Audio', { scrambled: 'scrambled', languages: [lang('eng')], ecm: [{ pid: 188, caSystemId: 143 }] }),
        esRow(481, ['pcr', 'video'], 0x1b, 'H.264 video', 'MPEG_H264_Video', { scrambled: 'scrambled', ecm: [{ pid: 178, caSystemId: 143 }] }),
      ]),
      programmeRow(2, 'Election', 490, 491, [
        esRow(211, ['audio'], 0x04, 'MPEG-2 Layer 2 audio', 'MPEG2_Layer2Audio', { languages: [lang('eng')] }),
        esRow(491, ['pcr', 'video'], 0x02, 'MPEG-2 video', 'MPEG2_Video', { alarmIds: ['a-91'] }),
        esRow(492, ['data'], 0x86, 'SCTE-35', 'SCTE35'),
      ], { ofThisService: true }),
      programmeRow(3, 'Jackpot', 500, 501, [esRow(301, ['audio'], 0x04, 'MPEG-2 Layer 2 audio', 'MPEG2_Layer2Audio', { languages: [lang('fra')] })]),
      programmeRow(4, 'FIESTA', 510, 511, [esRow(401, ['video'], 0x02, 'MPEG-2 video', 'MPEG2_Video')]),
      programmeRow(5, 'NHX HD', 520, 521, [esRow(501, ['video'], 0x1b, 'H.264 video', 'MPEG_H264_Video')]),
      programmeRow(6, 'Halcyon Channel', 530, 531, [esRow(601, ['video'], 0x1b, 'H.264 video', 'MPEG_H264_Video')]),
    ],
    unreferenced: [{ pid: 117, hex: '0x0075', role: ['unreferenced'], alarmIds: [] }, { pid: 4001, hex: '0x0FA1', role: ['unreferenced'], alarmIds: [] }],
    emm: [{ pid: 109, hex: '0x006D', role: ['emm'], caSystemId: 168, caSystemHex: '0x00A8', alarmIds: [] }],
    alarms: [
      { id: 'a-91', entityId: 'e-in', name: 'PTS Discontinuity', severity: 'minor', state: 'open', since: '2026-11-12T11:21:00Z', pids: ['491'] },
      { id: 'a-92', entityId: 'e-in', name: 'PMT Error', severity: 'major', state: 'open', since: '2026-11-12T11:30:00Z', pids: [] },
    ],
  })
}

export type Answer = Response | Promise<Response>
export interface PidRoutes {
  structure?: (url: URL) => Answer
  bitrates?: (url: URL) => Answer
  settings?: (url: URL) => Answer
}

/** A fetch that answers the PID routes (404 for anything else) and remembers what was asked: `calls` holds `path?query`. */
export function pidFetch(routes: PidRoutes) {
  const calls: string[] = []
  const fn = vi.fn((input: RequestInfo | URL): Promise<Response> => {
    const url = new URL(typeof input === 'string' ? input : input instanceof URL ? input.href : input.url, 'http://monitor.test')
    const path = url.pathname.replace(/^\/api\/v1/, '')
    calls.push(`${path}${url.search}`)
    const handler = path === '/settings/pids' ? routes.settings : path.endsWith('/pids/bitrates') ? routes.bitrates : /\/entities\/[^/]+\/pids$/.test(path) ? routes.structure : undefined
    return Promise.resolve(handler ? handler(url) : failure(404, 'not_found', 'not found'))
  })
  return {
    fn,
    calls,
    count: (suffix: string) => calls.filter((c) => c.includes(suffix)).length,
  }
}

export function deferred<T>() {
  let resolve!: (v: T) => void
  const promise = new Promise<T>((r) => { resolve = r })
  return { promise, resolve }
}

/** Mounts `ui` in a memory router (routes `/` and `/alarms`) with the query client and preferences. `path` may carry a time window. */
export async function mountPids(ui: ReactNode, fetchStub: { fn: typeof fetch }, path = '/') {
  vi.stubGlobal('fetch', fetchStub.fn)
  const queryClient = createQueryClient(() => undefined)
  const root = createRootRoute({
    component: () => (
      <PreferencesProvider scope="pid-test" applyToDocument={false}>
        <Outlet />
      </PreferencesProvider>
    ),
  })
  const index = createRoute({ getParentRoute: () => root, path: '/', component: () => <>{ui}</> })
  const alarms = createRoute({ getParentRoute: () => root, path: '/alarms', component: () => <p>Alarms page</p> })
  const router = createRouter({ routeTree: root.addChildren([index, alarms]), history: createMemoryHistory({ initialEntries: [path] }) })
  await router.load() // the first match is resolved before the first paint
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
  return { router, queryClient }
}
