import { useMemo } from 'react'
import { StateBadge } from '@/components/ui/StateBadge'
import { formatBitrate, severityRank, type LinkRow } from './model'

interface LinksTableProps {
  rows: LinkRow[]
  /** The link the pointer or the keyboard is on: its line lights up in the diagram. */
  onHighlight: (id: string | undefined) => void
  /** Pick the receiving input (an entity ID), as a click on its row in the diagram does. */
  onSelect: (entityId: string) => void
}

/** Worst health first, then carrying links before standby ones, then in the order of the path. */
function bySeverity(rows: LinkRow[]): LinkRow[] {
  return rows
    .map((row, i) => ({ row, i }))
    .sort((a, b) => severityRank(a.row.health) - severityRank(b.row.health) || Number(b.row.active) - Number(a.row.active) || a.i - b.i)
    .map((x) => x.row)
}

const CELL = 'px-2 py-1 align-top [overflow-wrap:anywhere] max-md:flex max-md:flex-wrap max-md:justify-between max-md:gap-x-3 max-md:text-right max-md:px-0 max-md:before:font-semibold max-md:before:text-fg-2 max-md:before:content-[attr(data-label)]'

/**
 * Every link of the service in a real table, for a dense path (docs/UI_DESIGN.md §4.3): who feeds what, over
 * which address, at what rate, on which route, in which health. Below 768 px each link is a card.
 */
export function LinksTable({ rows, onHighlight, onSelect }: LinksTableProps) {
  const sorted = useMemo(() => bySeverity(rows), [rows])
  return (
    <section aria-labelledby="links-title" className="rounded-card border border-line bg-surface p-3">
      <h3 id="links-title" className="section-label mb-2">
        Links ({rows.length})
      </h3>
      <div className="overflow-x-auto">
        <table className="w-full border-collapse text-left text-data max-md:block">
          <caption className="sr-only">Links between devices, worst health first</caption>
          <thead className="max-md:sr-only">
            <tr className="text-fg-2">
              {['From', 'To', 'Protocol', 'Address', 'Bitrate', 'Role', 'Health'].map((h) => (
                <th key={h} scope="col" className="px-2 py-1 font-semibold">
                  {h}
                </th>
              ))}
            </tr>
          </thead>
          <tbody className="max-md:block">
            {sorted.map((r) => (
              <tr
                key={r.id}
                data-link-row={r.id}
                data-active={r.active}
                onMouseEnter={() => { onHighlight(r.id) }}
                onMouseLeave={() => { onHighlight(undefined) }}
                onFocus={() => { onHighlight(r.id) }}
                onBlur={() => { onHighlight(undefined) }}
                className="border-t border-line max-md:mb-2 max-md:block max-md:rounded-card max-md:border max-md:p-2"
              >
                <td data-label="From" className={CELL}>
                  <span>
                    {r.fromDevice} <span className="text-fg-2">›</span> <span className="num">{r.fromLabel}</span>
                  </span>
                </td>
                <td data-label="To" className={CELL}>
                  <button
                    type="button"
                    onClick={() => { onSelect(r.toEntity) }}
                    className="rounded-chip text-left underline-offset-2 hover:underline max-md:text-right"
                  >
                    {r.toDevice} <span className="text-fg-2">›</span>{' '}
                    {r.toLetter && (
                      <>
                        <span className="font-semibold">{r.toLetter}</span>{' '}
                      </>
                    )}
                    <span className="num">{r.toLabel}</span>
                  </button>
                </td>
                <td data-label="Protocol" className={CELL}>
                  {r.protocol || '—'}
                </td>
                <td data-label="Address" className={`${CELL} num`}>
                  {r.address || '—'}
                </td>
                <td data-label="Bitrate" className={`${CELL} num`}>
                  {r.bitrate === undefined ? '—' : formatBitrate(r.bitrate)}
                </td>
                <td data-label="Role" className={CELL}>
                  <span>
                    {r.role.toUpperCase()}
                    {!r.active && ' · standby'}
                    {r.ambiguous && ' · ambiguous'}
                    {r.backup !== undefined && ` · backup service ${r.backup}`}
                  </span>
                </td>
                <td data-label="Health" className={CELL}>
                  <StateBadge state={r.health} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  )
}
