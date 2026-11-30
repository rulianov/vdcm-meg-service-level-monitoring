// THROWAWAY: mockups of docs/DESIGN_STREAM_ENDPOINTS.md (the "net" text of an SRT or RIST endpoint). Lookalike markup with the product's
// tokens and classes (CompactNode, FlowNode, the Selected block panel, the Members table, the alarm "Where" line, the PID window header).
//   /endpoint.html?view=tiles|flow|panel|members|places&theme=dark|light
import '@fontsource-variable/inter'
import '@fontsource-variable/jetbrains-mono'
import './harness.css'
import { createRoot } from 'react-dom/client'
import type { ReactNode } from 'react'
import { StateBadge } from '@/components/ui/StateBadge'
import { HealthDot } from '@/features/path/redundancy/parts'
import { cn } from '@/lib/cn'

const q = new URLSearchParams(window.location.search)
document.documentElement.setAttribute('data-theme', q.get('theme') ?? 'dark')
const view = q.get('view') ?? 'tiles'

/** The compact form: "net :34003" for a listener, an arrow and the address for a caller. A long address is cut in the middle: the port is the part that tells. */
function compact(net: string, max: number): string {
  const m = /^net (→|←|↔) (.+)$/.exec(net)
  const text = m ? `${m[1]} ${m[2]}` : net
  if (text.length <= max) return text
  const head = m ? `${m[1]} ` : 'net '
  const addr = text.slice(head.length)
  const tail = 7
  const room = max - head.length - tail - 1
  return `${head}${addr.slice(0, Math.max(room, 3))}…${addr.slice(-tail)}`
}

interface Tile {
  w: number
  kind: 'input' | 'output'
  title: string
  param: string
  net?: string
  rate?: string
  health?: string
}

/** CompactNode of the signal lanes (redundancy/parts.tsx): 44 px high, the title and the parameter line. */
function CompactTile({ t, proposed }: { t: Tile; proposed: boolean }) {
  const chars = Math.floor((t.w - 11 - 6 - 22) / 6.3)
  return (
    <div className="flex flex-col gap-1">
      <div
        style={{ width: t.w, height: 44, ['--c' as string]: t.kind === 'input' ? 'var(--flow-input)' : 'var(--flow-output)' }}
        className="relative flex flex-col justify-center gap-0.5 overflow-hidden rounded-card border border-line bg-surface py-1 pr-1.5 pl-[11px] text-left text-data shadow-raised"
      >
        <span aria-hidden="true" className="absolute inset-y-0 left-0 w-1.5 bg-[var(--c)]" />
        <span className="num truncate !text-[10.5px] font-semibold pr-5">{t.title}</span>
        <span className="flex items-center gap-1">
          {proposed && t.net ? (
            <span className="num flex min-w-0 flex-1 items-center !text-[10.5px] text-fg-2">
              <span className="shrink-0 text-fg">{compact(t.net, chars)}</span>
              {t.rate && <span className="min-w-0 truncate">&nbsp;· {t.rate}</span>}
            </span>
          ) : (
            <span className="num min-w-0 flex-1 truncate !text-[10.5px] text-fg-2">{t.param}</span>
          )}
          <HealthDot health={t.health ?? 'OK'} />
        </span>
      </div>
    </div>
  )
}

const TILES: Tile[] = [
  { w: 128, kind: 'output', title: 'OUT RIST listener :26000', param: 'RIST', net: 'net :34004' },
  { w: 128, kind: 'output', title: 'OUT SRT listener :26001', param: 'SRT', net: 'net :34003' },
  { w: 128, kind: 'output', title: 'OUT SRT caller :26000', param: 'SRT', net: 'net → 203.0.113.12:5000' },
  { w: 146, kind: 'input', title: 'IN SRT caller :25005', param: 'SRT', net: 'net ← 192.0.2.16:34001' },
  { w: 146, kind: 'input', title: 'IN SRT listener :25001', param: 'SRT', net: 'net :7900' },
  { w: 146, kind: 'input', title: 'IN RIST listener :25003', param: 'RIST', net: 'net 192.0.2.101:34004' },
]

function Frame({ caption, children }: { caption: string; children: ReactNode }) {
  return (
    <section className="flex flex-col gap-2">
      <h2 className="section-label font-semibold uppercase text-fg-2">{caption}</h2>
      {children}
    </section>
  )
}

function Tiles() {
  return (
    <div className="flex flex-col gap-6 p-6" style={{ width: 760 }}>
      <h1 className="text-title font-semibold">Signal lanes (layout C): the second line of a block, shown at 1:1</h1>
      <p className="text-data text-fg-2">
        The title keeps the internal port exactly as today. The second line, which only repeats the protocol now, carries the network endpoint after the word <span className="num text-fg">net</span>; a
        long address is cut in the middle so that the port stays. The tooltip and the Selected block panel say it in full.
      </p>
      <div className="grid items-start gap-x-5 gap-y-4" style={{ zoom: 1.5, gridTemplateColumns: '110px 1fr 1fr' }}>
        <span className="section-label text-fg-2" />
        <span className="section-label font-semibold uppercase text-fg-2">Today</span>
        <span className="section-label font-semibold uppercase text-fg-2">Proposed</span>
        {TILES.map((t) => (
          <div key={t.title} className="contents">
            <span className="section-label self-center text-fg-2">{t.w === 128 ? 'output tile, 128 px' : 'input tile, 146 px'}</span>
            <CompactTile t={t} proposed={false} />
            <CompactTile t={t} proposed />
          </div>
        ))}
        <span className="section-label self-center text-fg-2">output with bit rate</span>
        <CompactTile t={{ w: 128, kind: 'output', title: 'OUT SRT listener :26001', param: 'SRT · 6.0 Mbit/s', net: 'net :34003', rate: '6.0 Mbit/s' }} proposed={false} />
        <CompactTile t={{ w: 128, kind: 'output', title: 'OUT SRT listener :26001', param: 'SRT · 6.0 Mbit/s', net: 'net :34003', rate: '6.0 Mbit/s' }} proposed />
      </div>
    </div>
  )
}

function FlowTile({ proposed, net, title, param, rate }: { proposed: boolean; net: string; title: string; param: string; rate?: string }) {
  return (
    <div
      style={{ width: 236, height: 100, ['--c' as string]: 'var(--flow-output)' }}
      className="flex flex-col justify-between gap-1 rounded-card border border-line bg-surface px-2.5 py-2 text-left text-data shadow-raised"
    >
      <span className="flex min-w-0 items-center gap-2.5">
        <span aria-hidden="true" className="grid size-8 shrink-0 place-items-center rounded-card border border-[color-mix(in_srgb,var(--c)_35%,transparent)] bg-[color-mix(in_srgb,var(--c)_14%,transparent)] text-[var(--c)]">
          ◉
        </span>
        <span className="flex min-w-0 flex-col">
          <span className="num truncate font-semibold">{title}</span>
          <span className="num truncate text-fg-2">{proposed ? `${net} · ${rate ?? ''}`.replace(/ · $/, '') : param}</span>
        </span>
      </span>
      <span className="flex flex-wrap items-center gap-1">
        <StateBadge state="OK" />
        <span className="inline-flex h-5 items-center rounded-chip border border-line px-1.5 text-label font-semibold text-fg-2">PROCESSED</span>
      </span>
    </div>
  )
}

function Flow() {
  return (
    <div className="flex flex-col gap-6 p-6" style={{ width: 760 }}>
      <h1 className="text-title font-semibold">Flow view node (236 px): the same second line</h1>
      <div className="grid gap-6" style={{ gridTemplateColumns: '1fr 1fr' }}>
        <Frame caption="Today">
          <FlowTile proposed={false} net="net :34004" title="OUT RIST listener :26000" param="RIST · 6.0 Mbit/s" />
          <FlowTile proposed={false} net="" title="OUT SRT caller :26000" param="SRT · 6.0 Mbit/s" />
        </Frame>
        <Frame caption="Proposed">
          <FlowTile proposed net="net :34004" title="OUT RIST listener :26000" param="RIST" rate="6.0 Mbit/s" />
          <FlowTile proposed net="net → 203.0.113.12:5000" title="OUT SRT caller :26000" param="SRT" rate="6.0 Mbit/s" />
        </Frame>
      </div>
      <p className="text-data text-fg-2">The parameter line drops the protocol word the title already says, shows the endpoint after the word net and keeps the bit rate. No extra chip: the node has the room for the whole address, and the tooltip has the full sentence.</p>
    </div>
  )
}

function Row({ k, children }: { k: string; children: ReactNode }) {
  return (
    <>
      <dt className="text-fg-2">{k}</dt>
      <dd className="min-w-0">{children}</dd>
    </>
  )
}

function Panel() {
  const aside = (net: ReactNode, title: string, proto: string, rows: ReactNode) => (
    <aside className="flex flex-col gap-2 rounded-card border border-line bg-surface p-3" style={{ width: 460 }}>
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="num font-semibold">{title}</h3>
        <StateBadge state="OK" />
      </div>
      <dl className="grid gap-x-4 gap-y-0.5 text-data" style={{ gridTemplateColumns: 'auto 1fr' }}>
        <Row k="On">xCoder 03</Row>
        <Row k="Kind">output ts</Row>
        <Row k="Protocol">{proto}</Row>
        {net}
        {rows}
      </dl>
    </aside>
  )
  return (
    <div className="flex flex-col gap-6 p-6" style={{ width: 1000 }}>
      <h1 className="text-title font-semibold">Selected block panel: a Network row and a Metrics label row</h1>
      <div className="flex gap-6">
        {aside(
          <>
            <Row k="Network">
              <span className="num">listener :34004</span>
              <span className="block text-fg-2">Waits for callers on UDP port 34004 on all addresses of the device.</span>
            </Row>
            <Row k="Metrics label">
              <span className="num">:26000</span>
              <span className="block text-fg-2">The device&apos;s internal handover port. The charts and alarms of this stream carry it; no one on the network sees it.</span>
            </Row>
          </>,
          'OUT RIST listener :26000',
          'RIST',
          <Row k="Streams">1 programme</Row>,
        )}
        {aside(
          <>
            <Row k="Network">
              <span className="num">caller → 203.0.113.12:5000</span>
              <span className="block text-fg-2">Sends to 203.0.113.12, UDP port 5000. The local port is chosen by the device.</span>
            </Row>
            <Row k="Metrics label">
              <span className="num">:26000</span>
              <span className="block text-fg-2">The device&apos;s internal handover port. The charts and alarms of this stream carry it; no one on the network sees it.</span>
            </Row>
          </>,
          'OUT SRT caller :26000',
          'SRT',
          <Row k="Streams">1 programme</Row>,
        )}
      </div>
    </div>
  )
}

const MEMBERS = [
  { role: 'input', kind: 'source', label: 'SRT caller 192.0.2.16:34001', proto: 'SRT', net: '← 192.0.2.16:34001' },
  { role: 'output', kind: 'output ts', label: 'SRT :26001', proto: 'SRT', net: ':34003' },
  { role: 'output', kind: 'output ts', label: 'SRT :26000', proto: 'SRT', net: '→ 203.0.113.12:5000' },
  { role: 'output', kind: 'output ts', label: 'RIST :26000', proto: 'RIST', net: ':34004' },
  { role: 'output', kind: 'output ts', label: '233.31.1.10:50000 (Data1)', proto: 'UDP', net: '' },
]

function Members() {
  return (
    <div className="flex flex-col gap-4 p-6" style={{ width: 860 }}>
      <h1 className="text-title font-semibold">Members tab: one new column, after Protocol</h1>
      <div className="overflow-auto rounded-card border border-line bg-surface">
        <table className="w-full border-collapse text-left text-data">
          <thead>
            <tr className="border-b border-line">
              {['Role', 'Kind', 'Label', 'Device', 'Protocol', 'Network endpoint', 'PIDs'].map((h) => (
                <th key={h} scope="col" className={cn('section-label px-3 py-1.5 font-medium', h === 'Network endpoint' && 'text-fg')}>
                  {h}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {MEMBERS.map((m) => (
              <tr key={m.label} className="border-b border-line last:border-b-0">
                <td className="px-3 py-1.5">{m.role}</td>
                <td className="px-3 py-1.5">{m.kind}</td>
                <td className="px-3 py-1.5">{m.label}</td>
                <td className="px-3 py-1.5 text-accent">xCoder 03</td>
                <td className="px-3 py-1.5 text-fg-2">{m.proto}</td>
                <td className="num px-3 py-1.5" title="Network endpoint">{m.net || <span className="text-fg-muted">–</span>}</td>
                <td className="px-3 py-1.5 text-fg-2">–</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  )
}

function Places() {
  const Where = ({ net }: { net?: string }) => (
    <span>
      xCoder 03 <span className="text-fg-2">›</span> RIST :26000
      {net && <span className="num ml-2 text-fg-2">net {net}</span>}
    </span>
  )
  return (
    <div className="flex flex-col gap-7 p-6" style={{ width: 860 }}>
      <h1 className="text-title font-semibold">Alarm line, PID window header, Path as text</h1>
      <Frame caption="Alarm table and drawer (the Where component): a muted suffix, the entity name unchanged">
        <div className="flex flex-col gap-1 rounded-card border border-line bg-surface p-3 text-data">
          <span className="section-label text-fg-2">Today</span>
          <Where />
          <span className="section-label mt-2 text-fg-2">Proposed</span>
          <Where net=":34004" />
        </div>
      </Frame>
      <Frame caption="PID window header">
        <div className="flex flex-col gap-1 rounded-card border border-line bg-surface p-3 text-data">
          <span className="section-label text-fg-2">Today</span>
          <span className="num">xCoder 03 · ULTRA Champions League (1) · ON ID 1, TS ID 1 · RIST</span>
          <span className="section-label mt-2 text-fg-2">Proposed</span>
          <span className="num">xCoder 03 · ULTRA Champions League (1) · ON ID 1, TS ID 1 · RIST listener · net :34004</span>
        </div>
      </Frame>
      <Frame caption="Path as text, and the origin line of the Selected block panel (&quot;Processed: ...&quot;)">
        <div className="flex flex-col gap-1 rounded-card border border-line bg-surface p-3 text-data">
          <span className="section-label text-fg-2">Today</span>
          <span className="num">Processed: IN 233.31.1.11:50000 → Transcode → OUT RIST listener :26000</span>
          <span className="section-label mt-2 text-fg-2">Proposed</span>
          <span className="num">Processed: IN 233.31.1.11:50000 → Transcode → OUT RIST listener :26000 (net :34004)</span>
          <span className="section-label mt-2 text-fg-2">Path as text, one output line</span>
          <span className="num">Output: OUT RIST listener :26000 (net :34004), OK, 6.0 Mbit/s, comes from Transcode</span>
        </div>
      </Frame>
    </div>
  )
}

const VIEWS: Record<string, () => ReactNode> = { tiles: Tiles, flow: Flow, panel: Panel, members: Members, places: Places }
const Page = VIEWS[view] ?? Tiles
createRoot(document.getElementById('root') as HTMLElement).render(
  <div className="min-h-screen bg-bg text-fg">
    <Page />
  </div>,
)
