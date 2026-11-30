import { ApiError } from '@/api/client'
import { humanType, normalizeBitrates, normalizePids, parsePid, pidFailure, pidSide } from '@/api/pids'
import { mptsStructure, ownerBitrates, ownerStructure } from '@/test/pidFixtures'
import { barScale, bitrateFor, buildProgrammes, defaultOpen, hexPid, isProblem, NO_FILTER, noPerPidRates, onlyOtherRates, otherRows, rowMatches, summaryText } from './model'

describe('which kinds have a PID list', () => {
  it.each([['source', 'input'], ['input_service', 'input'], ['output_ts', 'output'], ['output_service', 'output']] as const)('%s is an %s', (kind, side) => {
    expect(pidSide(kind)).toBe(side)
  })
  it.each(['processing_service', 'profile', 'packager', 'packager_format', 'output_ltts', 'decode_output', 'whatever', undefined])('%s has none', (kind) => {
    expect(pidSide(kind)).toBeUndefined()
  })
})

describe('reading the structure body', () => {
  it('reads the owner example as the server sends it: PMT row first, the PCR on the video stream', () => {
    const s = normalizePids(ownerStructure(), 'e-in')
    expect(s.programmes).toHaveLength(1)
    const p = s.programmes[0]
    expect([p?.sid, p?.name, p?.pmt, p?.pcr]).toEqual([1, 'ULTRA Champions League', 480, 481])
    expect(p?.streams.map((x) => [x.pid, x.roles, x.streamTypeHex, x.typeText, x.languages.map((l) => l.code), x.scrambling])).toEqual([
      [480, ['pmt'], undefined, '', [], 'clear'],
      [201, ['audio'], '0x81', 'Dolby Digital audio (AC-3)', ['eng'], 'clear'],
      [202, ['audio'], '0x81', 'Dolby Digital audio (AC-3)', ['spa'], 'clear'],
      [481, ['pcr', 'video'], '0x02', 'MPEG-2 video', [], 'clear'],
    ])
    expect(s.observedAt).toBe('2026-11-12T11:38:12.000Z')
    expect(s.ts).toEqual({ onId: 1, tsId: 1 })
    expect([s.side, s.protocol, s.vdcmName, s.stale, s.cached]).toEqual(['input', 'UDP', 'xCoder 03', false, false])
  })

  it('reads an MPTS: alarmIds joined to alarms with string PIDs, ECM with caSystemId, EMM, unreferenced', () => {
    const s = normalizePids(mptsStructure())
    expect(s.programmes.map((p) => p.name)).toEqual(['ESPORT', 'Election', 'Jackpot', 'FIESTA', 'NHX HD', 'Halcyon Channel'])
    expect(s.observedAt).toBe('2026-11-12T11:38:12.000Z')
    expect(s.emm).toEqual([{ pid: 109, caSystem: 168 }])
    expect(s.unreferenced).toEqual([{ pid: 117 }, { pid: 4001 }])
    const flagged = s.programmes[1]?.streams.find((x) => x.pid === 491)
    expect(flagged?.alarms.map((a) => [a.id, a.name, a.pids])).toEqual([['a-91', 'PTS Discontinuity', [491]]])
    expect(s.programmes[0]?.streams[1]?.ecm).toEqual([{ pid: 188, caSystem: 143 }])
  })

  it('also reads the spellings of the first design: programmes, inputSID, serviceName, observedAt, language, caSystem_id, flat PMT and PCR', () => {
    const s = normalizePids({
      observedAt: '2026-11-12T11:38:12Z',
      programmes: [{ inputSID: 7, serviceName: 'Old', pmt: 480, pcr: 482, streams: [{ pid: 201, streamType: 129, streamTypeDescr: 'DVB_DolbyDigitalAudio', role: 'audio', language: [{ langCode: 'ENG' }], scrambled: true, ecm: [{ pid: 5, caSystem_id: 143 }] }] }],
      unref_pids: [{ pid: 117 }],
      emm_pids: [{ pid: 109, caSystem_id: 168 }],
      custom_service_pids: [{ pid: 300, outputSid: 3, streamTypeHex: '0x06', typeText: 'private PES' }],
    })
    const p = s.programmes[0]
    expect([p?.sid, p?.name, s.observedAt]).toEqual([7, 'Old', '2026-11-12T11:38:12Z'])
    expect(p?.streams[0]).toMatchObject({ pid: 201, typeText: 'DolbyDigital audio', scrambling: 'scrambled', languages: [{ code: 'eng' }], ecm: [{ pid: 5, caSystem: 143 }] })
    expect(s.unreferenced).toEqual([{ pid: 117 }])
    expect(s.emm).toEqual([{ pid: 109, caSystem: 168 }])
    expect(s.custom).toEqual([{ pid: 300, note: 'SID 3, 0x06 private PES' }])
  })

  it('reads the source of a passed-through PID as its url', () => {
    expect(normalizePids({ emm: [{ pid: 1, source: { sourceId: 's', url: 'udp://1.2.3.4:5000', pid: 109 } }] }).emm).toEqual([{ pid: 1, source: 'udp://1.2.3.4:5000' }])
  })

  it('flags a stream whose PID an alarm names even when the stream carries no alarm reference', () => {
    const s = normalizePids(ownerStructure({ alarms: [{ id: 'a-1', name: 'CC Error', severity: 'major', pids: [201] }] }))
    expect(s.programmes[0]?.streams.find((x) => x.pid === 201)?.alarms.map((a) => a.id)).toEqual(['a-1'])
    expect(s.programmes[0]?.streams.find((x) => x.pid === 202)?.alarms).toEqual([])
  })

  it('takes PIDs as numbers, decimal strings or hex strings, and ignores what it does not know', () => {
    expect([parsePid(481), parsePid('481'), parsePid('0x01E1'), parsePid({ pid: '481' }), parsePid('x'), parsePid(undefined)]).toEqual([481, 481, 481, 481, undefined, undefined])
    const s = normalizePids({ programmes: [{ sid: '1', pmt: '480', streams: [{ pid: '0x00C9', streamType: 6, mystery: true }, { nope: 1 }, 'x'] }], extra: {} })
    expect(s.programmes[0]?.streams.map((x) => x.pid)).toEqual([201])
    expect(s.programmes[0]?.sid).toBe(1)
  })

  it('never invents: an empty or odd body is an empty structure', () => {
    expect(normalizePids(null).programmes).toEqual([])
    expect(normalizePids('x').stale).toBe(false)
    expect(normalizePids({ programmes: 'no' }).programmes).toEqual([])
  })

  it('reads every scrambling state, and a boolean', () => {
    const states = ['clear', 'scrambled', 'descrambled', 'descramble_failed', 'nonsense', true, false].map((v) => normalizePids({ programmes: [{ streams: [{ pid: 1, scrambled: v }] }] }).programmes[0]?.streams[0]?.scrambling)
    expect(states).toEqual(['clear', 'scrambled', 'descrambled', 'descramble_failed', 'unknown', 'scrambled', 'clear'])
  })

  it('writes the device enum as the GUI would, and falls back to the number when there is no text', () => {
    expect([humanType('DVB_DolbyDigitalAudio'), humanType('MPEG2_Video'), humanType('MPEG_PES_PrivateData'), humanType('SCTE35')]).toEqual(['DolbyDigital audio', 'MPEG2 video', 'MPEG PES Private data', 'SCTE35'])
    const t = normalizePids({ programmes: [{ streams: [{ pid: 1, streamType: 0x1b }, { pid: 2, streamType: 0x99, streamTypeDescr: 'InvalidEsType' }] }] }).programmes[0]?.streams
    expect(t?.map((x) => [x.streamTypeHex, x.typeText])).toEqual([['0x1B', 'H.264 video'], ['0x99', '']])
  })
})

describe('reading the bit rate body', () => {
  it('leaves a figure the device did not send absent, and keeps a zero', () => {
    const b = normalizeBitrates({ pids: [{ pid: 1, current: 0, avg: 1 }, { pid: 2 }], total: { current: 12, avg: 11.8, min: 11, max: 12.5 }, stuffing: {} })
    expect(b.pids).toEqual([{ pid: 1, current: 0, avg: 1 }, { pid: 2 }])
    expect(b.total).toEqual({ current: 12, avg: 11.8, min: 11, max: 12.5 })
    expect(b.stuffing).toBeUndefined()
  })

  it('reads named fields, the device array, and strings', () => {
    const b = normalizeBitrates({ pids: [{ pid: 1, current: '1.5', avg: 1, min: 0.5, max: 2 }, { pid: 2, bitrates: [0.1, 0.2, 0.0, 0.3] }, { pid: 'x' }] })
    expect(b.unit).toBe('Mbit/s')
    expect(b.since).toBe('device reset')
    expect(b.pids.map((p) => [p.pid, p.current, p.avg, p.min, p.max])).toEqual([[1, 1.5, 1, 0.5, 2], [2, 0.1, 0.2, 0, 0.3]])
  })
})

describe('an answer with no per-PID rows', () => {
  it('reads the warnings, and knows the device sent only the total', () => {
    const b = normalizeBitrates({ pids: [], total: { current: 20 }, warnings: ['no_pid_rates', 7, ''] })
    expect(b.warnings).toEqual(['no_pid_rates'])
    expect(noPerPidRates(b)).toBe(true)
    expect(noPerPidRates(normalizeBitrates({ pids: [], total: { current: 20 } }))).toBe(true)
    expect(noPerPidRates(normalizeBitrates({ pids: [] }))).toBe(false)
    expect(noPerPidRates(normalizeBitrates({ pids: [{ pid: 1, current: 1 }], total: { current: 20 }, warnings: [] }))).toBe(false)
    expect(noPerPidRates(undefined)).toBe(false)
    expect(normalizeBitrates({}).warnings).toEqual([])
  })

  it('still prefers the matching entry of a PID that comes twice (rows from the top level and from a service)', () => {
    const structure = normalizePids(ownerStructure())
    const rates = normalizeBitrates(ownerBitrates({ pids: [
      { pid: 481, name: 'PCR', esType: '--', current: 0, avg: 0, min: 0, max: 0 },
      { pid: 481, name: 'ES', esType: 'MPEG-2 video', current: 11.223, avg: 10.644, min: 7.912, max: 12.371 },
    ] }))
    const row = buildProgrammes(structure, rates).flatMap((v) => v.rows).find((r) => r.stream.pid === 481)
    expect(row?.bitrate?.current).toBe(11.223)
  })
})

describe('rates of PIDs no programme has', () => {
  const structure = normalizePids(ownerStructure())
  const lab = normalizeBitrates({
    pids: [{ pid: 17, name: 'SDTa', current: 0.0015 }, { pid: 0, name: 'PAT', current: 0.003 }, { pid: 1, name: 'CAT', current: 0.003 }],
    payload: { current: 12.8, avg: 10.4, min: 0.006, max: 16.2 }, stuffing: { current: 7.2 }, warnings: [],
  })

  it('reads the payload of an output TS', () => {
    expect(lab.payload).toEqual({ current: 12.8, avg: 10.4, min: 0.006, max: 16.2 })
    expect(lab.total).toBeUndefined()
    expect(normalizeBitrates({ pids: [], payload: { current: 1 } }).payload).toEqual({ current: 1 })
    expect(noPerPidRates(normalizeBitrates({ pids: [], payload: { current: 1 } }))).toBe(true)
  })

  it('lists them sorted by PID with the device name as the type and the role system, and none for a PID that has a row', () => {
    const rows = otherRows(buildProgrammes(structure, lab), lab)
    expect(rows.map((r) => [r.stream.pid, r.stream.typeText, r.stream.roles, r.bitrate?.current])).toEqual([[0, 'PAT', ['system'], 0.003], [1, 'CAT', ['system'], 0.003], [17, 'SDTa', ['system'], 0.0015]])
    const withRow = normalizeBitrates({ pids: [{ pid: 481, name: 'PCR', esType: '--', current: 0 }, { pid: 481, name: 'ES', esType: 'MPEG-2 video', current: 11 }, { pid: 99, name: 'ES', esType: '--', current: 1 }] })
    expect(otherRows(buildProgrammes(structure, withRow), withRow).map((r) => [r.stream.pid, r.stream.typeText])).toEqual([[99, 'ES']])
    expect(otherRows(buildProgrammes(structure, undefined), undefined)).toEqual([])
  })

  it('knows when no programme PID has a rate although rows came', () => {
    const views = buildProgrammes(structure, lab)
    expect(onlyOtherRates(views, otherRows(views, lab))).toBe(true)
    const mixed = normalizeBitrates({ pids: [{ pid: 0, name: 'PAT', current: 0.003 }, { pid: 481, name: 'ES', current: 11 }] })
    const v2 = buildProgrammes(structure, mixed)
    expect(onlyOtherRates(v2, otherRows(v2, mixed))).toBe(false)
    expect(onlyOtherRates(views, [])).toBe(false)
  })
})

describe('matching bit rates to rows', () => {
  const structure = normalizePids(ownerStructure())
  const rates = normalizeBitrates(ownerBitrates())

  it('puts the video ES on the PCR+video row and keeps the 999 entry out', () => {
    const views = buildProgrammes(structure, rates)
    const rows = views.flatMap((v) => v.rows)
    expect(rows.map((r) => [r.stream.pid, r.bitrate?.current])).toEqual([[480, 0.002], [201, 0.192], [202, 0.192], [481, 11.223]])
  })

  it('has no rate for any row while the rates are not in, and for a PID the answer lacks', () => {
    expect(buildProgrammes(structure, undefined).flatMap((v) => v.rows).every((r) => r.bitrate === undefined)).toBe(true)
    expect(bitrateFor(structure.programmes[0]?.streams[0] as never, [])).toBeUndefined()
  })

  it('does not crash on a PID twice with nothing to tell the entries apart: the larger current', () => {
    const s = structure.programmes[0]?.streams[0]
    expect(bitrateFor(s as never, [{ pid: 201, current: 1, avg: 1, min: 1, max: 1 }, { pid: 201, current: 3, avg: 3, min: 3, max: 3 }])?.current).toBe(3)
  })

  it('scales the bars to the largest peak among the rows given', () => {
    const rows = buildProgrammes(structure, rates).flatMap((v) => v.rows)
    expect(barScale(rows)).toBe(12.371)
    expect(barScale(rows.filter((r) => r.stream.pid === 201))).toBe(0.196)
    expect(barScale([])).toBe(0)
  })
})

describe('the view of an MPTS', () => {
  const views = buildProgrammes(normalizePids(mptsStructure()), undefined)

  it('opens the programme of the service and the one with a problem', () => {
    expect([...defaultOpen(views)]).toEqual([views[1]?.programme.key])
  })

  it('opens all of a single programme, and the first when nothing stands out', () => {
    const one = buildProgrammes(normalizePids(ownerStructure()), undefined)
    expect(defaultOpen(one).size).toBe(1)
    const plain = buildProgrammes(normalizePids({ programmes: [{ sid: 1, streams: [] }, { sid: 2, streams: [] }] }), undefined)
    expect([...defaultOpen(plain)]).toEqual([plain[0]?.programme.key])
  })

  it('matches words in any order against PID, hex, type, language and programme name', () => {
    const row = views[1]?.rows.find((r) => r.stream.pid === 211)
    const p = views[1]?.programme
    if (!row || !p) throw new Error('no row')
    for (const q of ['211', '0x00d3', 'layer eng', 'election audio', '']) expect(rowMatches(row, p, { ...NO_FILTER, query: q })).toBe(true)
    for (const q of ['fra', '999']) expect(rowMatches(row, p, { ...NO_FILTER, query: q })).toBe(false)
  })

  it('counts a problem as an alarm or a failed descrambling; a PID missing at the input is not one (unverified polarity)', () => {
    const rows = views.flatMap((v) => v.rows)
    expect(rows.filter(isProblem).map((r) => r.stream.pid)).toEqual([491])
    const out = buildProgrammes(normalizePids({ programmes: [{ sid: 1, streams: [{ pid: 1, scrambled: 'descramble_failed' }, { pid: 2, missingAtInput: true }, { pid: 3 }] }] }), undefined)
    expect(out.flatMap((v) => v.rows).filter(isProblem).map((r) => r.stream.pid)).toEqual([1])
  })

  it('writes the summary the Selected panel shows', () => {
    expect(summaryText(normalizePids(ownerStructure()))).toBe('1 programme (SID 1), 4 PIDs, none scrambled')
    expect(summaryText(normalizePids(mptsStructure()))).toBe('6 programmes, 19 PIDs, 2 scrambled')
    expect(hexPid(481)).toBe('0x01E1')
  })
})

describe('what a failed read means', () => {
  const err = (status: number, body?: unknown) => new ApiError(status, body as never)
  it.each([
    [404, { error: { code: 'not_supported', message: 'm' } }, 'not_supported'],
    [502, { error: { code: 'not_permitted', message: 'm' } }, 'not_permitted'],
    [502, { error: { code: 'device_conflict', message: 'm' } }, 'device_conflict'],
    [502, { error: { code: 'device_unreachable', message: 'm' } }, 'device_unreachable'],
    [504, { error: { code: 'timeout', message: 'm' } }, 'timeout'],
    [429, { error: { code: 'busy', message: 'm' } }, 'busy'],
    [404, { error: { code: 'disabled', message: 'm' } }, 'disabled'],
    [404, { errors: [{ field: '', code: 'not_supported', message: 'm' }] }, 'not_supported'],
    [504, undefined, 'timeout'],
    [429, undefined, 'busy'],
    [502, undefined, 'device_unreachable'],
    [500, { error: { code: 'strange', message: 'm' } }, 'other'],
  ])('%i %j is %s', (status, body, code) => {
    expect(pidFailure(err(status, body)).code).toBe(code)
  })

  it('takes the server sentence, and falls back to the status text', () => {
    expect(pidFailure(err(502, { error: { code: 'not_permitted', message: 'A REST user account is needed.' } })).message).toBe('A REST user account is needed.')
    expect(pidFailure(err(500)).message).toBe('Request failed with status 500')
    expect(pidFailure(new Error('x')).code).toBe('other')
  })
})
