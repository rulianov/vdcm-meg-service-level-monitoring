import { describe, expect, it } from 'vitest'
import type { Channel, ChannelIn, TestResult } from './notifications'

// The email channel keys added by docs/DESIGN_EMAIL_CHANNEL_2026-11-18.md are all optional: a channel stored before they
// existed (no new key) must still type-check and read back unchanged. Compile-time checks, plus a JSON round trip.
describe('email channel types (additive)', () => {
  it('accepts a channel stored before the new keys existed', () => {
    const old = {
      id: 'c1', name: 'NOC mail', type: 'email', enabled: true,
      config: { host: 'smtp.example.com', port: 587, security: 'starttls', from: 'm@example.com', to: ['n@example.com'] },
      secretsSet: { password: true }, createdAt: '2026-11-01T00:00:00Z', updatedAt: '2026-11-01T00:00:00Z',
    } satisfies Channel
    expect(JSON.parse(JSON.stringify(old))).toEqual(old)
    expect(old.config).not.toHaveProperty('transport')
  })

  it('carries the Graph keys and the client secret', () => {
    const body = {
      name: 'M365', type: 'email', enabled: true,
      config: {
        transport: 'graph', tenantId: 't', clientId: 'c', cloud: 'usgov', from: 's@example.com', to: ['n@example.com'],
        cc: ['c@example.com'], bcc: ['b@example.com'], replyTo: 'r@example.com', layout: 'wide', subjectStyle: 'thread',
        importance: 'normal', timeZone: 'Europe/Berlin', secretExpiresAt: '2027-05-01',
      },
      secrets: { clientSecret: 'value' },
    } satisfies ChannelIn
    expect(body.secrets.clientSecret).toBe('value')
    const set: Channel['secretsSet'] = { clientSecret: true, password: false }
    expect(set.clientSecret).toBe(true)
  })

  it('reads the test detail and works without it', () => {
    const withDetail: TestResult = {
      channelId: 'c', channelName: 'n', ok: true, durationMs: 12,
      detail: { reply: '250 queued', steps: [{ name: 'connect', ok: true, ms: 3, note: 'tls' }, { name: 'data', ok: true, ms: 4 }], warnings: ['no public address'] },
    }
    const without: TestResult = { channelId: 'c', channelName: 'n', ok: false, error: 'x', durationMs: 1 }
    expect(withDetail.detail?.steps?.[0]?.name).toBe('connect')
    expect(without.detail).toBeUndefined()
  })
})
