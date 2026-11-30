import { useNavigate, useSearch } from '@tanstack/react-router'
import { useSession } from '@/api/session'
import { Tabs } from '@/components/ui/Tabs'
import { hasRole } from '@/domain/roles'
import { ADMIN_SECTIONS } from './sections'

/** Admin: system health, users, alarm masks, data and retention, audit log. The selected tab is `?tab=`. */
export function AdminPage(): React.JSX.Element {
  const session = useSession()
  const sections = ADMIN_SECTIONS.filter((s) => hasRole(session.role, s.minRole))
  const search: { tab?: unknown } = useSearch({ strict: false })
  const navigate = useNavigate()
  const current = sections.find((s) => s.id === search.tab) ?? sections[0]
  if (!current) return <p className="text-fg-2">No admin section is available for your role.</p>
  const Panel = current.Panel
  return (
    <section aria-labelledby="page-title" className="flex min-h-0 flex-col gap-3">
      <h1 id="page-title" className="text-title font-semibold">
        Admin
      </h1>
      <Tabs
        label="Admin sections"
        tabs={sections.map((s) => ({ id: s.id, label: s.label }))}
        value={current.id}
        onChange={(id) => void navigate({ to: '/admin', search: { tab: id } as never, replace: true })}
      >
        <Panel />
      </Tabs>
    </section>
  )
}
