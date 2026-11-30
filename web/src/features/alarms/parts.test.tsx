import { alarmDetailRows, alarmEventMeta, alarmName, alarmPids, eventMessageNumber } from './parts'

describe('alarmName', () => {
  it.each([
    ['ts_loss', 'TS loss'],
    ['service_loss', 'Service loss'],
    ['alarm_settings_drift', 'Alarm settings drift'],
    ['vdcm_unreachable', 'Device unreachable'],
    ['metrics_stale', 'Metrics stale'],
  ])('turns the identifier %s into prose', (name, expected) => {
    expect(alarmName(name)).toBe(expected)
  })

  it('leaves device alarm names alone', () => {
    expect(alarmName('PID Error')).toBe('PID Error')
    expect(alarmName('SRT connection loss')).toBe('SRT connection loss')
  })
})

describe('alarmPids', () => {
  it('takes the list the server sends, even when it is empty', () => {
    expect(alarmPids({ pids: ['481', '482'], detail: null })).toEqual(['481', '482'])
    expect(alarmPids({ pids: [], detail: { measureDetail: { PID: ['9'] } } })).toEqual([])
  })

  it('falls back to the measure detail, then to the subject text, for servers that send no list', () => {
    expect(alarmPids({ detail: { measureDetail: { PID: ['4001', '481', '481'] } } })).toEqual(['481', '4001'])
    expect(alarmPids({ detail: { measureDetail: { pid: '77' } } })).toEqual(['77'])
    expect(alarmPids({ detail: null, subjectText: 'Board 2, UserTag novax, Service 153, PID 503' })).toEqual(['503'])
    expect(alarmPids({ detail: { measureDetail: { PID: ['abc', '<b>'] } }, subjectText: 'Board 1' })).toEqual([])
    expect(alarmPids({ detail: 'x' })).toEqual([])
  })
})

describe('alarmDetailRows', () => {
  it('lists the PID first, then the other measure details, then the identity', () => {
    const rows = alarmDetailRows({
      detail: { measureDetail: { channel_id: ['AP-Bot'], 'Source IP': ['10.9.9.9'], PID: ['481'], Cause: ['no data'], TS: ['0.0.0.0:25004'] }, measureValue: 12.5, measureUnit: 'ms' },
      identityText: 'type 933, board 1',
      identityKey: 'XGRESS|933|1|0|1|65535|65535',
    })
    expect(rows).toEqual([
      { label: 'PID', value: '481' },
      { label: 'TS', value: '0.0.0.0:25004' },
      { label: 'Source IP', value: '10.9.9.9' },
      { label: 'Channel id', value: 'AP-Bot' },
      { label: 'Cause', value: 'no data' },
      { label: 'Measured', value: '12.5 ms' },
      { label: 'Device identity', value: 'type 933, board 1' },
    ])
  })

  it('has nothing to list for an alarm without details', () => {
    expect(alarmDetailRows({ detail: {} })).toEqual([])
    expect(alarmDetailRows({ detail: null, identityKey: 'status|x' })).toEqual([{ label: 'Device identity', value: 'status|x' }])
  })
})

describe('alarmEventMeta', () => {
  it('says raised or cleared for the two ends of an alarm, whatever the soak did', () => {
    expect(alarmEventMeta({ at: '', kind: 'raised', source: '', payload: {} }).label).toBe('raised')
    expect(alarmEventMeta({ at: '', kind: 'soaking', source: '', payload: {} }).label).toBe('raised')
    expect(alarmEventMeta({ at: '', kind: 'cleared', source: '', payload: { inferred: true } })).toMatchObject({ label: 'cleared', note: 'inferred from the open set' })
    expect(alarmEventMeta({ at: '', kind: 'blip', source: '', payload: {} }).label).toBe('cleared')
    expect(alarmEventMeta({ at: '', kind: 'flap_start', source: '', payload: { transitions: 5 } })).toMatchObject({ label: 'flapping', note: 'started, 5 changes' })
  })

  it('keeps unknown kinds readable and reads the message number', () => {
    expect(alarmEventMeta({ at: '', kind: 'some_new_kind', source: '', payload: null }).label).toBe('some new kind')
    expect(eventMessageNumber({ at: '', kind: 'raised', source: '', payload: { messageNumber: 120 } })).toBe(120)
    expect(eventMessageNumber({ at: '', kind: 'raised', source: '', payload: { messageNumber: 'x' } })).toBeUndefined()
    expect(eventMessageNumber({ at: '', kind: 'raised', source: '', payload: null })).toBeUndefined()
  })
})
