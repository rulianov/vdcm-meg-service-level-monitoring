import type { VdcmCreateRequest, VdcmUpdateRequest, Vdcm } from '@/api/vdcms'
import type { Problem } from '@/api/client'
import { TAG_LIMITS } from '@/api/deviceTags'
import { normalizeFingerprint, type Product, type TlsMode } from '@/domain/vdcm'

/** Everything the Add/Edit form edits, as the strings the inputs hold. */
export interface VdcmFormValues {
  name: string
  mgmtHost: string
  restPort: string
  metricsServicePort: string
  metricsHostPort: string
  tlsMode: TlsMode
  fingerprint: string
  readUsername: string
  /** Typed by the user only; never filled from the API (secrets are write-only). */
  readPassword: string
  privUsername: string
  privPassword: string
  tags: string
  /** vDCM or MEG. */
  product: Product
  enabled: boolean
}

export type FieldKey = keyof VdcmFormValues
export type FieldErrors = Partial<Record<FieldKey, string>>

export const DEFAULT_PORTS = { restPort: '8443', metricsServicePort: '9123', metricsHostPort: '9103' } as const

export function emptyValues(): VdcmFormValues {
  return {
    name: '',
    mgmtHost: '',
    ...DEFAULT_PORTS,
    tlsMode: 'pinned',
    fingerprint: '',
    readUsername: '',
    readPassword: '',
    privUsername: '',
    privPassword: '',
    tags: '',
    product: 'vdcm',
    enabled: true,
  }
}

/** Values for editing: every field from the stored definition except the passwords. */
export function valuesFromVdcm(v: Vdcm): VdcmFormValues {
  return {
    name: v.name,
    mgmtHost: v.mgmtHost,
    restPort: String(v.restPort),
    metricsServicePort: String(v.metricsServicePort),
    metricsHostPort: String(v.metricsHostPort),
    tlsMode: v.tls.mode,
    fingerprint: v.tls.fingerprint ?? '',
    readUsername: v.credentials.read.username,
    readPassword: '',
    privUsername: v.credentials.privileged?.username ?? '',
    privPassword: '',
    tags: v.tags.join(', '),
    product: v.product,
    enabled: v.enabled,
  }
}

/** The tags in the Tags input: split at commas, trimmed, repeats in any case dropped (the first spelling stays), as the server does. */
export function parseTags(text: string): string[] {
  const seen = new Set<string>()
  const out: string[] = []
  for (const part of text.split(',')) {
    const tag = part.trim()
    const key = tag.toLowerCase()
    if (tag !== '' && !seen.has(key)) {
      seen.add(key)
      out.push(tag)
    }
  }
  return out
}

const PORT_FIELDS = ['restPort', 'metricsServicePort', 'metricsHostPort'] as const
export const ADVANCED_FIELDS: readonly FieldKey[] = ['metricsServicePort', 'metricsHostPort']

function parsePort(text: string): number | undefined {
  const t = text.trim()
  if (!/^\d{1,5}$/.test(t)) return undefined
  const n = Number(t)
  return n >= 1 && n <= 65535 ? n : undefined
}

/** How hosts are compared (the server's HostKey): trimmed, without regard to case, a final dot ignored. */
const hostKey = (host: string) => host.trim().toLowerCase().replace(/\.$/, '')

/**
 * What the edit changes about where the stored credentials are sent: the address, a port, the TLS mode or the
 * pinned certificate. The server refuses such a change unless the request carries fresh credentials, because the
 * stored password must never follow a device to a different endpoint (docs/AUDIT_2026-11-13.md S-1). Values are
 * compared as the server does (normalised, host without regard to case), so typing the stored value again is no
 * change. Empty when nothing is retargeted.
 */
export function retargetedFields(initial: Vdcm, values: VdcmFormValues): string[] {
  const out: string[] = []
  if (hostKey(values.mgmtHost) !== hostKey(initial.mgmtHost)) out.push('address')
  const rest = parsePort(values.restPort)
  if (rest !== undefined && rest !== initial.restPort) out.push('REST port')
  const svc = parsePort(values.metricsServicePort)
  if (svc !== undefined && svc !== initial.metricsServicePort) out.push('service metrics port')
  const hostPort = parsePort(values.metricsHostPort)
  if (hostPort !== undefined && hostPort !== initial.metricsHostPort) out.push('host metrics port')
  if (values.tlsMode !== initial.tls.mode) out.push('TLS mode')
  // Clearing the pinned fingerprint means pinning the certificate the device presents next: another certificate.
  if (values.tlsMode === 'pinned' && normalizeFingerprint(values.fingerprint) !== normalizeFingerprint(initial.tls.fingerprint ?? '')) {
    out.push('certificate fingerprint')
  }
  return out
}

/** The sentence that explains why the passwords are asked for again. */
export function retargetExplanation(changed: readonly string[], hadPrivileged: boolean): string {
  const list = changed.length > 1 ? `${changed.slice(0, -1).join(', ')} and ${changed[changed.length - 1] ?? ''}` : (changed[0] ?? '')
  return (
    `You changed the ${list}. The stored password is never sent to a different endpoint, so enter the password again` +
    (hadPrivileged ? ' for the read credential and for the privileged credential (or remove the privileged one)' : '') +
    '. The new password replaces the stored one.'
  )
}

interface ValidateContext {
  /** The stored device when editing. */
  initial?: Vdcm
  /** The edit form marked the privileged credential for removal. */
  removePrivileged?: boolean
}

/** Cheap checks that save a round trip. The server validates again and is the authority. */
export function validate(values: VdcmFormValues, { initial, removePrivileged = false }: ValidateContext = {}): FieldErrors {
  const errors: FieldErrors = {}
  if (values.name.trim().length > 100) errors.name = 'At most 100 characters.'
  if (values.mgmtHost.trim() === '') errors.mgmtHost = 'Enter the IP address or host name of the device.'
  for (const key of PORT_FIELDS) {
    if (parsePort(values[key]) === undefined) errors[key] = 'Enter a port between 1 and 65535.'
  }
  const fp = normalizeFingerprint(values.fingerprint)
  if (values.tlsMode === 'pinned' && fp !== '' && !/^[0-9a-f]{64}$/.test(fp)) {
    errors.fingerprint = 'Enter the 64 hex digits of the SHA-256 fingerprint (colons allowed).'
  }
  const tags = parseTags(values.tags)
  const tooLong = tags.find((t) => t.length > TAG_LIMITS.length)
  if (tooLong !== undefined) errors.tags = `Each tag is at most ${TAG_LIMITS.length} characters (“${tooLong.slice(0, 20)}…” is ${tooLong.length}).`
  else if (tags.length > TAG_LIMITS.perDevice) errors.tags = `At most ${TAG_LIMITS.perDevice} tags per device (there are ${tags.length}).`
  if (values.readUsername.trim() === '') errors.readUsername = 'Enter the user name.'
  if (initial === undefined && values.readPassword === '') errors.readPassword = 'Enter the password.'

  const hadPrivileged = initial?.credentials.privileged !== undefined && !removePrivileged
  if (!hadPrivileged && (values.privUsername.trim() !== '' || values.privPassword !== '')) {
    if (values.privUsername.trim() === '') errors.privUsername = 'Enter the user name, or clear the password.'
    if (values.privPassword === '') errors.privPassword = 'Enter the password, or clear the user name.'
  }
  if (hadPrivileged && values.privUsername.trim() === '') errors.privUsername = 'Enter the user name, or remove the credential.'
  // Retargeting the device: the stored passwords are not reused, they have to be typed again.
  if (initial !== undefined && retargetedFields(initial, values).length > 0) {
    if (values.readPassword === '') errors.readPassword = 'Enter the password again: the stored one is not sent to a changed endpoint.'
    if (hadPrivileged && values.privPassword === '') {
      errors.privPassword = 'Enter the privileged password again, or remove the privileged credential.'
    }
  }
  return errors
}

/** Body for POST /vdcms and POST /vdcms/test. `pin` is a fingerprint the user has verified (trust on first use). */
export function buildDefinition(values: VdcmFormValues, pin?: string): VdcmCreateRequest {
  const fingerprint = values.tlsMode === 'pinned' ? normalizeFingerprint(values.fingerprint) || pin : undefined
  const privileged =
    values.privUsername.trim() !== '' || values.privPassword !== ''
      ? { username: values.privUsername.trim(), password: values.privPassword }
      : undefined
  const name = values.name.trim()
  return {
    ...(name !== '' && { name }),
    mgmtHost: values.mgmtHost.trim(),
    restPort: parsePort(values.restPort),
    metricsServicePort: parsePort(values.metricsServicePort),
    metricsHostPort: parsePort(values.metricsHostPort),
    tls: { mode: values.tlsMode, ...(fingerprint !== undefined && fingerprint !== '' && { fingerprint }) },
    credentials: {
      read: { username: values.readUsername.trim(), password: values.readPassword },
      ...(privileged && { privileged }),
    },
    tags: parseTags(values.tags),
    product: values.product,
    enabled: values.enabled,
  }
}

interface PatchContext {
  removePrivileged: boolean
  pin?: string
}

/** Body for PATCH /vdcms/{id}: only what differs from the stored definition. A password only when typed. */
export function buildPatch(initial: Vdcm, values: VdcmFormValues, { removePrivileged, pin }: PatchContext): VdcmUpdateRequest {
  const patch: VdcmUpdateRequest = {}
  const name = values.name.trim()
  if (name !== initial.name) patch.name = name
  const host = values.mgmtHost.trim()
  if (host !== initial.mgmtHost) patch.mgmtHost = host
  const rest = parsePort(values.restPort)
  if (rest !== undefined && rest !== initial.restPort) patch.restPort = rest
  const svc = parsePort(values.metricsServicePort)
  if (svc !== undefined && svc !== initial.metricsServicePort) patch.metricsServicePort = svc
  const hostPort = parsePort(values.metricsHostPort)
  if (hostPort !== undefined && hostPort !== initial.metricsHostPort) patch.metricsHostPort = hostPort

  const tls: NonNullable<VdcmUpdateRequest['tls']> = {}
  if (values.tlsMode !== initial.tls.mode) tls.mode = values.tlsMode
  if (values.tlsMode === 'pinned') {
    const fp = normalizeFingerprint(values.fingerprint) || pin
    if (fp !== undefined && fp !== '' && fp !== (initial.tls.fingerprint ?? '')) tls.fingerprint = fp
  }
  if (Object.keys(tls).length > 0) patch.tls = tls

  // A retargeted device gets fresh credentials, user name and password together (the server refuses anything less).
  const retargeted = retargetedFields(initial, values).length > 0
  const read: { username?: string; password?: string } = {}
  if (retargeted || values.readUsername.trim() !== initial.credentials.read.username) read.username = values.readUsername.trim()
  if (values.readPassword !== '') read.password = values.readPassword
  const priv: { username?: string; password?: string } = {}
  if (!removePrivileged) {
    if (
      (retargeted && initial.credentials.privileged !== undefined) ||
      values.privUsername.trim() !== (initial.credentials.privileged?.username ?? '')
    ) {
      priv.username = values.privUsername.trim()
    }
    if (values.privPassword !== '') priv.password = values.privPassword
  }
  const credentials: NonNullable<VdcmUpdateRequest['credentials']> = {}
  if (Object.keys(read).length > 0) credentials.read = read
  if (Object.keys(priv).length > 0) credentials.privileged = priv
  if (Object.keys(credentials).length > 0) patch.credentials = credentials
  if (removePrivileged) patch.removePrivileged = true

  const tags = parseTags(values.tags)
  if (tags.join('\n') !== initial.tags.join('\n')) patch.tags = tags
  if (values.product !== initial.product) patch.product = values.product
  if (values.enabled !== initial.enabled) patch.enabled = values.enabled
  return patch
}

/**
 * Everything that changes what a connection test would report. When it changes, an earlier result
 * (and a fingerprint the user verified) no longer describes the form. Held in memory only.
 */
export function connectionSignature(values: VdcmFormValues): string {
  return JSON.stringify([
    values.mgmtHost.trim(),
    values.restPort.trim(),
    values.metricsServicePort.trim(),
    values.metricsHostPort.trim(),
    values.tlsMode,
    values.tlsMode === 'pinned' ? normalizeFingerprint(values.fingerprint) : '',
    values.readUsername.trim(),
    values.readPassword,
  ])
}

const SERVER_FIELD: Record<string, FieldKey> = {
  name: 'name',
  mgmtHost: 'mgmtHost',
  restPort: 'restPort',
  metricsServicePort: 'metricsServicePort',
  metricsHostPort: 'metricsHostPort',
  'tls.mode': 'tlsMode',
  'tls.fingerprint': 'fingerprint',
  credentials: 'readPassword',
  'credentials.read': 'readUsername',
  'credentials.read.username': 'readUsername',
  'credentials.read.password': 'readPassword',
  'credentials.privileged': 'privUsername',
  'credentials.privileged.username': 'privUsername',
  'credentials.privileged.password': 'privPassword',
  tags: 'tags',
  product: 'product',
  enabled: 'enabled',
}

export interface MappedProblem {
  fields: FieldErrors
  /** Messages that belong to no field of this form (for example an unknown HA group), or the problem itself. */
  general: string[]
}

/** Map a problem+json document (422 `errors[]`, 409, 5xx) onto the form's fields. */
export function mapProblem(status: number, problem: Problem | undefined, fallback: string): MappedProblem {
  const fields: FieldErrors = {}
  const general: string[] = []
  if (status === 409) {
    // Address and port are already used by another device: the host field is where to fix it.
    fields.mgmtHost = problem?.detail ?? 'Another device already uses this address and port.'
    return { fields, general }
  }
  for (const e of problem?.errors ?? []) {
    const key = SERVER_FIELD[e.field]
    if (key === undefined) general.push(e.field === '' ? e.message : `${e.field}: ${e.message}`)
    else fields[key] = fields[key] === undefined ? e.message : `${fields[key]} ${e.message}`
  }
  if (Object.keys(fields).length === 0 && general.length === 0) {
    general.push(problem?.detail ?? problem?.title ?? `${fallback} (status ${status}).`)
  } else if (status === 422 && Object.keys(fields).length > 0 && general.length === 0) {
    general.push('The server rejected some fields. Correct the highlighted fields and try again.')
  }
  return { fields, general }
}
