import { FP_A } from '@/test/fakeVdcmApi'
import { formatFingerprint, isUnreachable, normalizeFingerprint } from './vdcm'

describe('isUnreachable', () => {
  const v = (rest: 'up' | 'down' | 'auth_failed' | 'tls_error' | 'unknown', enabled = true) => ({ enabled, reachability: { rest } })
  it('counts enabled vDCMs whose REST interface is known not to answer', () => {
    expect(isUnreachable(v('down'))).toBe(true)
    expect(isUnreachable(v('auth_failed'))).toBe(true)
    expect(isUnreachable(v('tls_error'))).toBe(true)
  })
  it('does not count healthy, not-yet-polled or disabled ones', () => {
    expect(isUnreachable(v('up'))).toBe(false)
    expect(isUnreachable(v('unknown'))).toBe(false)
    expect(isUnreachable(v('down', false))).toBe(false)
  })
})

describe('fingerprints', () => {
  it('formats 64 hex digits as colon-separated pairs and leaves anything else alone', () => {
    expect(formatFingerprint(FP_A)).toBe(FP_A.match(/.{2}/g)?.join(':'))
    expect(formatFingerprint('abc')).toBe('abc')
  })
  it('normalises case, colons and spaces at the edges', () => {
    expect(normalizeFingerprint(' AA:bb:CC ')).toBe('aabbcc')
  })
})
