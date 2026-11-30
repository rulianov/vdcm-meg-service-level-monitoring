import { buildSegments, flagLabel, flagOf, formatDuration, MAIN_BACKUP, stateOf, STATUS_FLAGS, stateShares, scramblingLabel, toSeconds, UP_DOWN } from './states'

const win = { from: 0, to: 600 }
const at = (v: number | null, ...ts: number[]) => ts.map((t) => [t, v] as const)

describe('buildSegments', () => {
  it('merges consecutive steps with one state', () => {
    const segs = buildSegments([...at(0, 0, 60, 120), ...at(1, 180, 240)], 60, { from: 0, to: 300 }, MAIN_BACKUP)
    expect(segs.map((s) => [s.def.label, s.from, s.to])).toEqual([
      ['Main', 0, 180],
      ['Backup', 180, 300],
    ])
  })

  it('shows a hole of more than two steps as "No data", never as a guess', () => {
    const segs = buildSegments([...at(1, 0, 60), ...at(1, 360, 420)], 60, { from: 0, to: 480 }, UP_DOWN)
    expect(segs.map((s) => [s.def.label, s.from, s.to])).toEqual([
      ['Up', 0, 120],
      ['No data', 120, 360],
      ['Up', 360, 480],
    ])
  })

  it('bridges a hole of one step, and does not call the unserved newest seconds a hole', () => {
    const segs = buildSegments([...at(1, 0, 120), ...at(1, 180, 240)], 60, { from: 0, to: 330 }, UP_DOWN)
    expect(segs).toHaveLength(1)
    expect(segs[0]).toMatchObject({ from: 0, to: 300 })
  })

  it('marks the stretch before the first sample and a window without samples', () => {
    expect(buildSegments(at(1, 300, 360), 60, win, UP_DOWN).map((s) => s.def.label)).toEqual(['No data', 'Up', 'No data'])
    expect(buildSegments([], 60, win, UP_DOWN).map((s) => s.def.label)).toEqual(['No data'])
  })

  it('names a value the map does not know', () => {
    const segs = buildSegments(at(7, 0, 60), 60, { from: 0, to: 120 }, UP_DOWN)
    expect(segs[0]?.def).toEqual({ label: 'State 7', tone: 'info' })
  })

  it('gives each state its share of the window', () => {
    const segs = buildSegments([...at(1, 0, 60, 120), ...at(0, 180)], 60, { from: 0, to: 240 }, UP_DOWN)
    const shares = stateShares(segs, { from: 0, to: 240 })
    expect(shares.get('Up')).toBeCloseTo(0.75)
    expect(shares.get('Down')).toBeCloseTo(0.25)
  })
})

describe('formatDuration', () => {
  it('writes the two largest units', () => {
    expect(formatDuration(45)).toBe('45 s')
    expect(formatDuration(185)).toBe('3 min 5 s')
    expect(formatDuration(3 * 3600 + 5 * 60)).toBe('3 h 5 min')
    expect(formatDuration(6 * 86400 + 3 * 3600 + 20)).toBe('6 d 3 h')
    expect(formatDuration(2 * 86400)).toBe('2 d')
    expect(formatDuration(null)).toBe('–')
    expect(formatDuration(-1)).toBe('–')
  })
  it('converts the unit of an uptime to seconds', () => {
    expect(toSeconds(555_250_735, 'ms')).toBeCloseTo(555_250.735)
    expect(formatDuration(toSeconds(555_250_735, 'ms'))).toBe('6 d 10 h')
    expect(toSeconds(5, 'min')).toBe(300)
    expect(toSeconds(5, 's')).toBe(5)
  })
})

describe('status flags', () => {
  const word = (type: string, value: number) => stateOf(flagOf({ type })?.states ?? {}, value)

  it('reads a loss flag as Active at 0 and as the loss at 1, never as Down/Up', () => {
    expect(word('Input_TSLoss', 0)).toEqual({ label: 'Active', tone: 'ok' })
    expect(word('Input_TSLoss', 1)).toEqual({ label: 'TS loss', tone: 'alarm' })
    expect(word('Output_TSLoss', 1).label).toBe('TS loss')
    expect(word('Input_Svc_Loss', 0).label).toBe('Active')
    expect(word('Output_Svc_Loss', 1).label).toBe('Service loss')
  })

  it('reads "present" the other way round: 1 is the good value', () => {
    expect(word('Input_Svc_Present', 1)).toEqual({ label: 'Present', tone: 'ok' })
    expect(word('Input_Svc_Present', 0).label).toBe('Not present')
  })

  it('reads the combined input TS status code like the Grafana summary: 0 OK, 1 backup loss, 2 in backup, 3 TS loss, 4 TS loss in backup', () => {
    expect([0, 1, 2, 3, 4].map((v) => word('Input_TSStatus', v).label)).toEqual(['OK', 'Backup loss', 'In backup', 'TS loss', 'TS loss, in backup'])
    expect(word('Input_TSStatus', 3).tone).toBe('alarm')
  })

  it('names main / backup and clear / scrambled', () => {
    expect([word('Input_InBackup', 0).label, word('Input_InBackup', 1).label]).toEqual(['Main', 'Backup'])
    expect([word('Output_InBackup', 0).label, word('Output_InBackup', 1).label]).toEqual(['Main', 'Backup'])
    expect([word('Input_BULoss', 0).label, word('Input_BULoss', 1).label]).toEqual(['No backup loss', 'Backup loss'])
    expect([word('Output_Svc_Scrambled', 0).label, word('Output_Svc_Scrambled', 1).label]).toEqual(['Clear', 'Scrambled'])
  })

  it('has a name, a meaning and a state for 0 and 1 for every flag the captures carry', () => {
    for (const [type, flag] of Object.entries(STATUS_FLAGS)) {
      expect(flag.name, type).not.toBe('')
      expect(flag.meaning, type).not.toBe('')
      expect(Object.keys(flag.states), type).toEqual(expect.arrayContaining(['0', '1']))
    }
    expect(Object.keys(STATUS_FLAGS).sort()).toEqual([
      'Input_BULoss', 'Input_InBackup', 'Input_Svc_Loss', 'Input_Svc_Present', 'Input_TSLoss', 'Input_TSStatus',
      'Output_InBackup', 'Output_Svc_Loss', 'Output_Svc_Scrambled', 'Output_TSLoss',
    ])
  })

  it('does not claim a meaning for a flag it does not know, and ignores series that are not flags', () => {
    const f = flagOf({ type: 'Input_New_Thing' })
    expect(f?.name).toBe('Input New Thing')
    expect(stateOf(f?.states ?? {}, 1)).toEqual({ label: 'On', tone: 'info' })
    expect(stateOf(f?.states ?? {}, 0).label).toBe('Off')
    expect(flagOf({ pooltype: 'x', type: 'AvgLoad' })).toBeUndefined()
    expect(flagOf({})).toBeUndefined()
    expect(flagOf(undefined)).toBeUndefined()
  })

  it('names a row by the flag and the stream and service it describes', () => {
    expect(flagLabel({ type: 'Input_TSLoss', direction: 'in', TS: ':25000' })).toBe('Input TS loss (TS :25000)')
    expect(flagLabel({ type: 'Input_Svc_Present', direction: 'in', TS: ':25000', service_id: '1' })).toBe('Input service present (TS :25000, service 1)')
    expect(flagLabel({ type: 'Output_Svc_Loss' })).toBe('Output service loss')
    expect(flagLabel({ srt_config: 'x' })).toBeUndefined()
  })
})

describe('scrambling setting and the scrambled flag', () => {
  it('names the algorithm and mode of an output service', () => {
    expect(scramblingLabel({ scramblingAlgorithm: '0', mode: '0', TS: ':26000', service_id: '1' })).toBe('CSA · Scrambling (TS :26000, service 1)')
    expect(scramblingLabel({ scramblingAlgorithm: '3', mode: '1' })).toBe('AES - ATIS · Descrambling')
    expect(scramblingLabel({ scramblingAlgorithm: '42', mode: '0' })).toBe('Algorithm 42 · Scrambling')
    expect(scramblingLabel({ TS: ':1' })).toBeUndefined()
    expect(scramblingLabel({ mode: 'user' })).toBeUndefined()
  })
  it('reads the scrambled flag as Clear when it is 0, not as Down', () => {
    const flag = flagOf({ type: 'Output_Svc_Scrambled' })
    expect(flag?.states['0']).toEqual({ label: 'Clear', tone: 'ok' })
    expect(flag?.states['1']?.label).toBe('Scrambled')
  })
})
