import { EmptyState } from '@/components/ui/EmptyState'

/** Stand-in for a section that is still being built. Shows no data on purpose. */
export function PanelStub({ title }: { title: string }) {
  return <EmptyState title="Not implemented yet" description={`${title} is being built.`} />
}
