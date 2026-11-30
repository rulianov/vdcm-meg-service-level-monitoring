import type { ComponentType } from 'react'
import type { Role } from '@/domain/roles'
import { AuditLogPanel } from './AuditLogPanel'
import { SystemPanel } from './SystemPanel'
import { UsersPanel } from './UsersPanel'
import { IdentityPanel } from './IdentityPanel'
import { ProgrammesPanel } from './ProgrammesPanel'
import { MetricsPanel } from './MetricsPanel'
import { RebuildPanel } from './RebuildPanel'
import { MasksPanel } from '@/features/masks/MasksPanel'
import { AlarmPolicyPanel } from '@/features/alarmPolicy/AlarmPolicyPanel'
import { DataPanel } from '@/features/dataRetention/DataPanel'
import { ServicesSettingsPanel } from '@/features/settings/ServicesSettingsPanel'
import { PasswordPolicyPanel } from '@/features/settings/PasswordPolicyPanel'
import { ProtectionSettingsPanel } from '@/features/settings/ProtectionSettingsPanel'
import { ThumbnailsSettingsPanel } from '@/features/thumbnails/ThumbnailsSettingsPanel'

export interface AdminSection {
  id: string
  label: string
  minRole: Role
  Panel: ComponentType
}

/** Tabs of the Admin page, in display order. Each Panel is owned by its own feature folder. */
export const ADMIN_SECTIONS: readonly AdminSection[] = [
  { id: 'system', label: 'System health', minRole: 'engineer', Panel: SystemPanel },
  { id: 'users', label: 'Users', minRole: 'admin', Panel: UsersPanel },
  { id: 'password-policy', label: 'Password policy', minRole: 'engineer', Panel: PasswordPolicyPanel },
  { id: 'masks', label: 'Alarm masks', minRole: 'engineer', Panel: MasksPanel },
  { id: 'alarm-policy', label: 'Alarm policy', minRole: 'engineer', Panel: AlarmPolicyPanel },
  { id: 'services', label: 'Service grouping', minRole: 'admin', Panel: ServicesSettingsPanel },
  { id: 'identity', label: 'Service identity', minRole: 'engineer', Panel: IdentityPanel },
  { id: 'programmes', label: 'Programme overrides', minRole: 'engineer', Panel: ProgrammesPanel },
  { id: 'backup-rule', label: 'Backup rule', minRole: 'admin', Panel: ProtectionSettingsPanel },
  { id: 'thumbnails', label: 'Thumbnails', minRole: 'admin', Panel: ThumbnailsSettingsPanel },
  { id: 'data', label: 'Data and retention', minRole: 'admin', Panel: DataPanel },
  { id: 'rebuild', label: 'Rebuild', minRole: 'admin', Panel: RebuildPanel },
  { id: 'audit-log', label: 'Audit log', minRole: 'admin', Panel: AuditLogPanel },
  { id: 'metrics', label: 'Metrics', minRole: 'engineer', Panel: MetricsPanel },
]
