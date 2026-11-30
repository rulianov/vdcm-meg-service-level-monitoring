import { validateServiceDetailSearch } from '@/features/services/search'
import { validateDetailSearch } from '@/features/vdcms/search'
import { ALARM_TIMELINE_ID, HEALTH_BAND_ID, etrFocusId, isFocusKind, metricFocusId, overviewFocusId, panelFocusId, parseChartId, validFocusId } from './ids'
import { validateFocusSearch } from './search'

describe('chart ids', () => {
  it('names each kind of chart, and reads the name back', () => {
    expect(parseChartId(ALARM_TIMELINE_ID)).toEqual({ kind: 'alarm-timeline' })
    expect(parseChartId(HEALTH_BAND_ID)).toEqual({ kind: 'health-band' })
    expect(parseChartId(etrFocusId('p2'))).toEqual({ kind: 'etr', group: 'p2' })
    expect(parseChartId(overviewFocusId('ts-bitrate'))).toEqual({ kind: 'overview', family: 'ts-bitrate' })
    expect(parseChartId(panelFocusId('srt-in-rtt'))).toEqual({ kind: 'panel', panelId: 'srt-in-rtt' })
    expect(parseChartId(metricFocusId('host.mem_available'))).toEqual({ kind: 'metric', key: 'host.mem_available' })
  })

  it('keeps a colon inside the name (the first one separates the kind)', () => {
    expect(parseChartId('panel:a:b')).toEqual({ kind: 'panel', panelId: 'a:b' })
  })

  it.each(['', 'panel', 'panel:', 'etr:p4', 'etr:', 'nothing:x', 'alarm-timeline:x', ':x'])('does not take %j for a chart', (id) => {
    expect(parseChartId(id)).toBeUndefined()
  })

  it('knows the two kinds of subject', () => {
    expect(isFocusKind('service')).toBe(true)
    expect(isFocusKind('device')).toBe(true)
    for (const other of ['vdcm', 'services', '', undefined]) expect(isFocusKind(other)).toBe(false)
  })

  it('takes only short text for a focus value', () => {
    expect(validFocusId(' panel:x ')).toBe('panel:x')
    for (const bad of ['', '  ', undefined, null, 5, ['a'], 'x'.repeat(201)]) expect(validFocusId(bad)).toBeUndefined()
    expect(validFocusId('x'.repeat(200))).toHaveLength(200)
  })
})

describe('the search of the page of a chart', () => {
  it('keeps the tab, the alarm marker and the alarm, and drops the rest', () => {
    expect(validateFocusSearch({ tab: 'health', at: '2026-11-17T08:00:00Z', alarm: 'a1', q: 'x', focus: 'y' })).toEqual({ tab: 'health', at: '2026-11-17T08:00:00Z', alarm: 'a1' })
  })

  it('drops what is not usable', () => {
    expect(validateFocusSearch({ tab: '', at: 'yesterday', alarm: 5 })).toEqual({})
    expect(validateFocusSearch({ tab: 'x'.repeat(201) })).toEqual({})
  })
})

describe('the focus parameter on the pages that have charts', () => {
  it('is kept on the Metrics and History tabs of a service, with the rest of its search, and nowhere else', () => {
    expect(validateServiceDetailSearch({ tab: 'metrics', focus: 'panel:x', q: 'rtt' })).toEqual({ tab: 'metrics', q: 'rtt', focus: 'panel:x' })
    expect(validateServiceDetailSearch({ tab: 'history', focus: 'health-band' })).toEqual({ tab: 'history', focus: 'health-band' })
    expect(validateServiceDetailSearch({ tab: 'history' })).toEqual({ tab: 'history' })
    expect(validateServiceDetailSearch({ tab: 'alarms', focus: 'panel:x' })).toEqual({ tab: 'alarms' })
    expect(validateServiceDetailSearch({ focus: 'panel:x' })).toEqual({})
    expect(validateServiceDetailSearch({ tab: 'metrics', focus: '' })).toEqual({ tab: 'metrics' })
  })

  it('is kept on the Overview, Health and Metrics tabs of a device, and dropped on the others', () => {
    expect(validateDetailSearch({ focus: 'panel:host-cpu-load' })).toEqual({ focus: 'panel:host-cpu-load' })
    expect(validateDetailSearch({ tab: 'overview', focus: 'panel:host-cpu-load' })).toEqual({ focus: 'panel:host-cpu-load' })
    expect(validateDetailSearch({ tab: 'health', focus: 'metric:host.load1' })).toEqual({ tab: 'health', focus: 'metric:host.load1' })
    expect(validateDetailSearch({ tab: 'metrics', focus: 'etr:p1', sec: 'host-cpu' })).toEqual({ tab: 'metrics', sec: 'host-cpu', focus: 'etr:p1' })
    expect(validateDetailSearch({ tab: 'processes', focus: 'panel:x' })).toEqual({ tab: 'processes' })
    expect(validateDetailSearch({})).toEqual({})
    expect(validateDetailSearch({ tab: 'health' })).toEqual({ tab: 'health' })
  })
})
