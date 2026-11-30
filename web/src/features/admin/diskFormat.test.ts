import { describe, expect, it } from 'vitest'
import { formatEta, formatFree, formatRate, gaugeMarks, levelAtPercent, volumesLabel } from './diskFormat'

const GIB = 1024 ** 3
const T = { warnPercentFree: 20, warnFreeGiB: 10, criticalPercentFree: 10, criticalFreeGiB: 5 }

describe('disk formatting', () => {
  it('puts the marks where the larger of the percentage and the bytes is reached', () => {
    // 87 GiB: 20 % is 17.4 GiB, more than 10 GiB -> the percentage decides: the mark is at 80 % used.
    expect(gaugeMarks({ totalBytes: 87 * GIB }, T)).toEqual({ warnAt: 80, criticalAt: 90 })
    // 40 GiB: 10 GiB is 25 %, more than 20 % -> the bytes decide: 75 % used; 5 GiB is 12.5 % -> 87.5 % used.
    expect(gaugeMarks({ totalBytes: 40 * GIB }, T)).toEqual({ warnAt: 75, criticalAt: 87.5 })
    // A tiny disk cannot put a mark past the end.
    expect(gaugeMarks({ totalBytes: 4 * GIB }, T)).toEqual({ warnAt: 0, criticalAt: 0 })
    expect(levelAtPercent({ totalBytes: 0 }, 20, 10)).toBe(20)
  })

  it('writes free space without hiding the decimal that matters near the threshold', () => {
    expect(formatFree(21.8)).toBe('22 %')
    expect(formatFree(9.6)).toBe('9.6 %')
    expect(formatFree(0)).toBe('0.0 %')
  })

  it('writes an estimate in plain words and never pretends to know when there is none', () => {
    expect(formatEta(null)).toBe('no estimate')
    expect(formatEta(undefined)).toBe('no estimate')
    expect(formatEta(NaN)).toBe('no estimate')
    expect(formatEta(0.01)).toBe('less than an hour')
    expect(formatEta(0.25)).toBe('about 6 hours')
    expect(formatEta(1 / 24 + 0.001)).toBe('about 1 hour')
    expect(formatEta(1)).toBe('about 1 day')
    expect(formatEta(38.4)).toBe('about 38 days')
    expect(formatEta(95)).toBe('about 3 months')
    expect(formatEta(900)).toBe('more than a year')
  })

  it('writes a rate per day', () => {
    expect(formatRate(1.5 * GIB)).toBe('1.5 GiB a day')
    expect(formatRate(-2048)).toBe('2.0 KiB a day')
    expect(formatRate(0)).toBe('0 B a day')
  })

  it('names the volumes of a disk', () => {
    expect(volumesLabel(['postgres'])).toBe('PostgreSQL')
    expect(volumesLabel(['postgres', 'victoriametrics'])).toBe('shared by PostgreSQL and VictoriaMetrics')
  })
})
