import type { ServicePath } from '@/api/path'
import { cn } from '@/lib/cn'
import { pathAsText, type SharedContext } from './model'

interface PathTextProps {
  path: ServicePath
  /** Shown on the page; when false it stays in the accessibility tree, visually hidden. */
  visible: boolean
  /** The path of a merged service: lanes and outputs say which service they belong to. */
  shared?: SharedContext
}

/**
 * "Path as text": the same hops as the diagram, in the same order, as a list. It is the alternative for
 * assistive technology and for anyone who prefers reading to looking, so it is always in the DOM.
 */
export function PathText({ path, visible, shared }: PathTextProps) {
  const hops = pathAsText(path, shared)
  return (
    <section aria-labelledby="path-text-title" className={cn(visible ? 'rounded-card border border-line bg-surface p-3' : 'sr-only')}>
      <h3 id="path-text-title" className="section-label mb-2">
        Path as text
      </h3>
      <ol aria-label="Service path, source to delivery" className="flex flex-col gap-2">
        {hops.map((hop) => (
          <li key={hop.key} data-hop-text={hop.key}>
            <span className="font-semibold">{hop.heading}</span>
            {hop.lines.length > 0 && (
              <ul className="ml-4 list-disc text-fg-2">
                {hop.lines.map((line, i) => (
                  <li key={i}>{line}</li>
                ))}
              </ul>
            )}
          </li>
        ))}
      </ol>
    </section>
  )
}
