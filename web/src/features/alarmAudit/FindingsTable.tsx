import { Wrench } from 'lucide-react'
import { useEffect, useRef } from 'react'
import type { Finding } from '@/api/alarmAudit'
import {
  ActualSettings,
  ExpectedSettings,
  FindingStatusChip,
  findingKey,
  problemText,
  scopeLabel,
} from './parts'

interface FindingsTableProps {
  findings: readonly Finding[]
  /** Admins can select the rows to fix; without this the table has no checkboxes. */
  selection?: {
    selected: ReadonlySet<string>
    onChange: (next: ReadonlySet<string>) => void
  }
}

const HEADERS = ['Status', 'Scope', 'Alarm', 'Expected', 'Actual', 'Remediable']

/** One row per required alarm (and option) of the profile, with what was expected and what was found. */
export function FindingsTable({ findings, selection }: FindingsTableProps) {
  const fixable = findings.filter((f) => f.remediable && f.status !== 'compliant')
  const chosen = fixable.filter((f) => selection?.selected.has(findingKey(f))).length
  const allRef = useRef<HTMLInputElement>(null)
  useEffect(() => {
    if (allRef.current) allRef.current.indeterminate = chosen > 0 && chosen < fixable.length
  }, [chosen, fixable.length])

  if (findings.length === 0) return null

  function toggle(key: string, on: boolean) {
    if (!selection) return
    const next = new Set(selection.selected)
    if (on) next.add(key)
    else next.delete(key)
    selection.onChange(next)
  }

  return (
    <div className="overflow-auto rounded-card border border-line bg-surface">
      <table className="w-full border-collapse text-left">
        <caption className="sr-only">Required alarms of the profile, with expected and actual settings</caption>
        <thead>
          <tr className="border-b border-line">
            {selection && (
              <th scope="col" className="w-10 px-3 py-1.5">
                <input
                  ref={allRef}
                  type="checkbox"
                  aria-label="Select every row the monitor can fix"
                  disabled={fixable.length === 0}
                  checked={fixable.length > 0 && chosen === fixable.length}
                  onChange={(e) => {
                    selection.onChange(e.target.checked ? new Set(fixable.map(findingKey)) : new Set())
                  }}
                />
              </th>
            )}
            {HEADERS.map((h) => (
              <th key={h} scope="col" className="section-label px-3 py-1.5 font-medium">
                {h}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {findings.map((f) => {
            const key = findingKey(f)
            const canFix = f.remediable && f.status !== 'compliant'
            const hasId = f.scope === 'node' || f.scope === 'xgress' || f.scope === 'vmfp'
            return (
              <tr key={key} data-status={f.status} className="border-b border-line align-top last:border-b-0">
                {selection && (
                  <td className="px-3 py-1.5">
                    {canFix && (
                      <input
                        type="checkbox"
                        aria-label={`Select ${f.name} to fix`}
                        checked={selection.selected.has(key)}
                        onChange={(e) => {
                          toggle(key, e.target.checked)
                        }}
                      />
                    )}
                  </td>
                )}
                <td className="px-3 py-1.5">
                  <FindingStatusChip status={f.status} />
                  {f.problems.length > 0 && f.status !== 'compliant' && (
                    <p className="mt-0.5 text-data text-fg-2">{f.problems.map(problemText).join(', ')}</p>
                  )}
                </td>
                <td className="px-3 py-1.5">{scopeLabel(f.scope)}</td>
                <td className="px-3 py-1.5">
                  <span className="font-medium">{f.name}</span>
                  {hasId && <span className="num ml-1.5 text-fg-2">#{f.alarmId}</span>}
                </td>
                <td className="px-3 py-1.5">
                  <ExpectedSettings finding={f} />
                </td>
                <td className="px-3 py-1.5">
                  <ActualSettings finding={f} />
                </td>
                <td className="px-3 py-1.5">
                  {f.status === 'compliant' ? (
                    <span className="text-fg-muted">–</span>
                  ) : canFix ? (
                    <span className="inline-flex items-center gap-1">
                      <Wrench className="size-3.5 shrink-0 text-fg-2" aria-hidden="true" />
                      Yes
                    </span>
                  ) : (
                    <span className="text-fg-2" title="The monitor reports this setting but never changes it">
                      No, report only
                    </span>
                  )}
                </td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}
