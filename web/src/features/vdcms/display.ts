import type { Vdcm } from '@/api/vdcms'

/** Name shown for a device: the operator's name, else the device's own, else its address. */
export function displayName(v: Pick<Vdcm, 'name' | 'deviceName' | 'mgmtHost'>): string {
  return v.name !== '' ? v.name : (v.deviceName ?? v.mgmtHost)
}

/** The second line under the name: the device's own name when it differs. */
export function secondaryName(v: Pick<Vdcm, 'name' | 'deviceName' | 'mgmtHost'>): string | undefined {
  return v.deviceName !== undefined && v.deviceName !== '' && v.deviceName !== displayName(v) ? v.deviceName : undefined
}

export function managementAddress(v: Pick<Vdcm, 'mgmtHost' | 'restPort'>): string {
  return `${v.mgmtHost}:${v.restPort}`
}
