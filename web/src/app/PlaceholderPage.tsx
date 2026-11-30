import { EmptyState } from '@/components/ui/EmptyState'

interface PlaceholderPageProps {
  title: string
  /** Where the design for this page lives. */
  design: string
}

/** Route placeholder. Shows no data on purpose: the page is built by a later task. */
export function PlaceholderPage({ title, design }: PlaceholderPageProps) {
  return (
    <section aria-labelledby="page-title" data-placeholder={title}>
      <h1 id="page-title" className="text-title font-semibold">
        {title}
      </h1>
      <EmptyState title="Not implemented yet" description={`${title} is a placeholder route. See ${design}.`} />
    </section>
  )
}
