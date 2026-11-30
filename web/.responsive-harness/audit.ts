// window.__audit(): finds layout defects in the DOM that is on screen now. Pure inspection, changes nothing.
interface Finding { kind: string; where: string; detail: string }

const describe = (el: Element): string => {
  const parts: string[] = []
  let cur: Element | null = el
  for (let i = 0; cur && i < 4; i++, cur = cur.parentElement) {
    const role = cur.getAttribute('role')
    const label = cur.getAttribute('aria-label')
    parts.unshift(`${cur.tagName.toLowerCase()}${role ? `[${role}]` : ''}${label ? `(${label.slice(0, 24)})` : ''}`)
  }
  return parts.join('>')
}
const text = (el: Element) => (el.textContent ?? '').replace(/\s+/g, ' ').trim().slice(0, 60)
const visible = (el: Element) => {
  if ((el as HTMLElement).clientWidth <= 2 && (el as HTMLElement).clientHeight <= 2) return false // sr-only and the like
  const r = el.getBoundingClientRect()
  const s = getComputedStyle(el)
  return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none'
}
const hasTitle = (el: Element) => {
  // DataTable puts the full text of a clipped cell into its title on hover (components/ui/DataTable.tsx).
  if (el.closest('[role=gridcell], [role=columnheader]')) return true
  for (let c: Element | null = el; c; c = c.parentElement) {
    if (c.getAttribute('title') || c.getAttribute('aria-label')?.length) return true
    if (c.getAttribute('role') === 'row' || c.getAttribute('role') === 'grid') break
  }
  return el.querySelector('[title]') !== null
}
const scrollsX = (el: Element) => ['auto', 'scroll'].includes(getComputedStyle(el).overflowX)

export function audit(): { viewport: number[]; pageScrollX: boolean; findings: Finding[] } {
  const findings: Finding[] = []
  const vw = document.documentElement.clientWidth
  const root = document.scrollingElement ?? document.documentElement
  const pageScrollX = root.scrollWidth > vw + 1
  if (pageScrollX) findings.push({ kind: 'page-scroll-x', where: 'document', detail: `scrollWidth ${String(root.scrollWidth)} > ${String(vw)}` })
  const main = document.getElementById('main')
  if (main && main.scrollWidth > main.clientWidth + 1) findings.push({ kind: 'main-scroll-x', where: '#main', detail: `scrollWidth ${String(main.scrollWidth)} > clientWidth ${String(main.clientWidth)}` })
  for (const el of document.querySelectorAll<HTMLElement>('[role=grid], table')) {
    if (el.scrollWidth > el.clientWidth + 1) findings.push({ kind: 'table-scroll-x', where: describe(el), detail: `scrollWidth ${String(el.scrollWidth)} > clientWidth ${String(el.clientWidth)}` })
  }
  for (const t of document.querySelectorAll<HTMLElement>('table')) {
    if (!visible(t)) continue
    let w: HTMLElement | null = t.parentElement
    while (w && !scrollsX(w)) w = w.parentElement
    if (w && t.getBoundingClientRect().width > w.clientWidth + 1) {
      findings.push({ kind: 'table-needs-sideways-scroll', where: describe(t), detail: `table ${String(Math.round(t.getBoundingClientRect().width))} > wrapper ${String(w.clientWidth)} cols: ${Array.from(t.querySelectorAll('thead th')).map((h) => `${text(h)}:${String(Math.round(h.getBoundingClientRect().width))}`).join(' ')}` })
    }
  }
  const all = Array.from(document.body.querySelectorAll<HTMLElement>('*')).filter(visible)
  const seen = new Set<string>()
  for (const el of all) {
    const s = getComputedStyle(el)
    // truncated text (ellipsis or clipped) with no title/aria-label on it or an ancestor in the row
    if (el.scrollWidth > el.clientWidth + 1 && (s.overflowX === 'hidden' || s.textOverflow === 'ellipsis') && el.clientWidth > 0) {
      const key = describe(el) + text(el)
      if (!seen.has(key)) {
        seen.add(key)
        findings.push({ kind: hasTitle(el) ? 'truncated-has-title' : 'truncated-NO-TITLE', where: describe(el), detail: `"${text(el)}" scrollW ${String(el.scrollWidth)} > ${String(el.clientWidth)}` })
      }
    }
    // content leaves the viewport on the right without a scroller around it
    const r = el.getBoundingClientRect()
    if (r.right > vw + 1 && s.position !== 'fixed') {
      let scroller = false
      for (let p = el.parentElement; p; p = p.parentElement) if (scrollsX(p) || getComputedStyle(p).overflowX === 'hidden') { scroller = true; break }
      if (!scroller) {
        const key = 'vp' + describe(el)
        if (!seen.has(key)) { seen.add(key); findings.push({ kind: 'beyond-viewport', where: describe(el), detail: `right ${String(Math.round(r.right))} > ${String(vw)} "${text(el)}"` }) }
      }
    }
  }
  // what makes #main wider than itself: in-flow boxes that end beyond its right edge with no scroller or clip between them and it
  if (main && main.scrollWidth > main.clientWidth + 1) {
    const edge = main.getBoundingClientRect().left + main.clientWidth
    for (const el of main.querySelectorAll<HTMLElement>('*')) {
      if (!visible(el)) continue
      const r = el.getBoundingClientRect()
      if (r.right <= edge + 1 || getComputedStyle(el).position === 'fixed') continue
      let clipped = false
      for (let p = el.parentElement; p && p !== main; p = p.parentElement) {
        const ox = getComputedStyle(p).overflowX
        if (ox === 'auto' || ox === 'scroll' || ox === 'hidden' || ox === 'clip') { clipped = true; break }
      }
      if (clipped) continue
      const key = 'wide' + describe(el)
      if (!seen.has(key)) { seen.add(key); findings.push({ kind: 'widens-main', where: describe(el), detail: `right ${String(Math.round(r.right))} > main ${String(Math.round(edge))} w ${String(Math.round(r.width))} "${text(el)}"` }) }
    }
  }
  // sibling overlap: visible in-flow children of a flex/grid/block container that intersect by more than 2px both ways
  for (const parent of all) {
    const kids = Array.from(parent.children).filter((c): c is HTMLElement => c instanceof HTMLElement && visible(c) && !['absolute', 'fixed', 'sticky'].includes(getComputedStyle(c).position))
    if (kids.length < 2 || kids.length > 40) continue
    for (let i = 0; i < kids.length; i++) {
      for (let j = i + 1; j < kids.length; j++) {
        const a = kids[i]!.getBoundingClientRect()
        const b = kids[j]!.getBoundingClientRect()
        const ox = Math.min(a.right, b.right) - Math.max(a.left, b.left)
        const oy = Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top)
        if (ox > 2 && oy > 2) {
          const key = 'ov' + describe(kids[i]!) + describe(kids[j]!)
          if (!seen.has(key)) { seen.add(key); findings.push({ kind: 'overlap', where: describe(parent), detail: `"${text(kids[i]!)}" x "${text(kids[j]!)}" ${String(Math.round(ox))}x${String(Math.round(oy))}` }) }
        }
      }
    }
  }
  // grid cell whose content spills into the next cell
  for (const cell of document.querySelectorAll<HTMLElement>('[role=gridcell]')) {
    if (!visible(cell)) continue
    const cr = cell.getBoundingClientRect()
    for (const d of cell.querySelectorAll<HTMLElement>('*')) {
      const r = d.getBoundingClientRect()
      const ds = getComputedStyle(d)
      // Plain inline text is cut with an ellipsis by the cell; an atomic box (a chip, a flex row) is cut hard.
      const atomic = ['flex', 'inline-flex', 'inline-block', 'block', 'grid', 'inline-grid'].includes(ds.display) && !(ds.textOverflow === 'ellipsis' && ds.overflowX === 'hidden')
      if (atomic && r.width > 0 && r.right > cr.right + 1) {
        const key = 'sp' + describe(cell) + text(d)
        if (!seen.has(key)) { seen.add(key); findings.push({ kind: 'cell-spill', where: describe(cell), detail: `"${text(d)}" right ${String(Math.round(r.right))} > cell ${String(Math.round(cr.right))}` }) }
        break
      }
    }
  }
  return { viewport: [vw, document.documentElement.clientHeight], pageScrollX, findings }
}

export function installAudit() {
  ;(window as unknown as { __audit: (n?: number) => unknown }).__audit = (n = 12) => {
    const out = audit()
    // Compact: counts by kind plus the first 12 of each kind.
    const byKind: Record<string, Finding[]> = {}
    for (const f of out.findings) (byKind[f.kind] ??= []).push(f)
    return { viewport: out.viewport, main: (document.getElementById('main')?.innerText ?? '').replace(/\s+/g, ' ').trim().slice(0, 110), counts: Object.fromEntries(Object.entries(byKind).map(([k, v]) => [k, v.length])), samples: Object.fromEntries(Object.entries(byKind).map(([k, v]) => [k, v.slice(0, n)])) }
  }
}
