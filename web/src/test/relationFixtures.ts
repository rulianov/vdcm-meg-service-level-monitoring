import type { ServiceRelation } from '@/api/relations'

/** A relation as the server sends it (docs/PROPOSAL_BACKUP_SERVICE.md §3); the patch says what the test is about. */
export function relationFixture(patch: Partial<ServiceRelation> & { serviceId: string; name: string }): ServiceRelation {
  return {
    kind: 'backed_up_by',
    health: 'OK',
    alarmCount: 0,
    active: false,
    index: 1,
    via: { entityId: `via-${patch.serviceId}`, vdcmId: 'b', vdcmName: 'xCoder 01', label: 'IN 233.30.1.4:50000' },
    ...patch,
  }
}
