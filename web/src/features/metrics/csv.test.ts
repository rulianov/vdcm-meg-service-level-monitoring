import { chartCsv, csvCell, csvFileName } from './csv'
import type { ChartSeries } from './series'

const series: ChartSeries[] = [
  { id: 'a', label: 'xCoder-03 › Input · ← 192.0.2.16', points: [[1_700_000_000, 3], [1_700_000_120, 1]], source: { vdcmId: 'v', vdcmName: 'xCoder-03', entityLabel: 'Input' } },
  { id: 'b', label: '=cmd|"x"', points: [[1_700_000_060, 2]] },
]

describe('csvCell', () => {
  it('quotes what needs it and defuses text a spreadsheet would run as a formula', () => {
    expect(csvCell('plain')).toBe('plain')
    expect(csvCell('a,b')).toBe('"a,b"')
    expect(csvCell('say "hi"')).toBe('"say ""hi"""')
    expect(csvCell('=SUM(A1)')).toBe("'=SUM(A1)")
    expect(csvCell('@x')).toBe("'@x")
    expect(csvCell(-3)).toBe('-3')
    expect(csvCell(null)).toBe('')
    expect(csvCell(Number.NaN)).toBe('')
  })
})

const BOM = String.fromCharCode(0xfeff)

describe('chartCsv', () => {
  const text = chartCsv({
    title: 'Packets lost',
    unit: 'packets per 1 min',
    context: { protocol: 'srt', direction: 'in', connections: 2, devices: 1, device: 'xCoder-03', block: 'Input' },
    series,
    step: 60,
    window: { from: 1_700_000_000, to: 1_700_000_120 },
  })
  const lines = text.slice(1).split('\r\n')

  it('starts with what the chart is: title, the context line, the unit and the window', () => {
    expect(text.startsWith(BOM)).toBe(true)
    expect(lines[0]).toBe('Chart,Packets lost')
    expect(lines[1]).toBe('Context,[SRT] [IN] xCoder-03 › Input · 2 connections')
    expect(lines[2]).toBe('Unit,packets per 1 min')
    expect(lines[3]).toBe('From (UTC),2023-11-14T22:13:20.000Z,To (UTC),2023-11-14T22:15:20.000Z,Step (s),60')
  })

  it('names the columns and their sources, then lists the samples on the chart grid in UTC', () => {
    expect(lines[4]).toBe(`Series,xCoder-03 › Input · ← 192.0.2.16,"'=cmd|""x"""`)
    expect(lines[5]).toBe('Source,xCoder-03 · Input,')
    expect(lines[6]).toBe('')
    expect(lines[7]).toBe(`Time (UTC),xCoder-03 › Input · ← 192.0.2.16,"'=cmd|""x"""`)
    expect(lines.slice(8, 11)).toEqual(['2023-11-14T22:13:00.000Z,3,', '2023-11-14T22:14:00.000Z,,2', '2023-11-14T22:15:00.000Z,1,'])
  })
})

describe('csvFileName', () => {
  it('makes a file name from the title', () => {
    expect(csvFileName('SRT: Packets lost / s')).toBe('srt-packets-lost-s.csv')
    expect(csvFileName('###')).toBe('chart.csv')
  })
})
