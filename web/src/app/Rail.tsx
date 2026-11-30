import { Link } from '@tanstack/react-router'
import { formatCount } from '@/lib/format'
import { cn } from '@/lib/cn'
import { hasRole, type Role } from '@/domain/roles'
import { NAV_ITEMS, type NavId } from './nav'

interface RailProps {
  role: Role
  collapsed: boolean
  /** Counts that matter per page (open incidents, unreachable devices, review queue). Wired when the API exists. */
  badges?: Partial<Record<NavId, number>>
}

/**
 * Left navigation rail: 56 px collapsed, 220 px expanded (§2.1). Items above the user's role are hidden (§2.2). Below the `lg`
 * breakpoint (1024 px) it is the 56 px rail whatever the preference says: the content needs the width, and the labels stay
 * in the accessible name.
 */
export function Rail({ role, collapsed, badges }: RailProps) {
  return (
    <nav
      id="primary-nav"
      aria-label="Primary"
      className={cn(
        'flex shrink-0 flex-col gap-1 border-r border-line bg-surface p-2',
        collapsed ? 'w-14' : 'w-14 lg:w-55',
      )}
    >
      {NAV_ITEMS.filter((item) => hasRole(role, item.minRole)).map((item) => {
        const count = badges?.[item.id]
        return (
          <Link
            key={item.id}
            to={item.to}
            title={collapsed ? item.label : undefined}
            aria-label={collapsed ? item.label : undefined}
            activeOptions={{ exact: item.to === '/' }}
            activeProps={{ 'aria-current': 'page', className: 'bg-raised text-fg border-accent' }}
            inactiveProps={{ className: 'text-fg-2 border-transparent' }}
            className="relative flex items-center gap-3 rounded-chip border-l-2 px-2.5 py-2 font-medium hover:bg-raised hover:text-fg"
          >
            <item.icon className="size-5 shrink-0" aria-hidden="true" />
            {!collapsed && <span className="flex-1 truncate max-lg:sr-only">{item.label}</span>}
            {count !== undefined && count > 0 && (
              <span
                className={cn(
                  'num rounded-chip bg-state-alarm px-1.5 font-semibold text-on-state',
                  collapsed ? 'absolute top-0.5 right-0.5 px-1 text-label' : 'max-lg:absolute max-lg:top-0.5 max-lg:right-0.5 max-lg:px-1 max-lg:text-label',
                )}
              >
                {formatCount(count)}
                <span className="sr-only"> need attention</span>
              </span>
            )}
          </Link>
        )
      })}
    </nav>
  )
}
