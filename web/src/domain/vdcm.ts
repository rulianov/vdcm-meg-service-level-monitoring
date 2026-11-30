/** vDCM registry vocabulary (docs/API_SPEC.md §2 `Vdcm`, docs/UI_DESIGN.md §4.5-§4.6). */

export const TLS_MODES = ['verify', 'pinned', 'insecure'] as const
export type TlsMode = (typeof TLS_MODES)[number]

export const TLS_MODE_LABEL: Record<TlsMode, string> = {
  verify: 'Verify against trusted authorities',
  pinned: 'Trust this certificate (pin fingerprint)',
  insecure: 'Skip verification (insecure)',
}

export const HA_ROLES = ['standalone', 'main', 'backup', 'member', 'spare'] as const
export type HaRole = (typeof HA_ROLES)[number]

/** The words of a role inside a group: Main / Backup in a pair, Member / Spare in a pool. */
export const HA_ROLE_LABEL: Record<HaRole, string> = {
  standalone: 'Standalone',
  main: 'Main',
  backup: 'Backup',
  member: 'Member',
  spare: 'Spare',
}

export type HaGroupType = 'pair' | 'pool'

/** How a device stands towards HA: in a group, declared by role only (an implicit pair), or alone. */
export type HaState = 'standalone' | 'member' | 'declared'

/** What kind of device it is (API_SPEC §3.5a): a label chosen by hand; both are polled the same way. */
export const PRODUCTS = ['vdcm', 'meg'] as const
export type Product = (typeof PRODUCTS)[number]

/** The only places where "vDCM" and "MEG" appear in the UI: as the product type. */
export const PRODUCT_LABEL: Record<Product, string> = { vdcm: 'vDCM', meg: 'MEG' }

export const isProduct = (v: string): v is Product => (PRODUCTS as readonly string[]).includes(v)

export const isHaRole = (v: string): v is HaRole => (HA_ROLES as readonly string[]).includes(v)

export const REACHABILITY_STATES = ['up', 'down', 'auth_failed', 'tls_error', 'unknown'] as const
export type ReachabilityState = (typeof REACHABILITY_STATES)[number]

export type ReachabilityIconName = 'check' | 'x' | 'key' | 'shield' | 'help'

export interface ReachabilityMeta {
  /** Word shown in the chip; never colour alone. */
  label: string
  meaning: string
  icon: ReachabilityIconName
  /** Utility class that sets --tone (index.css). */
  tone: string
}

export const REACHABILITY_META: Record<ReachabilityState, ReachabilityMeta> = {
  up: { label: 'up', meaning: 'reachable', icon: 'check', tone: 'tone-ok' },
  down: { label: 'down', meaning: 'not reachable', icon: 'x', tone: 'tone-alarm' },
  auth_failed: { label: 'login failed', meaning: 'reachable, but the login was refused', icon: 'key', tone: 'tone-warning' },
  tls_error: { label: 'TLS error', meaning: 'reachable, but the certificate was not accepted', icon: 'shield', tone: 'tone-warning' },
  unknown: { label: 'unknown', meaning: 'not checked yet', icon: 'help', tone: 'tone-unknown' },
}

/** The three interfaces checked per vDCM (UI_DESIGN §4.5). */
export const REACHABILITY_CHANNELS = [
  { key: 'rest', short: 'REST', name: 'REST API' },
  { key: 'serviceMetrics', short: 'Svc', name: 'Service metrics' },
  { key: 'hostMetrics', short: 'Host', name: 'Host metrics' },
] as const
export type ReachabilityChannel = (typeof REACHABILITY_CHANNELS)[number]['key']

/** Steps of a connection test, in the order the server runs them (internal/registry/tester.go). */
export const TEST_STEP_LABEL: Record<string, string> = {
  certificate: 'Certificate',
  tls: 'TLS handshake',
  state: 'Device state',
  login: 'REST login',
  device: 'Device information',
  service_metrics: 'Service metrics',
  host_metrics: 'Host metrics',
}

/**
 * A vDCM is unreachable when the monitor is enabled for it and its REST interface is known not to
 * answer. "unknown" (not polled yet) does not count: it would raise a badge for every new device.
 */
export function isUnreachable(v: { enabled: boolean; reachability: { rest: ReachabilityState } }): boolean {
  return v.enabled && v.reachability.rest !== 'up' && v.reachability.rest !== 'unknown'
}

/** 64 hex digits as `aa:bb:...` for display; anything else is returned unchanged. */
export function formatFingerprint(value: string): string {
  const hex = normalizeFingerprint(value)
  return /^[0-9a-f]{64}$/.test(hex) ? (hex.match(/.{2}/g) ?? []).join(':') : value
}

/** Lower-case hex without separators, as the server stores it. */
export function normalizeFingerprint(value: string): string {
  return value.trim().toLowerCase().replaceAll(':', '')
}
