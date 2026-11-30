import { ChevronRight } from 'lucide-react'
import { useMemo, useRef, useState, type KeyboardEvent } from 'react'
import { cn } from '@/lib/cn'
import type { OutlineNode } from './outline'
import { DirectionGlyph, HealthDot } from './parts'

export interface OutlineTreeProps {
  nodes: readonly OutlineNode[]
  /** `summary` or the id of the section in view (scroll-spy). */
  activeId: string | undefined
  /** Section ids that do not match the search: dimmed. */
  dimmed?: ReadonlySet<string>
  onSelect: (node: OutlineNode) => void
  label?: string
}

interface Flat {
  node: OutlineNode
  level: number
  parent: Flat | undefined
}

function flatten(nodes: readonly OutlineNode[], collapsed: ReadonlySet<string>, level = 1, parent?: Flat): Flat[] {
  return nodes.flatMap((node) => {
    const flat: Flat = { node, level, parent }
    return [flat, ...(collapsed.has(node.id) ? [] : flatten(node.children, collapsed, level + 1, flat))]
  })
}

/**
 * The outline: Summary, then Protocol -> Section (protocol and direction) -> Connection, each with a count and a health
 * dot. A tree for the keyboard: Up and Down move, Right opens and Left folds a node, Enter goes there. The row of the section
 * in view is the current one (`aria-current`), so a reader who scrolled knows where they are without scrolling back.
 */
export function OutlineTree({ nodes, activeId, dimmed, onSelect, label = 'Metrics outline' }: OutlineTreeProps) {
  const [collapsed, setCollapsed] = useState<ReadonlySet<string>>(new Set())
  const [focusId, setFocusId] = useState<string | undefined>(undefined)
  const rootRef = useRef<HTMLUListElement>(null)
  const flat = useMemo(() => flatten(nodes, collapsed), [nodes, collapsed])
  const tabbable = flat.find((f) => f.node.id === focusId)?.node.id ?? flat.find((f) => isActive(f.node, activeId))?.node.id ?? flat[0]?.node.id

  const focusNode = (id: string | undefined) => {
    if (id === undefined) return
    setFocusId(id)
    rootRef.current?.querySelector<HTMLElement>(`[data-node="${CSS.escape(id)}"]`)?.focus()
  }
  const toggle = (id: string, open: boolean) => {
    setCollapsed((prev) => {
      const next = new Set(prev)
      if (open) next.delete(id)
      else next.add(id)
      return next
    })
  }
  const onKey = (e: KeyboardEvent, f: Flat, index: number) => {
    const hasKids = f.node.children.length > 0
    switch (e.key) {
      case 'ArrowDown':
        e.preventDefault()
        focusNode(flat[index + 1]?.node.id)
        break
      case 'ArrowUp':
        e.preventDefault()
        focusNode(flat[index - 1]?.node.id)
        break
      case 'Home':
        e.preventDefault()
        focusNode(flat[0]?.node.id)
        break
      case 'End':
        e.preventDefault()
        focusNode(flat[flat.length - 1]?.node.id)
        break
      case 'ArrowRight':
        e.preventDefault()
        if (hasKids && collapsed.has(f.node.id)) toggle(f.node.id, true)
        else focusNode(flat[index + 1]?.parent === f ? flat[index + 1]?.node.id : undefined)
        break
      case 'ArrowLeft':
        e.preventDefault()
        if (hasKids && !collapsed.has(f.node.id)) toggle(f.node.id, false)
        else focusNode(f.parent?.node.id)
        break
      case 'Enter':
      case ' ':
        e.preventDefault()
        onSelect(f.node)
        break
      default:
        break
    }
  }

  return (
    <ul ref={rootRef} role="tree" aria-label={label} className="flex flex-col text-data">
      {flat.map((f, index) => {
        const { node } = f
        const hasKids = node.children.length > 0
        const current = isActive(node, activeId)
        const faded = node.sectionId !== undefined && dimmed?.has(node.sectionId) === true
        return (
          <li key={node.id} role="none">
            <div
              role="treeitem"
              aria-level={f.level}
              aria-selected={current}
              aria-current={current ? 'location' : undefined}
              {...(hasKids && { 'aria-expanded': !collapsed.has(node.id) })}
              tabIndex={node.id === tabbable ? 0 : -1}
              data-node={node.id}
              data-kind={node.kind}
              onFocus={() => {
                setFocusId(node.id)
              }}
              onKeyDown={(e) => {
                onKey(e, f, index)
              }}
              onClick={() => {
                onSelect(node)
              }}
              style={{ paddingLeft: `${String((f.level - 1) * 12 + 4)}px` }}
              className={cn(
                'flex min-h-7 cursor-pointer items-center gap-1.5 rounded-chip border-l-2 py-0.5 pr-1.5 hover:bg-raised focus-visible:outline-2',
                current ? 'border-accent bg-raised font-semibold' : 'border-transparent',
                node.kind === 'protocol' && 'mt-1 font-semibold text-fg',
                faded && 'opacity-50',
              )}
            >
              {hasKids ? (
                <button
                  type="button"
                  tabIndex={-1}
                  aria-label={collapsed.has(node.id) ? `Unfold ${node.label}` : `Fold ${node.label}`}
                  className="inline-flex size-4 shrink-0 items-center justify-center rounded-chip hover:bg-surface"
                  onClick={(e) => {
                    e.stopPropagation()
                    toggle(node.id, collapsed.has(node.id))
                  }}
                >
                  <ChevronRight aria-hidden="true" className={cn('size-3.5 transition-transform motion-reduce:transition-none', !collapsed.has(node.id) && 'rotate-90')} />
                </button>
              ) : (
                <span aria-hidden="true" className="size-4 shrink-0" />
              )}
              {node.colour && <span aria-hidden="true" className="inline-block size-2 shrink-0 rounded-full" style={{ background: node.colour }} />}
              {node.kind === 'section' && <DirectionGlyph direction={node.direction} />}
              <span className="min-w-0 flex-1 truncate" title={node.label}>
                {node.label}
              </span>
              {node.count !== undefined && <span className="num shrink-0 text-fg-2">{node.count}</span>}
              <HealthDot health={node.health} />
            </div>
          </li>
        )
      })}
    </ul>
  )
}

function isActive(node: OutlineNode, activeId: string | undefined): boolean {
  if (activeId === undefined) return false
  if (node.kind === 'summary' || node.kind === 'hidden') return activeId === node.kind
  return node.kind === 'section' && node.sectionId === activeId
}
