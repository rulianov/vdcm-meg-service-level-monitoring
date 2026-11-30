import { Tabs } from '@/components/ui/Tabs'
import { ChannelsPanel } from './ChannelsPanel'
import { DeliveriesPanel } from './DeliveriesPanel'
import { MaintenancePanel } from './MaintenancePanel'
import { RulesPanel } from './RulesPanel'
import { TABS, type NotificationsSearch, type TabId } from './search'

interface NotificationsPageProps {
  search: NotificationsSearch
  onSearchChange: (next: NotificationsSearch) => void
}

/** Notifications (docs/UI_DESIGN.md §4.8): rules, channels, maintenance windows and the delivery log. The tab is in the URL. */
export function NotificationsPage({ search, onSearchChange }: NotificationsPageProps) {
  const tab: TabId = search.tab ?? 'rules'
  // Switching tabs keeps no filters of another tab in the URL.
  const go = (next: TabId) => {
    onSearchChange(next === 'rules' ? {} : { tab: next })
  }
  return (
    <section aria-labelledby="page-title" className="flex flex-col gap-3">
      <header>
        <h1 id="page-title" className="text-title font-semibold">
          Notifications
        </h1>
      </header>
      <Tabs label="Notifications" tabs={TABS} value={tab} onChange={go}>
        {tab === 'rules' && <RulesPanel onGoToChannels={() => { go('channels') }} />}
        {tab === 'channels' && <ChannelsPanel />}
        {tab === 'maintenance' && <MaintenancePanel />}
        {tab === 'deliveries' && <DeliveriesPanel search={search} onSearchChange={onSearchChange} />}
      </Tabs>
    </section>
  )
}
