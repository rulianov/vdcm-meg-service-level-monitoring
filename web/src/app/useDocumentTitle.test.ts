import { describe, expect, it } from 'vitest'
import { PRODUCT_NAME, PRODUCT_SHORT } from '@/domain/brand'
import { titleScope } from '@/lib/deviceTags/filter'
import { documentTitle } from './useDocumentTitle'

describe('brand and document title', () => {
  it('names the product', () => {
    expect(PRODUCT_NAME).toBe('Service Health Monitor')
    expect(PRODUCT_SHORT).toBe('Service Health')
  })

  it('uses the nav label of the longest matching path', () => {
    expect(documentTitle('/')).toBe('Overview · Service Health Monitor')
    expect(documentTitle('/alarms')).toBe('Alarms · Service Health Monitor')
    expect(documentTitle('/services/abc')).toBe('Services · Service Health Monitor')
    expect(documentTitle('/alarm-audit')).toBe('Alarm audit · Service Health Monitor')
  })

  it('adds the tags between the page and the product', () => {
    expect(documentTitle('/alarms', 'Lab')).toBe('Alarms · Lab · Service Health Monitor')
    expect(documentTitle('/', 'Untagged')).toBe('Overview · Untagged · Service Health Monitor')
    expect(documentTitle('/', titleScope(['Lab', 'Dallas']))).toBe('Overview · Lab, Dallas · Service Health Monitor')
    expect(documentTitle('/', titleScope(['Lab', 'Dallas', 'Austin']))).toBe('Overview · Lab, Dallas +1 · Service Health Monitor')
    expect(documentTitle('/alarms', undefined)).toBe('Alarms · Service Health Monitor')
  })

  it('names the page of a chart "Chart", so that a tab opened from the focus view can be told from the page it came from', () => {
    expect(documentTitle('/chart/service/s1/panel%3Ax')).toBe('Chart · Service Health Monitor')
    expect(documentTitle('/chart/device/a/alarm-timeline', 'Lab')).toBe('Chart · Lab · Service Health Monitor')
  })

  it('knows the Devices pages by their new paths', () => {
    expect(documentTitle('/devices')).toBe('Devices · Service Health Monitor')
    expect(documentTitle('/devices/abc/alarm-audit')).toBe('Devices · Service Health Monitor')
  })

  it('falls back to the product name for an unknown path', () => {
    expect(documentTitle('/nope')).toBe('Service Health Monitor')
  })
})
