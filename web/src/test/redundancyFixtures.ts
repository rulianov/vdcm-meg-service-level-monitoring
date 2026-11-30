import type { ProtectionDevice, ServiceRedundancy } from '@/api/services'

/** The device chips of the owner's service: MUX 01 (main) and MUX 02 (backup, standby), each with its own state. */
export const mux = (patch: Partial<ProtectionDevice> & { name: string }): ProtectionDevice => ({
  id: patch.name.toLowerCase().replace(/\W+/g, '-'),
  role: 'main',
  carrying: true,
  health: 'OK',
  reachable: true,
  ...patch,
})

/** A protection view as the server sends it (internal/path/protection_view.go); the patch says what the test is about. */
export function redundancyFixture(patch: Partial<ServiceRedundancy> = {}): ServiceRedundancy {
  return {
    status: 'protected',
    backups: 2,
    onAir: 'main',
    layers: [],
    devices: [mux({ name: 'MUX 01', input: 'main' }), mux({ name: 'MUX 02', role: 'backup', carrying: false, input: 'main' })],
    ...patch,
  }
}

/** The five states of docs/mockups/identity_*.png, as the service list and the header get them. */
export const IDENTITY_STATES = {
  mainOnAir: redundancyFixture(),
  onBackup: redundancyFixture({
    onAir: 'backup',
    mode: 'NonRevertive',
    by: ['MUX 01: backup input 233.33.1.2:50000'],
    devices: [
      mux({ name: 'MUX 01', input: 'backup', health: 'WARNING', legs: [
        { role: 'main', index: 0, label: '233.32.1.8:50000', health: 'ok', carrying: false },
        { role: 'backup', index: 1, label: '233.33.1.2:50000', health: 'degraded', carrying: true },
      ] }),
      mux({ name: 'MUX 02', role: 'backup', carrying: false, input: 'main', health: 'WARNING' }),
    ],
  }),
  standbyWarning: redundancyFixture({
    devices: [mux({ name: 'MUX 01', input: 'main' }), mux({ name: 'MUX 02', role: 'backup', carrying: false, input: 'main', health: 'WARNING', status: 'degraded' })],
  }),
  unprotected: { status: 'none', backups: 0, layers: [], devices: [] } satisfies ServiceRedundancy,
  bothLost: redundancyFixture({
    status: 'lost',
    devices: [mux({ name: 'MUX 01', input: 'main', health: 'ALARM' }), mux({ name: 'MUX 02', role: 'backup', carrying: false, input: 'main', health: 'ALARM' })],
  }),
} as const
