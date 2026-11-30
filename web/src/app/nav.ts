import {
  ArrowUpCircle,
  BarChart3,
  Bell,
  LayoutDashboard,
  Layers,
  Server,
  Settings,
  ShieldCheck,
  Siren,
  type LucideIcon,
} from 'lucide-react'
import type { Role } from '@/domain/roles'

/** Left-rail pages, in display order (docs/UI_DESIGN.md §2.1) with the minimum role that sees them (§2.2). */
export const NAV_ITEMS = [
  { id: 'overview', to: '/', label: 'Overview', icon: LayoutDashboard, minRole: 'viewer', goKey: 'o' },
  { id: 'services', to: '/services', label: 'Services', icon: Layers, minRole: 'viewer', goKey: 's' },
  { id: 'alarms', to: '/alarms', label: 'Alarms', icon: Siren, minRole: 'viewer', goKey: 'a' },
  { id: 'devices', to: '/devices', label: 'Devices', icon: Server, minRole: 'viewer', goKey: 'd' },
  { id: 'reports', to: '/reports', label: 'Reports', icon: BarChart3, minRole: 'viewer' },
  // Device software upgrade (DESIGN_VDCM_UPGRADE): engineers follow upgrades; the actions need an administrator.
  { id: 'upgrades', to: '/upgrades', label: 'Upgrades', icon: ArrowUpCircle, minRole: 'engineer' },
  { id: 'notifications', to: '/notifications', label: 'Notifications', icon: Bell, minRole: 'operator' },
  { id: 'admin', to: '/admin', label: 'Admin', icon: Settings, minRole: 'engineer' },
  // Part of Admin in the information architecture (UI_DESIGN §2, §4.9). A separate path, so that Admin is not also highlighted.
  { id: 'alarm-audit', to: '/alarm-audit', label: 'Alarm audit', icon: ShieldCheck, minRole: 'engineer' },
] as const satisfies readonly NavItem[]

export interface NavItem {
  id: string
  to: string
  label: string
  icon: LucideIcon
  minRole: Role
  /** Second key of the `g <key>` shortcut. */
  goKey?: string
}

export type NavId = (typeof NAV_ITEMS)[number]['id']
export type NavPath = (typeof NAV_ITEMS)[number]['to']

/** Minimum role per path, used by route guards so that nav and routes cannot disagree. */
export const ROUTE_MIN_ROLE: Record<NavPath, Role> = Object.fromEntries(
  NAV_ITEMS.map((item) => [item.to, item.minRole]),
) as Record<NavPath, Role>
